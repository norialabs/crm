package actions

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/storage"

	"app/events"
	"app/models"
	"app/tenancy"
)

func LatestConsent(ctx context.Context, workspaceID, contactID uuid.UUID, channel string) (*models.Consent, error) {
	consent, err := model.Query[models.Consent]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("contact_id", contactID).
		WhereEq("channel", channel).
		OrderByDesc("recorded_at").
		OrderByDesc("id").
		First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}

	return &consent, err
}

func Reachable(ctx context.Context, workspaceID, contactID uuid.UUID, channel models.Channel, outreach bool) (bool, string, error) {
	latest, err := LatestConsent(ctx, workspaceID, contactID, string(channel))
	if err != nil {
		return false, "", err
	}
	if latest != nil && latest.Status == "withdrawn" {
		return false, fmt.Sprintf("They opted out of %s on %s.", channelName(channel), latest.RecordedAt.Format("2 January 2006")), nil
	}
	if !outreach || (latest != nil && latest.Status == "granted") {
		return true, "", nil
	}

	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return false, "", err
	}
	if workspace.OutreachNeedsConsent {
		return false, fmt.Sprintf("There is no recorded consent for %s outreach.", channelName(channel)), nil
	}

	return true, "", nil
}

func RecordConsent(ctx context.Context, consent models.Consent) error {
	if consent.RecordedAt.IsZero() {
		consent.RecordedAt = date.Now(ctx)
	}
	if err := model.Create(ctx, &consent); err != nil {
		return err
	}

	summary := consent.Channel + " " + consent.Status

	return events.Record(ctx, consent.WorkspaceID, models.EntityContact, consent.ContactID, "consent_changed",
		events.Change{Field: "consent", After: &summary})
}

var optOutWords = []string{"stop", "acha", "unsubscribe", "stop all", "cancel"}
var optInWords = []string{"start", "anza", "subscribe"}

func ConsentFromReply(ctx context.Context, workspaceID, contactID uuid.UUID, channel models.Channel, text string) error {
	word := strings.ToLower(strings.TrimSpace(strings.Trim(text, ".!")))

	status := ""
	switch {
	case containsWord(optOutWords, word):
		status = "withdrawn"
	case containsWord(optInWords, word):
		status = "granted"
	default:
		return nil
	}

	return RecordConsent(ctx, models.Consent{
		WorkspaceID: workspaceID, ContactID: contactID, Channel: string(channel), Status: status,
		Basis: "consent", Source: "Replied " + strings.ToUpper(word),
	})
}

type Export struct {
	ExportedAt  time.Time                   `json:"exported_at"`
	Contact     models.Contact              `json:"contact"`
	Fields      []map[string]string         `json:"custom_fields"`
	Tags        []string                    `json:"tags"`
	Consents    []models.Consent            `json:"consents"`
	Activities  []models.Activity           `json:"activities"`
	Messages    []models.Message            `json:"messages"`
	Deals       []map[string]any            `json:"deals"`
	Attachments []models.Attachment         `json:"attachments"`
	History     []models.RecordEvent        `json:"history"`
	Enrollments []models.SequenceEnrollment `json:"sequence_enrollments"`
	Assistant   []AssistantChange           `json:"assistant_changes"`
}

type AssistantChange struct {
	Tool      string    `json:"tool"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

const assistantContact = `((entity = 'contact' AND record_id = ?::uuid)
    OR arguments @> jsonb_build_object('contact_id', ?::text)
    OR arguments @> jsonb_build_object('entity', 'contact', 'id', ?::text))`

func contactIdentifiers(ctx context.Context, contact models.Contact) ([]byte, error) {
	identifiers, err := db.Select[string](ctx, `SELECT DISTINCT value FROM record_event_changes c
        JOIN record_events e ON e.workspace_id = c.workspace_id AND e.id = c.record_event_id
        CROSS JOIN LATERAL (VALUES (c.before_value), (c.after_value)) AS v(value)
        WHERE c.workspace_id = ? AND e.entity = 'contact' AND e.record_id = ? AND c.field IN ('email', 'phone')
          AND nullif(value, '') IS NOT NULL`, contact.WorkspaceID, contact.ID)
	if err != nil {
		return nil, err
	}
	identifiers = append(identifiers, contact.ID.String())
	if contact.Email != nil {
		identifiers = append(identifiers, *contact.Email)
	}
	if contact.Phone != nil {
		identifiers = append(identifiers, *contact.Phone)
	}

	return json.Marshal(identifiers)
}

func ExportContact(ctx context.Context, workspaceID, contactID, handlerID uuid.UUID) (Export, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (Export, error) {
		var export Export
		var err error
		export.ExportedAt = date.Now(ctx)

		if export.Contact, err = model.Query[models.Contact]().With("company").WhereEq("workspace_id", workspaceID).WhereEq("id", contactID).Scope(models.LiveContacts).First(ctx); err != nil {
			return export, err
		}

		fields, err := db.Select[struct {
			Label string `json:"label"`
			Value string `json:"value"`
		}](ctx, `SELECT f.label, coalesce(o.label, v.text_value, v.number_value::text, v.minor_value::text, v.date_value::text, v.boolean_value::text, '') AS value
            FROM custom_field_values v JOIN custom_fields f ON f.workspace_id = v.workspace_id AND f.id = v.custom_field_id
            LEFT JOIN custom_field_options o ON o.workspace_id = v.workspace_id AND o.id = v.option_id
            WHERE v.workspace_id = ? AND v.contact_id = ?`, workspaceID, contactID)
		if err != nil {
			return export, err
		}
		for _, field := range fields {
			export.Fields = append(export.Fields, map[string]string{"field": field.Label, "value": field.Value})
		}

		if export.Tags, err = db.Select[string](ctx, `SELECT t.name FROM taggings g JOIN tags t ON t.workspace_id = g.workspace_id AND t.id = g.tag_id
            WHERE g.workspace_id = ? AND g.contact_id = ?`, workspaceID, contactID); err != nil {
			return export, err
		}
		if export.Consents, err = model.Query[models.Consent]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).OrderBy("recorded_at").Get(ctx); err != nil {
			return export, err
		}
		if export.Activities, err = model.Query[models.Activity]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).Scope(models.LiveActivities).OrderBy("created_at").Get(ctx); err != nil {
			return export, err
		}
		if export.Messages, err = model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).Scope(models.LiveMessages).OrderBy("sent_at").Get(ctx); err != nil {
			return export, err
		}
		deals, err := model.Query[models.Deal]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).Scope(models.LiveDeals).Get(ctx)
		if err != nil {
			return export, err
		}
		for _, deal := range deals {
			export.Deals = append(export.Deals, map[string]any{"title": deal.Title, "status": deal.Status, "created_at": deal.CreatedAt})
		}
		if export.Attachments, err = model.Query[models.Attachment]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).Scope(models.LiveAttachments).Get(ctx); err != nil {
			return export, err
		}
		if export.History, err = model.Query[models.RecordEvent]().With("changes").WhereEq("workspace_id", workspaceID).WhereEq("entity", models.EntityContact).WhereEq("record_id", contactID).OrderBy("occurred_at").Get(ctx); err != nil {
			return export, err
		}
		if export.Enrollments, err = model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspaceID).WhereEq("contact_id", contactID).Get(ctx); err != nil {
			return export, err
		}
		viewer, _ := tenancy.Current(ctx)
		if !viewer.Partners {
			export.Contact.ForgetPartner()
			for i := range export.Activities {
				export.Activities[i].ForgetPartner()
			}
			models.HideMessagePartners(export.Messages)
			for i := range export.Attachments {
				export.Attachments[i].PartnerID = nil
			}
			export.History = models.WithoutPartnerChanges(export.History)
		}
		id := contactID.String()
		if export.Assistant, err = db.Select[AssistantChange](ctx, `SELECT tool, status, created_at FROM agent_actions
            WHERE workspace_id = ? AND (? OR requester_id = ?) AND `+assistantContact+` ORDER BY created_at, id`,
			workspaceID, viewer.Role.CanManageWorkspace(), handlerID, id, id, id); err != nil {
			return export, err
		}

		request := models.DataRequest{WorkspaceID: workspaceID, ContactID: contactID, Kind: "access", HandlerID: handlerID, CompletedAt: date.Now(ctx)}

		return export, model.Create(ctx, &request)
	})
}

func AssistantEpochKey(workspaceID uuid.UUID) string {
	return "assistant:epoch:" + workspaceID.String()
}

func EraseContact(ctx context.Context, workspaceID, contactID, handlerID uuid.UUID, note *string) error {
	var paths []string

	err := tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		contact, err := model.Query[models.Contact]().WhereEq("workspace_id", workspaceID).WhereEq("id", contactID).First(ctx)
		if err != nil {
			return err
		}
		identifiers, err := contactIdentifiers(ctx, contact)
		if err != nil {
			return err
		}
		now := date.Now(ctx)

		statements := []string{
			`UPDATE contacts SET first_name = 'Erased contact', last_name = NULL, job_title = NULL, email = NULL, phone = NULL,
                notes = NULL, metadata = '{}'::jsonb, deleted_at = coalesce(deleted_at, ?), updated_at = ? WHERE workspace_id = ? AND id = ?`,
			`DELETE FROM custom_field_values WHERE workspace_id = ? AND contact_id = ?`,
			`DELETE FROM taggings WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE whatsapp_campaign_recipients SET phone = NULL, parameters = '[]'::jsonb, status = CASE WHEN status = 'pending' THEN 'skipped' ELSE status END
				WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE messages SET body_text = NULL, snippet = NULL, subject = NULL, from_address = NULL, from_name = NULL,
                to_addresses = NULL, cc_addresses = NULL, ai_summary = NULL, metadata = '{}'::jsonb, deleted_at = coalesce(deleted_at, ?), updated_at = ?
                WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE activities SET body = NULL, metadata = '{}'::jsonb, updated_at = ? WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE form_submissions SET payload = '{}'::jsonb WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE sequence_enrollments SET status = 'stopped', next_run_at = NULL, stopped_reason = 'Their data was erased.', updated_at = ?
                WHERE workspace_id = ? AND contact_id = ? AND status = 'active'`,
			`DELETE FROM ai_insights WHERE workspace_id = ? AND contact_id = ?`,
			`UPDATE record_event_changes c SET before_value = NULL, after_value = NULL
                FROM record_events e WHERE c.workspace_id = e.workspace_id AND c.record_event_id = e.id
                AND e.workspace_id = ? AND e.entity = 'contact' AND e.record_id = ?`,
		}
		arguments := [][]any{
			{now, now, workspaceID, contactID},
			{workspaceID, contactID},
			{workspaceID, contactID},
			{workspaceID, contactID},
			{now, now, workspaceID, contactID},
			{now, workspaceID, contactID},
			{workspaceID, contactID},
			{now, workspaceID, contactID},
			{workspaceID, contactID},
			{workspaceID, contactID},
		}
		if contact.Phone != nil && strings.TrimSpace(*contact.Phone) != "" {
			statements = append(statements, `DELETE FROM whatsapp_threads WHERE workspace_id = ? AND (contact_id = ? OR (contact_id IS NULL AND contact_phone = ?))`)
			arguments = append(arguments, []any{workspaceID, contactID, *contact.Phone})
		} else {
			statements = append(statements, `DELETE FROM whatsapp_threads WHERE workspace_id = ? AND contact_id = ?`)
			arguments = append(arguments, []any{workspaceID, contactID})
		}
		statements = append(statements, `UPDATE agent_actions SET arguments = '{}'::jsonb, summary = 'Erased', previous_value = NULL,
                applied_value = NULL, error = NULL, decided_at = coalesce(decided_at, ?), updated_at = ?,
                status = CASE WHEN status = 'proposed' THEN 'dismissed' ELSE status END
                WHERE workspace_id = ? AND (`+assistantContact+` OR EXISTS (
                    SELECT 1 FROM jsonb_array_elements_text(?::jsonb) AS v(value)
                    WHERE value <> '' AND strpos(lower(concat_ws(' ', arguments::text, previous_value, applied_value, summary, error)), lower(value)) > 0))`)
		id := contactID.String()
		arguments = append(arguments, []any{now, now, workspaceID, id, id, id, string(identifiers)})
		for index, statement := range statements {
			if _, err := db.Exec(ctx, statement, arguments[index]...); err != nil {
				return fmt.Errorf("erase contact: %w", err)
			}
		}

		if paths, err = db.Select[string](ctx, "SELECT path FROM attachments WHERE workspace_id = ? AND contact_id = ?", workspaceID, contactID); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "UPDATE attachments SET deleted_at = coalesce(deleted_at, ?), file_name = 'erased', label = NULL, updated_at = ? WHERE workspace_id = ? AND contact_id = ?",
			now, now, workspaceID, contactID); err != nil {
			return err
		}

		request := models.DataRequest{WorkspaceID: workspaceID, ContactID: contact.ID, Kind: "erasure", HandlerID: handlerID, Note: note, CompletedAt: now}
		if err := model.Create(ctx, &request); err != nil {
			return err
		}

		return events.Record(ctx, workspaceID, models.EntityContact, contact.ID, "erased")
	})
	if err != nil {
		return err
	}
	if err := cache.Put(ctx, AssistantEpochKey(workspaceID), uuid.NewV7().String(), 30*24*time.Hour); err != nil {
		return err
	}

	for _, path := range paths {
		if err := storage.Delete(ctx, path); err != nil {
			return err
		}
	}

	return nil
}

func PurgeMessages(ctx context.Context) error {
	ctx = tenancy.Without(ctx)

	type policy struct {
		ID   uuid.UUID `json:"id"`
		Days int32     `json:"message_retention_days"`
	}
	policies, err := db.Select[policy](ctx, "SELECT id, message_retention_days AS days FROM workspaces WHERE message_retention_days IS NOT NULL AND deletion_requested_at IS NULL")
	if err != nil {
		return err
	}

	for _, workspace := range policies {
		err := tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			cutoff := date.Now(ctx).AddDate(0, 0, -int(workspace.Days))
			_, err := db.Exec(ctx, `UPDATE messages SET body_text = NULL, snippet = NULL, ai_summary = NULL,
                deleted_at = coalesce(deleted_at, ?), updated_at = ? WHERE workspace_id = ? AND sent_at < ? AND body_text IS NOT NULL`,
				date.Now(ctx), date.Now(ctx), workspace.ID, cutoff)
			return err
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func channelName(channel models.Channel) string {
	switch channel {
	case models.ChannelWhatsApp:
		return "WhatsApp"
	case models.ChannelSMS:
		return "SMS"
	}

	return string(channel)
}

func containsWord(words []string, word string) bool {
	for _, candidate := range words {
		if candidate == word {
			return true
		}
	}

	return false
}
