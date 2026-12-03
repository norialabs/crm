package actions

import (
	"context"
	"regexp"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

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
	contactID      *uuid.UUID
	organizationID *uuid.UUID
	dealID         *uuid.UUID
	partnerID      *uuid.UUID
}

func linkContact(ctx context.Context, workspaceID uuid.UUID, contact models.Contact) (link, error) {
	linked := link{contactID: &contact.ID, organizationID: contact.OrganizationID, partnerID: contact.PartnerID}

	deal, err := model.Query[models.Deal]().
		WhereEq("workspace_id", workspaceID).
		Scope(models.OpenDeals).
		WhereGroup(func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			q = q.WhereEq("contact_id", contact.ID)
			if contact.OrganizationID != nil {
				q = q.OrWhereEq("organization_id", *contact.OrganizationID)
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
		OrganizationID:      linked.organizationID,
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
		WorkspaceID:    connection.WorkspaceID,
		Kind:           models.ActivityMeeting,
		Subject:        subject,
		Body:           optional(clipText(event.Description, 10000)),
		DueAt:          &start,
		EndsAt:         ends,
		CompletedAt:    completed,
		AssigneeID:     &connection.UserID,
		CreatorID:      connection.UserID,
		DealID:         linked.dealID,
		OrganizationID: linked.organizationID,
		ContactID:      linked.contactID,
		Source:         &source,
		ExternalID:     &event.ExternalID,
	}

	return true, model.Create(ctx, &activity)
}

type Inbound struct {
	Channel    models.Channel
	From       string
	FromName   string
	Text       string
	ExternalID string
	ThreadKey  string
	SentAt     time.Time
}

func RecordInbound(ctx context.Context, workspaceID uuid.UUID, inbound Inbound) (models.Message, error) {
	ctx = events.As(ctx, nil, events.SourceSync)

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

	message := models.Message{
		WorkspaceID:    workspaceID,
		Channel:        inbound.Channel,
		Direction:      "inbound",
		Provider:       "reach",
		ExternalID:     optional(inbound.ExternalID),
		ThreadKey:      optional(inbound.ThreadKey),
		FromAddress:    optional(inbound.From),
		FromName:       optional(inbound.FromName),
		BodyText:       optional(clipText(inbound.Text, 200_000)),
		Snippet:        optional(clipText(inbound.Text, 512)),
		Status:         models.MessageReceived,
		SentAt:         inbound.SentAt,
		ContactID:      linked.contactID,
		OrganizationID: linked.organizationID,
		DealID:         linked.dealID,
		PartnerID:      linked.partnerID,
	}
	inserted, err := insertMessage(ctx, message)
	if err != nil || !inserted {
		return message, err
	}

	return message, ConsentFromReply(ctx, workspaceID, contact.ID, inbound.Channel, inbound.Text)
}

func RecordOutbound(ctx context.Context, message *models.Message) error {
	if err := model.Create(ctx, message); err != nil {
		return err
	}

	return events.Record(ctx, message.WorkspaceID, models.EntityMessage, message.ID, "sent")
}

func UpdateDelivery(ctx context.Context, workspaceID uuid.UUID, reference string, status models.MessageStatus, failure *string) error {
	query := model.Query[models.Message]().WhereEq("workspace_id", workspaceID)
	if id, err := uuid.Parse(reference); err == nil {
		query = query.WhereEq("id", id)
	} else {
		query = query.WhereEq("provider", "reach").WhereEq("external_id", reference)
	}

	message, err := query.First(ctx)
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	rank := map[models.MessageStatus]int{models.MessageQueued: 0, models.MessageSent: 1, models.MessageDelivered: 2, models.MessageRead: 3, models.MessageFailed: 4}
	if rank[status] <= rank[message.Status] && status != models.MessageFailed {
		return nil
	}

	return model.Update(ctx, &message, db.Values{"status": status, "error": failure})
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
	_, err := db.Exec(ctx, `UPDATE sequence_enrollments e SET status = 'stopped', next_run_at = NULL,
            stopped_reason = 'They replied.', updated_at = ?
        FROM sequences s
        WHERE e.workspace_id = ? AND e.contact_id = ? AND e.status = 'active'
          AND s.workspace_id = e.workspace_id AND s.id = e.sequence_id AND s.stop_on_reply`,
		date.Now(ctx), workspaceID, contactID)

	return err
}
