package actions

import (
	"cmp"
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/workflow"

	"app/calcom"
	"app/events"
	"app/mailboxes"
	"app/models"
)

var digitsOnly = regexp.MustCompile(`\D`)

func PhoneKey(phone string) string {
	digits := digitsOnly.ReplaceAllString(phone, "")
	if len(digits) > 9 {
		return digits[len(digits)-9:]
	}

	return digits
}

type link struct {
	contactID *uuid.UUID
	companyID *uuid.UUID
	dealID    *uuid.UUID
	partnerID *uuid.UUID
}

func linkContact(ctx context.Context, workspaceID uuid.UUID, contact models.Contact) (link, error) {
	linked := link{contactID: &contact.ID, companyID: contact.CompanyID, partnerID: contact.PartnerID}

	deal, err := model.Query[models.Deal]().
		WhereEq("workspace_id", workspaceID).
		Scope(models.OpenDeals).
		WhereGroup(func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			q = q.WhereEq("contact_id", contact.ID)
			if contact.CompanyID != nil {
				q = q.OrWhereEq("company_id", *contact.CompanyID)
			}
			return q
		}).
		OrderByDesc("updated_at").
		OrderByDesc("id").
		First(ctx)
	if err == nil {
		linked.dealID = &deal.ID
	} else if !db.IsNotFound(err) {
		return linked, err
	}

	return linked, nil
}

func contactsByEmail(ctx context.Context, workspaceID uuid.UUID, emails []string) ([]models.Contact, error) {
	if len(emails) == 0 {
		return nil, nil
	}

	return model.Query[models.Contact]().
		WhereEq("workspace_id", workspaceID).
		Scope(models.LiveContacts).
		WhereRaw("lower(email) IN (?)", db.In(emails)).
		Get(ctx)
}

func RecordEmail(ctx context.Context, connection models.MailboxConnection, message mailboxes.Message) (bool, error) {
	own := strings.ToLower(connection.Email)
	outbound := strings.EqualFold(message.From.Email, own)

	var others []string
	for _, participant := range message.Participants() {
		if participant != "" && participant != own {
			others = append(others, participant)
		}
	}

	contacts, err := contactsByEmail(ctx, connection.WorkspaceID, others)
	if err != nil || len(contacts) == 0 {
		return false, err
	}

	chosen := contacts[0]
	if !outbound {
		for _, contact := range contacts {
			if contact.Email != nil && strings.EqualFold(*contact.Email, message.From.Email) {
				chosen = contact
			}
		}
	}

	linked, err := linkContact(ctx, connection.WorkspaceID, chosen)
	if err != nil {
		return false, err
	}

	direction, status := "inbound", models.MessageReceived
	if outbound {
		direction, status = "outbound", models.MessageSent
	}

	stored := models.Message{
		WorkspaceID:         connection.WorkspaceID,
		Channel:             models.ChannelEmail,
		Direction:           direction,
		Provider:            connection.Provider,
		ExternalID:          optional(message.ExternalID),
		ThreadKey:           optional(message.ThreadKey),
		FromAddress:         optional(message.From.Email),
		FromName:            optional(message.From.Name),
		ToAddresses:         optional(joinAddresses(message.To)),
		CcAddresses:         optional(joinAddresses(message.Cc)),
		Subject:             optional(clipText(message.Subject, 1024)),
		BodyText:            optional(clipText(message.Body, 200_000)),
		Snippet:             optional(clipText(snippetOf(message), 512)),
		Status:              status,
		SentAt:              message.SentAt,
		ContactID:           linked.contactID,
		CompanyID:           linked.companyID,
		DealID:              linked.dealID,
		PartnerID:           linked.partnerID,
		MailboxConnectionID: &connection.ID,
	}
	if outbound {
		stored.UserID = &connection.UserID
	}

	return insertMessage(events.As(ctx, nil, events.SourceSync), stored)
}

func RecordMeeting(ctx context.Context, connection models.MailboxConnection, event mailboxes.Event) (bool, error) {
	source := connection.Provider + "_calendar"
	existing, err := model.Query[models.Activity]().
		WhereEq("workspace_id", connection.WorkspaceID).
		WhereEq("source", source).
		WhereEq("external_id", event.ExternalID).
		First(ctx)
	found := err == nil
	if err != nil && !db.IsNotFound(err) {
		return false, err
	}

	ctx = events.As(ctx, nil, events.SourceSync)

	if event.Cancelled {
		if found && existing.DeletedAt == nil {
			return true, model.Update(ctx, &existing, db.Values{"deleted_at": date.Now(ctx)})
		}
		return false, nil
	}

	contacts, err := contactsByEmail(ctx, connection.WorkspaceID, withoutOwn(event.Attendees, connection.Email))
	if err != nil || len(contacts) == 0 {
		return false, err
	}
	linked, err := linkContact(ctx, connection.WorkspaceID, contacts[0])
	if err != nil {
		return false, err
	}

	start := event.Start
	var completed *time.Time
	if !event.End.IsZero() && event.End.Before(date.Now(ctx)) {
		end := event.End
		completed = &end
	}
	subject := clipText(strings.TrimSpace(event.Subject), 256)
	if subject == "" {
		subject = "Meeting"
	}

	var ends *time.Time
	if event.End.After(start) {
		end := event.End
		ends = &end
	}

	if found {
		return true, model.Update(ctx, &existing, db.Values{
			"subject":      subject,
			"body":         optional(clipText(event.Description, 10000)),
			"due_at":       start,
			"ends_at":      ends,
			"completed_at": completed,
			"deleted_at":   nil,
		})
	}

	activity := models.Activity{
		WorkspaceID: connection.WorkspaceID,
		Kind:        models.ActivityMeeting,
		Subject:     subject,
		Body:        optional(clipText(event.Description, 10000)),
		DueAt:       &start,
		EndsAt:      ends,
		CompletedAt: completed,
		AssigneeID:  &connection.UserID,
		CreatorID:   connection.UserID,
		DealID:      linked.dealID,
		CompanyID:   linked.companyID,
		ContactID:   linked.contactID,
		Source:      &source,
		ExternalID:  &event.ExternalID,
	}

	return true, model.Create(ctx, &activity)
}

type Inbound struct {
	Channel             models.Channel
	ChannelConnectionID *uuid.UUID
	Provider            string
	From                string
	FromName            string
	Text                string
	ExternalID          string
	ThreadKey           string
	SentAt              time.Time
	Metadata            models.JSONObject
}

func RecordInbound(ctx context.Context, workspaceID uuid.UUID, inbound Inbound) (models.Message, error) {
	ctx = events.As(ctx, nil, events.SourceSync)
	provider := cmp.Or(inbound.Provider, "reach")
	if inbound.ExternalID != "" {
		found, err := model.Query[models.Message]().WhereEq("workspace_id", workspaceID).
			WhereEq("provider", provider).WhereEq("external_id", inbound.ExternalID).First(ctx)
		if !db.IsNotFound(err) {
			return found, err
		}
	}

	key := PhoneKey(inbound.From)
	contact, err := model.Query[models.Contact]().
		WhereEq("workspace_id", workspaceID).
		Scope(models.LiveContacts).
		WhereRaw("right(regexp_replace(coalesce(phone, ''), '\\D', '', 'g'), 9) = ?", key).
		OrderBy("created_at").
		First(ctx)
	if db.IsNotFound(err) {
		name := strings.TrimSpace(inbound.FromName)
		if name == "" {
			name = inbound.From
		}
		phone := clipText(inbound.From, 16)
		contact = models.Contact{WorkspaceID: workspaceID, FirstName: clipText(name, 128), Phone: &phone}
		err = model.Create(ctx, &contact)
	}
	if err != nil {
		return models.Message{}, err
	}

	linked, err := linkContact(ctx, workspaceID, contact)
	if err != nil {
		return models.Message{}, err
	}

	threadKey := inbound.ThreadKey
	if threadKey == "" && inbound.Channel == models.ChannelWhatsApp {
		threadKey = "wa:" + inbound.From
	}

	message := models.Message{
		WorkspaceID:         workspaceID,
		Channel:             inbound.Channel,
		ChannelConnectionID: inbound.ChannelConnectionID,
		Direction:           "inbound",
		Provider:            provider,
		ExternalID:          optional(inbound.ExternalID),
		ThreadKey:           optional(threadKey),
		FromAddress:         optional(inbound.From),
		FromName:            optional(inbound.FromName),
		BodyText:            optional(clipText(inbound.Text, 200_000)),
		Snippet:             optional(clipText(inbound.Text, 512)),
		Status:              models.MessageReceived,
		SentAt:              inbound.SentAt,
		ContactID:           linked.contactID,
		CompanyID:           linked.companyID,
		DealID:              linked.dealID,
		PartnerID:           linked.partnerID,
	}
	if inbound.Metadata != nil {
		message.Metadata = db.NewJSON(inbound.Metadata)
	}
	inserted, err := insertMessage(ctx, message)
	if err != nil || !inserted {
		return message, err
	}

	if inbound.Channel == models.ChannelWhatsApp {
		if _, err := UpsertWhatsAppInboundThread(ctx, workspaceID, inbound.ChannelConnectionID, inbound.From, inbound.FromName, linked.contactID, linked.dealID, inbound.SentAt); err != nil {
			return message, err
		}
	}

	return message, ConsentFromReply(ctx, workspaceID, contact.ID, inbound.Channel, inbound.Text)
}

func FindWhatsAppThread(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, phone string) (models.WhatsAppThread, error) {
	return whatsappThreadQuery(workspaceID, connectionID, phone).First(ctx)
}

func whatsappThreadQuery(workspaceID uuid.UUID, connectionID *uuid.UUID, phone string) *model.Builder[models.WhatsAppThread] {
	query := model.Query[models.WhatsAppThread]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("contact_phone", phone)
	if connectionID == nil {
		query = query.WhereNull("channel_connection_id")
	} else {
		query = query.WhereEq("channel_connection_id", *connectionID)
	}
	return query
}

func UpsertWhatsAppInboundThread(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, phone, name string, contactID, dealID *uuid.UUID, at time.Time) (models.WhatsAppThread, error) {
	existing, err := whatsappThreadQuery(workspaceID, connectionID, phone).LockForUpdate().First(ctx)
	if db.IsNotFound(err) {
		thread := models.WhatsAppThread{
			ID:                  uuid.NewV7(),
			WorkspaceID:         workspaceID,
			ChannelConnectionID: connectionID,
			ContactID:           contactID,
			DealID:              dealID,
			ContactPhone:        clipText(phone, 16),
			ContactName:         optional(clipText(strings.TrimSpace(name), 256)),
			Status:              models.ThreadOpen,
			AIState:             models.AIStateActive,
			QualificationStatus: models.QualNew,
			LastInboundAt:       &at,
			LastMessageAt:       &at,
			UnreadCount:         1,
		}
		if err := model.Create(ctx, &thread); err != nil {
			return models.WhatsAppThread{}, err
		}
		return thread, nil
	}
	if err != nil {
		return models.WhatsAppThread{}, err
	}
	lastInbound := at
	if existing.LastInboundAt != nil && existing.LastInboundAt.After(at) {
		lastInbound = *existing.LastInboundAt
	}
	lastMessage := at
	if existing.LastMessageAt != nil && existing.LastMessageAt.After(at) {
		lastMessage = *existing.LastMessageAt
	}
	updates := db.Values{
		"last_inbound_at": lastInbound,
		"last_message_at": lastMessage,
		"unread_count":    existing.UnreadCount + 1,
		"status":          models.ThreadOpen,
	}
	if existing.AIState == models.AIStateHandoff && existing.HandoffUrgency == nil &&
		(existing.LastInboundAt == nil || at.After(*existing.LastInboundAt)) {
		updates["handoff_urgency"] = "normal"
		updates["handoff_at"] = at
	}
	if trimmed := clipText(strings.TrimSpace(name), 256); trimmed != "" {
		updates["contact_name"] = trimmed
	}
	if existing.ContactID == nil && contactID != nil {
		updates["contact_id"] = *contactID
	}
	if existing.DealID == nil && dealID != nil {
		updates["deal_id"] = *dealID
	}
	if err := model.Update(ctx, &existing, updates); err != nil {
		return models.WhatsAppThread{}, err
	}
	return existing, nil
}

func TouchWhatsAppOutbound(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, phone string, contactID, dealID *uuid.UUID, at time.Time, pauseMinutes *int, pauseNote string) error {
	existing, err := FindWhatsAppThread(ctx, workspaceID, connectionID, phone)
	if db.IsNotFound(err) {
		thread := models.WhatsAppThread{
			ID:                  uuid.NewV7(),
			WorkspaceID:         workspaceID,
			ChannelConnectionID: connectionID,
			ContactID:           contactID,
			DealID:              dealID,
			ContactPhone:        clipText(phone, 16),
			Status:              models.ThreadOpen,
			AIState:             models.AIStateActive,
			QualificationStatus: models.QualNew,
			LastOutboundAt:      &at,
			LastMessageAt:       &at,
		}
		if pauseMinutes != nil && *pauseMinutes > 0 {
			until := at.Add(time.Duration(*pauseMinutes) * time.Minute)
			thread.AIState = models.AIStatePaused
			thread.AIPausedUntil = &until
			thread.AINote = optional(clipText(pauseNote, 512))
		}
		return model.Create(ctx, &thread)
	}
	if err != nil {
		return err
	}
	lastMessage := at
	if existing.LastMessageAt != nil && existing.LastMessageAt.After(at) {
		lastMessage = *existing.LastMessageAt
	}
	updates := db.Values{
		"last_outbound_at": at,
		"last_message_at":  lastMessage,
	}
	if existing.ContactID == nil && contactID != nil {
		updates["contact_id"] = *contactID
	}
	if existing.DealID == nil && dealID != nil {
		updates["deal_id"] = *dealID
	}
	if pauseMinutes != nil && *pauseMinutes > 0 && existing.AIState != models.AIStateHandoff {
		until := at.Add(time.Duration(*pauseMinutes) * time.Minute)
		updates["ai_state"] = models.AIStatePaused
		updates["ai_paused_until"] = until
		updates["ai_note"] = optional(clipText(pauseNote, 512))
	}
	return model.Update(ctx, &existing, updates)
}

func FinishWhatsAppHumanReply(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, phone string, at time.Time) error {
	phone, valid := models.NormalizePhone(phone)
	if !valid {
		return nil
	}
	_, err := db.Exec(ctx, `UPDATE whatsapp_threads SET handoff_urgency = NULL, handoff_at = NULL, intake = '{}'::jsonb
		WHERE workspace_id = ? AND channel_connection_id IS NOT DISTINCT FROM ? AND contact_phone = ?
		  AND last_inbound_at <= ? AND (handoff_at IS NULL OR handoff_at <= ?)`,
		workspaceID, connectionID, phone, at, at)
	return err
}

func RecordOutbound(ctx context.Context, message *models.Message) error {
	if err := model.Create(ctx, message); err != nil {
		return err
	}

	return events.Record(ctx, message.WorkspaceID, models.EntityMessage, message.ID, "sent")
}

func RecordSendResult(ctx context.Context, message *models.Message, externalID string, status models.MessageStatus, failure *string) error {
	current, err := model.Query[models.Message]().WhereEq("workspace_id", message.WorkspaceID).WhereEq("id", message.ID).LockForUpdate().First(ctx)
	if err != nil {
		return err
	}
	change := db.Values{}
	if current.Status == models.MessageQueued {
		change["status"], change["error"] = status, failure
	}
	if current.ExternalID == nil && externalID != "" {
		change["external_id"] = externalID
	}
	if len(change) > 0 {
		if err := model.Update(ctx, &current, change); err != nil {
			return err
		}
	}
	*message = current
	return nil
}

func UpdateDelivery(ctx context.Context, workspaceID uuid.UUID, provider, externalID, reference string, status models.MessageStatus, failure *string) (bool, error) {
	if reference == "" && externalID == "" {
		return false, nil
	}
	query := model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("provider", provider).WhereEq("direction", "outbound").LockForUpdate()
	var message models.Message
	var err error
	if id, parseErr := uuid.Parse(reference); parseErr == nil {
		message, err = query.WhereEq("id", id).First(ctx)
	} else {
		err = sql.ErrNoRows
	}
	if db.IsNotFound(err) && externalID != "" {
		message, err = query.WhereEq("external_id", externalID).First(ctx)
	}
	if db.IsNotFound(err) {
		return false, nil
	}
	if err != nil || (message.ExternalID != nil && externalID != "" && externalID != *message.ExternalID) {
		return false, err
	}

	change := db.Values{}
	if message.ExternalID == nil && externalID != "" {
		change["external_id"] = externalID
	}
	rank := map[models.MessageStatus]int{models.MessageQueued: 0, models.MessageSent: 1, models.MessageFailed: 2, models.MessageDelivered: 3, models.MessageRead: 4}
	if rank[status] > rank[message.Status] {
		change["status"], change["error"] = status, failure
	}
	if len(change) == 0 {
		return true, nil
	}
	return true, model.Update(ctx, &message, change)
}

func insertMessage(ctx context.Context, message models.Message) (bool, error) {
	if message.ExternalID != nil {
		exists, err := model.Query[models.Message]().
			WhereEq("workspace_id", message.WorkspaceID).
			WhereEq("provider", message.Provider).
			WhereEq("external_id", *message.ExternalID).
			Exists(ctx)
		if err != nil || exists {
			return false, err
		}
	}

	if err := model.Create(ctx, &message); err != nil {
		return false, err
	}

	kind := "received"
	if message.Direction == "outbound" {
		kind = "sent"
	} else if message.ContactID != nil {
		if err := stopSequencesOnReply(ctx, message.WorkspaceID, *message.ContactID); err != nil {
			return false, err
		}
	}

	return true, events.Record(ctx, message.WorkspaceID, models.EntityMessage, message.ID, kind)
}

func withoutOwn(emails []string, own string) []string {
	kept := make([]string, 0, len(emails))
	for _, email := range emails {
		if email != "" && !strings.EqualFold(email, own) {
			kept = append(kept, strings.ToLower(email))
		}
	}

	return kept
}

func joinAddresses(addresses []mailboxes.Address) string {
	parts := make([]string, 0, len(addresses))
	for _, address := range addresses {
		parts = append(parts, address.Email)
	}

	return strings.Join(parts, ", ")
}

func snippetOf(message mailboxes.Message) string {
	if message.Snippet != "" {
		return message.Snippet
	}

	return strings.Join(strings.Fields(message.Body), " ")
}

func clipText(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}

	return text
}

func optional(text string) *string {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return &text
}

func stopSequencesOnReply(ctx context.Context, workspaceID, contactID uuid.UUID) error {
	type running struct {
		ID            uuid.UUID  `db:"id"`
		WorkflowRunID *uuid.UUID `db:"workflow_run_id"`
	}
	runs, err := db.Select[running](ctx, `SELECT e.id, e.workflow_run_id
        FROM sequence_enrollments e JOIN sequences s ON s.workspace_id = e.workspace_id AND s.id = e.sequence_id
        WHERE e.workspace_id = ? AND e.contact_id = ? AND e.status = 'active' AND s.stop_on_reply`, workspaceID, contactID)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, `UPDATE sequence_enrollments e SET status = 'stopped', next_run_at = NULL,
            stopped_reason = CASE WHEN e.next_run_at IS NULL THEN 'They replied while a step was held.' ELSE 'They replied.' END, updated_at = ?
        FROM sequences s
        WHERE e.workspace_id = ? AND e.contact_id = ? AND e.status = 'active'
          AND s.workspace_id = e.workspace_id AND s.id = e.sequence_id AND s.stop_on_reply`,
		date.Now(ctx), workspaceID, contactID)
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.WorkflowRunID != nil {
			if _, err := workflow.Cancel(ctx, workflow.RunID(run.WorkflowRunID.String()), "They replied."); err != nil {
				return err
			}
		}
	}
	return nil
}

const BookingSource = "calcom"

func FindWhatsAppSource(ctx context.Context, thread models.WhatsAppThread) (models.Message, error) {
	return model.Query[models.Message]().
		WhereEq("workspace_id", thread.WorkspaceID).WhereEq("channel", models.ChannelWhatsApp).
		WhereEq("direction", "inbound").WhereEq("thread_key", "wa:"+thread.ContactPhone).
		WhereRaw("channel_connection_id IS NOT DISTINCT FROM ?", thread.ChannelConnectionID).
		WhereRaw("metadata ->> 'whatsapp_source_id' IS NOT NULL").
		WhereRaw("sent_at >= ?", date.Now(ctx).Add(-24*time.Hour)).
		Scope(models.LiveMessages).OrderByDesc("sent_at").OrderByDesc("id").First(ctx)
}

func TrackWhatsAppBookingLink(ctx context.Context, conn models.BookingConnection, source models.Message, bookingURL *url.URL) error {
	expires := date.Now(ctx).AddDate(0, 0, 30).Unix()
	token, err := crypt.EncryptString(ctx, conn.ID.String()+"|"+source.ID.String()+"|"+strconv.FormatInt(expires, 10))
	if err != nil {
		return err
	}
	params := bookingURL.Query()
	params.Set("metadata[noria_booking]", token)
	params.Set("noria_booking", token)
	params.Set("utm_source", "noria")
	params.Set("utm_medium", "whatsapp")
	params.Set("utm_content", "noria:"+token)
	bookingURL.RawQuery = params.Encode()
	return nil
}

func bookingAttribution(ctx context.Context, conn models.BookingConnection, booking calcom.Booking) (models.JSONObject, error) {
	token := booking.NoriaAttribution()
	if token == "" || len(token) > 1024 {
		return nil, nil
	}
	clear, err := crypt.DecryptString(ctx, token)
	if err != nil {
		return nil, nil
	}
	parts := strings.Split(clear, "|")
	if len(parts) != 3 || parts[0] != conn.ID.String() {
		return nil, nil
	}
	sourceID, idErr := uuid.Parse(parts[1])
	expires, expiryErr := strconv.ParseInt(parts[2], 10, 64)
	if idErr != nil || expiryErr != nil || date.Now(ctx).Unix() > expires {
		return nil, nil
	}
	source, err := model.Query[models.Message]().WhereEq("workspace_id", conn.WorkspaceID).WhereEq("id", sourceID).
		WhereEq("channel", models.ChannelWhatsApp).WhereEq("direction", "inbound").
		WhereRaw("metadata ->> 'whatsapp_source_id' IS NOT NULL").Scope(models.LiveMessages).First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return models.JSONObject{
		"whatsapp_source_message": source.ID.String(), "whatsapp_source_id": source.Metadata.V["whatsapp_source_id"],
	}, nil
}

type BookingOutcome struct {
	Activity models.Activity
	Contact  models.Contact
	Kind     string
}

func RecordBooking(ctx context.Context, connection models.BookingConnection, event calcom.Event) (*BookingOutcome, error) {
	ctx = events.As(ctx, nil, events.SourceSync)
	booking := event.Payload
	if booking.UID == "" {
		return nil, nil
	}

	find := func(uid string) (models.Activity, bool, error) {
		if uid == "" {
			return models.Activity{}, false, nil
		}
		found, err := model.Query[models.Activity]().
			WhereEq("workspace_id", connection.WorkspaceID).
			WhereEq("source", BookingSource).
			WhereEq("external_id", uid).
			First(ctx)
		if db.IsNotFound(err) {
			return found, false, nil
		}

		return found, err == nil, err
	}

	existing, found, err := find(booking.UID)
	if err != nil {
		return nil, err
	}
	if !found && event.Trigger == "BOOKING_RESCHEDULED" {
		if existing, found, err = find(booking.RescheduleUID); err != nil {
			return nil, err
		}
	}

	switch event.Trigger {
	case "BOOKING_CANCELLED", "BOOKING_REJECTED":
		if !found || existing.DeletedAt != nil {
			return nil, nil
		}
		note := "Canceled in Cal.com."
		if booking.CancellationReason != "" {
			note = "Canceled in Cal.com: " + booking.CancellationReason
		}
		err := model.Update(ctx, &existing, db.Values{"body": optional(appendLine(existing.Body, note)), "deleted_at": date.Now(ctx)})
		return &BookingOutcome{Activity: existing, Kind: "cancelled"}, err
	case "BOOKING_NO_SHOW_UPDATED":
		if !found {
			return nil, nil
		}
		err := model.Update(ctx, &existing, db.Values{"body": optional(appendLine(existing.Body, "Marked as a no-show in Cal.com."))})
		return nil, err
	case "BOOKING_CREATED", "BOOKING_RESCHEDULED":
	default:
		return nil, nil
	}

	guest, ok := booking.Guest()
	if !ok {
		return nil, nil
	}
	contact, err := bookingContact(ctx, connection, guest)
	if err != nil {
		return nil, err
	}
	linked, err := linkContact(ctx, connection.WorkspaceID, contact)
	if err != nil {
		return nil, err
	}

	start, end := booking.StartTime.UTC(), booking.EndTime.UTC()
	var completed *time.Time
	if end.Before(date.Now(ctx)) {
		completed = &end
	}
	var ends *time.Time
	if end.After(start) {
		ends = &end
	}
	subject := clipText(strings.TrimSpace(booking.Title), 256)
	if subject == "" {
		subject = "Booked meeting"
	}
	var lines []string
	for _, line := range []string{booking.Description, booking.AdditionalNotes} {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	if place := cmpOr(booking.Metadata.VideoCallURL, booking.Location); place != "" {
		lines = append(lines, "Where: "+place)
	}
	body := optional(clipText(strings.Join(lines, "\n\n"), 10000))
	attribution, err := bookingAttribution(ctx, connection, booking)
	if err != nil {
		return nil, err
	}

	if found {
		kind := "rescheduled"
		if event.Trigger == "BOOKING_CREATED" {
			kind = ""
		}
		updates := db.Values{
			"subject": subject, "body": body, "due_at": start, "ends_at": ends, "completed_at": completed,
			"external_id": booking.UID, "deleted_at": nil,
		}
		if len(attribution) != 0 && existing.Metadata.V["whatsapp_source_message"] == nil {
			metadata := existing.Metadata.V
			if metadata == nil {
				metadata = models.JSONObject{}
			}
			for k, v := range attribution {
				metadata[k] = v
			}
			updates["metadata"] = db.NewJSON(metadata)
		}
		err := model.Update(ctx, &existing, updates)
		if kind == "" {
			return nil, err
		}
		return &BookingOutcome{Activity: existing, Contact: contact, Kind: kind}, err
	}

	uid := booking.UID
	source := BookingSource
	activity := models.Activity{
		WorkspaceID: connection.WorkspaceID,
		Kind:        models.ActivityMeeting,
		Subject:     subject,
		Body:        body,
		DueAt:       &start,
		EndsAt:      ends,
		CompletedAt: completed,
		AssigneeID:  &connection.UserID,
		CreatorID:   connection.UserID,
		DealID:      linked.dealID,
		CompanyID:   linked.companyID,
		ContactID:   linked.contactID,
		PartnerID:   linked.partnerID,
		Source:      &source,
		ExternalID:  &uid,
	}
	if len(attribution) != 0 {
		activity.Metadata = db.NewJSON(attribution)
	}
	if err := model.Create(ctx, &activity); err != nil {
		return nil, err
	}

	return &BookingOutcome{Activity: activity, Contact: contact, Kind: "booked"}, nil
}

func bookingContact(ctx context.Context, connection models.BookingConnection, guest calcom.Person) (models.Contact, error) {
	email := strings.ToLower(strings.TrimSpace(guest.Email))
	found, err := contactsByEmail(ctx, connection.WorkspaceID, []string{email})
	if err != nil {
		return models.Contact{}, err
	}
	if len(found) > 0 {
		return found[0], nil
	}

	first, last, _ := strings.Cut(strings.TrimSpace(guest.Name), " ")
	if first == "" {
		first, _, _ = strings.Cut(email, "@")
	}
	contact := models.Contact{
		WorkspaceID: connection.WorkspaceID,
		FirstName:   clipText(first, 128),
		LastName:    optional(clipText(strings.TrimSpace(last), 128)),
		Email:       &email,
		OwnerID:     &connection.UserID,
	}

	return contact, model.Create(ctx, &contact)
}

func appendLine(text *string, line string) string {
	if text == nil || strings.TrimSpace(*text) == "" {
		return line
	}

	return *text + "\n\n" + line
}

func cmpOr(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}

	return ""
}
