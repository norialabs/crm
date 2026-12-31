package messages

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"
	"go.laravel.com/workflow"

	"app/actions"
	"app/channels"
	"app/events"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/tenancy"
)

var Workflows = []any{WhatsAppCampaignRun{}}

type CampaignDraft struct {
	Name         string     `json:"name"`
	ConnectionID uuid.UUID  `json:"connection_id"`
	Template     string     `json:"template"`
	Language     string     `json:"language"`
	TagID        *uuid.UUID `json:"tag_id"`
	ViewID       *uuid.UUID `json:"view_id"`
	Parameters   []string   `json:"parameters"`
}

func (f *CampaignDraft) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.ConnectionID, rule.Required),
		rule.Field(&f.Template, rule.Required, rule.Max(128), rule.Regex(`^[a-z0-9_]+$`)),
		rule.Field(&f.Language, rule.Required, rule.Max(16), rule.Regex(`^[a-zA-Z_]+$`)),
		rule.Field(&f.Parameters, rule.Max(32)),
	)
}

func campaignManager(r *web.Request) (tenancy.Tenant, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, err
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return tenant, web.Errorf(http.StatusNotFound, "WhatsApp is not enabled.")
	}
	if !tenant.Capabilities.WhatsAppCampaigns {
		return tenant, web.Errorf(http.StatusForbidden, "WhatsApp campaigns require the Growth plan or higher.")
	}
	return tenant, tenant.RequireManager()
}

func campaignTemplate(ctx context.Context, route channels.Route, name, language string, parameters int) (channels.ApprovedTemplate, error) {
	if route.Provider != channels.WhatsAppCloud {
		return channels.ApprovedTemplate{}, lookups.Invalid("connection_id", "Choose an enabled Meta sender.")
	}
	cursor := ""
	for range 20 {
		templates, next, err := channels.ApprovedWhatsAppTemplates(ctx, route.WhatsApp, cursor)
		if err != nil {
			return channels.ApprovedTemplate{}, err
		}
		for _, template := range templates {
			if template.Name == name && template.Language == language && template.Parameters == parameters {
				return template, nil
			}
		}
		if next == "" || next == cursor {
			break
		}
		cursor = next
	}
	return channels.ApprovedTemplate{}, lookups.Invalid("template", "Choose an approved template and supply one value per numbered body variable.")
}

func WhatsAppCampaigns(r *web.Request) *web.Response {
	tenant, err := campaignManager(r)
	if err != nil {
		return web.Fail(err)
	}
	const pageSize = 25
	page := r.Page(pageSize).Number
	type totals struct {
		CampaignID uuid.UUID `json:"campaign_id"`
		Status     string    `json:"status"`
		Count      int       `json:"count"`
	}
	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (map[string]any, error) {
		campaigns, err := model.Query[models.WhatsAppCampaign]().WhereEq("workspace_id", tenant.WorkspaceID).
			OrderByDesc("created_at").OrderByDesc("id").Offset((page - 1) * pageSize).Limit(pageSize + 1).Get(ctx)
		if err != nil {
			return nil, err
		}
		more := len(campaigns) > pageSize
		if more {
			campaigns = campaigns[:pageSize]
		}
		ids := make([]uuid.UUID, 0, len(campaigns))
		for _, campaign := range campaigns {
			ids = append(ids, campaign.ID)
		}
		counts := []totals{}
		if len(ids) != 0 {
			counts, err = db.Select[totals](ctx, `SELECT r.campaign_id,
				CASE WHEN m.status IN ('delivered','read') THEN m.status
					 WHEN m.status = 'failed' AND r.status IN ('sent','unknown','submitting') THEN 'delivery_failed'
					 WHEN m.status = 'sent' AND r.status IN ('unknown','submitting') THEN 'sent'
					 WHEN r.status = 'submitting' THEN 'unknown' ELSE r.status END AS status, count(*) AS count
				FROM whatsapp_campaign_recipients r
				LEFT JOIN messages m ON m.workspace_id = r.workspace_id AND m.id = r.message_id
				WHERE r.workspace_id = ? AND r.campaign_id = ANY(?::uuid[]) GROUP BY 1, 2
				UNION ALL SELECT campaign_id, 'replied', count(*) FROM whatsapp_campaign_recipients
				WHERE workspace_id = ? AND campaign_id = ANY(?::uuid[]) AND replied_at IS NOT NULL GROUP BY campaign_id`,
				tenant.WorkspaceID, ids, tenant.WorkspaceID, ids)
			if err != nil {
				return nil, err
			}
		}
		tags, err := records.Tags(ctx, tenant)
		if err != nil {
			return nil, err
		}
		views, err := records.Views(ctx, tenant, models.EntityContact)
		return map[string]any{"campaigns": campaigns, "page": page, "more": more, "counts": counts, "tags": tags, "views": views}, err
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(props)
}

func DraftWhatsAppCampaign(r *web.Request) *web.Response {
	tenant, err := campaignManager(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[CampaignDraft]()
	if err != nil {
		return web.Fail(err)
	}
	route, err := channels.ConnectionRoute(r, tenant.WorkspaceID, &form.ConnectionID, models.ChannelWhatsApp)
	if err != nil {
		return web.Fail(err)
	}
	if route.ConnectionID == nil || *route.ConnectionID != form.ConnectionID {
		return web.Fail(lookups.Invalid("connection_id", "Choose an enabled Meta sender."))
	}
	if form.TagID != nil && form.ViewID != nil {
		return web.Fail(lookups.Invalid("view_id", "Choose a contact view or a tag."))
	}
	for _, parameter := range form.Parameters {
		if len(parameter) > 256 || strings.TrimSpace(parameter) == "" {
			return web.Fail(lookups.Invalid("parameters", "Use a nonempty value of up to 256 bytes for each variable."))
		}
	}
	template, err := campaignTemplate(r, route, form.Template, form.Language, len(form.Parameters))
	if err != nil {
		return web.Fail(err)
	}
	result, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (map[string]any, error) {
		filters := records.AccountFilters{Tag: form.TagID}
		if form.ViewID != nil {
			view, err := model.Query[models.SavedView]().WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("id", *form.ViewID).WhereEq("entity", models.EntityContact).
				WhereGroup(func(q *model.Builder[models.SavedView]) *model.Builder[models.SavedView] {
					return q.WhereEq("owner_id", tenant.UserID).OrWhereEq("shared", true)
				}).First(ctx)
			if db.IsNotFound(err) {
				return nil, lookups.Invalid("view_id", "Pick a contact view you can access.")
			}
			if err != nil {
				return nil, err
			}
			request := *r
			request.Request = r.Request.Clone(ctx)
			request.URL.RawQuery = view.Query
			if err := request.QueryInto(&filters); err != nil {
				return nil, lookups.Invalid("view_id", "This saved view's filters could not be read.")
			}
		}
		contacts, err := records.ContactListing(tenant, filters).With("company").Limit(10001).Get(ctx)
		if err != nil {
			return nil, err
		}
		if len(contacts) > 10000 {
			return nil, lookups.Invalid("tag_id", "Choose a smaller audience.")
		}
		type contactConsent struct {
			ContactID uuid.UUID
			Status    string
		}
		consents := map[uuid.UUID]string{}
		if len(contacts) > 0 {
			ids := make([]uuid.UUID, len(contacts))
			for i, contact := range contacts {
				ids[i] = contact.ID
			}
			rows, err := db.Select[contactConsent](ctx, `SELECT DISTINCT ON (contact_id) contact_id, status
				FROM contact_consents WHERE workspace_id = ? AND channel = 'whatsapp' AND contact_id = ANY(?::uuid[])
				ORDER BY contact_id, recorded_at DESC, id DESC`, tenant.WorkspaceID, ids)
			if err != nil {
				return nil, err
			}
			for _, row := range rows {
				consents[row.ContactID] = row.Status
			}
		}
		campaign := models.WhatsAppCampaign{
			WorkspaceID: tenant.WorkspaceID, ChannelConnectionID: &form.ConnectionID, CreatorID: &tenant.UserID,
			SenderPhoneID: route.WhatsApp.PhoneNumberID, SenderBusinessID: route.WhatsApp.BusinessAccountID,
			Name: strings.TrimSpace(form.Name), TemplateName: template.Name, TemplateLanguage: template.Language,
			TemplateBody: template.Body, TemplateFingerprint: template.Fingerprint, ParameterCount: template.Parameters, Status: "draft",
		}
		var recipients []models.WhatsAppCampaignRecipient
		phones := map[string]bool{}
		skipped := map[string]int{}
		for _, contact := range contacts {
			phone, ok := models.NormalizePhone(valueOr(contact.Phone))
			switch {
			case !ok:
				skipped["invalid_phone"]++
			case consents[contact.ID] != "granted":
				skipped["no_current_consent"]++
			case phones[phone]:
				skipped["duplicate_phone"]++
			default:
				parameters, valid := campaignParameters(form.Parameters, contact, tenant.Name)
				if !valid {
					skipped["missing_variables"]++
					continue
				}
				phones[phone] = true
				recipients = append(recipients, models.WhatsAppCampaignRecipient{
					WorkspaceID: tenant.WorkspaceID, ContactID: contact.ID, Phone: &phone, Status: "pending",
					Parameters: db.NewJSON(parameters),
				})
			}
		}
		if len(recipients) > 1000 {
			return nil, lookups.Invalid("tag_id", "Choose an audience with at most 1,000 reachable recipients.")
		}
		campaign.Excluded = len(contacts) - len(recipients)
		if err := model.Create(ctx, &campaign); err != nil {
			return nil, err
		}
		if len(recipients) > 0 {
			now := date.Now(ctx)
			rows := make([]db.Values, 0, len(recipients))
			for _, recipient := range recipients {
				rows = append(rows, db.Values{
					"id": uuid.NewV7(), "workspace_id": tenant.WorkspaceID, "campaign_id": campaign.ID,
					"contact_id": recipient.ContactID, "phone": recipient.Phone, "parameters": recipient.Parameters,
					"created_at": now, "updated_at": now,
				})
			}
			if err := db.Table("whatsapp_campaign_recipients").Insert(ctx, rows...); err != nil {
				return nil, err
			}
		}
		sample := template.Body
		if len(recipients) > 0 {
			sample = template.Fill(recipients[0].Parameters.V)
		}
		return map[string]any{"campaign": campaign, "reachable": len(recipients), "skipped": skipped, "sample": sample}, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(result)
}

var campaignMergeField = regexp.MustCompile(`\{\{\s*([a-z_]+)\s*(?:\|([^{}]*))?\}\}`)

func campaignParameters(form []string, contact models.Contact, workspace string) ([]string, bool) {
	values := map[string]string{
		"first_name": contact.FirstName, "last_name": valueOr(contact.LastName), "full_name": contact.FullName(), "workspace": workspace,
	}
	if contact.Company != nil {
		values["company"] = contact.Company.Name
	}
	parameters := make([]string, 0, len(form))
	for _, parameter := range form {
		complete := true
		rendered := campaignMergeField.ReplaceAllStringFunc(parameter, func(raw string) string {
			match := campaignMergeField.FindStringSubmatch(raw)
			value, supported := values[match[1]]
			if match[1] == "company" && value == "" {
				supported = true
			}
			value = strings.TrimSpace(value)
			if value == "" {
				value = strings.TrimSpace(match[2])
			}
			complete = complete && supported && value != ""
			return value
		})
		rendered = strings.Join(strings.Fields(rendered), " ")
		if !complete || strings.Contains(rendered, "{{") || rendered == "" || len(rendered) > 256 {
			return nil, false
		}
		parameters = append(parameters, rendered)
	}
	return parameters, true
}

type CampaignDecision struct {
	Action  string `json:"action"`
	Confirm bool   `json:"confirm"`
}

func (f *CampaignDecision) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Action, rule.Required, rule.In("launch", "cancel", "resume", "retry")))
}

func UpdateWhatsAppCampaign(r *web.Request) *web.Response {
	tenant, err := campaignManager(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "campaign")
	if err != nil {
		return web.Fail(err)
	}
	decision, err := r.Validate[CampaignDecision]()
	if err != nil {
		return web.Fail(err)
	}
	if !decision.Confirm {
		return web.Fail(lookups.Invalid("confirm", "Confirm the campaign action."))
	}
	campaign, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppCampaign, error) {
		return campaignQuery(tenant.WorkspaceID, id).First(ctx)
	})
	if db.IsNotFound(err) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}
	if decision.Action != "cancel" {
		if campaign.ChannelConnectionID == nil {
			return web.Fail(lookups.Invalid("connection_id", "The original sender has been removed."))
		}
		route, err := channels.ConnectionRoute(r, tenant.WorkspaceID, campaign.ChannelConnectionID, models.ChannelWhatsApp)
		if err != nil {
			return web.Fail(err)
		}
		if !campaignUsesSender(campaign, route) {
			return web.Fail(lookups.Invalid("connection_id", "This sender's Meta number or account changed. Create a new preview."))
		}
		template, err := campaignTemplate(r, route, campaign.TemplateName, campaign.TemplateLanguage, campaign.ParameterCount)
		if err != nil {
			return web.Fail(err)
		}
		if template.Fingerprint != campaign.TemplateFingerprint {
			return web.Fail(lookups.Invalid("template", "This template changed. Create a new preview before sending."))
		}
		if err := checkCampaignTemplateStatus(r, tenant.WorkspaceID, campaign); err != nil {
			return web.Fail(err)
		}
		info, err := channels.CheckWhatsAppSender(r, route.WhatsApp)
		if err != nil {
			return web.Fail(lookups.Invalid("connection_id", "Meta could not verify this sender."))
		}
		if strings.EqualFold(info.Quality, "red") {
			return web.Fail(lookups.Invalid("connection_id", "Meta reports low sender quality. Resolve that before sending a campaign."))
		}
	}
	err = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		current, err := campaignQuery(tenant.WorkspaceID, id).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if decision.Action == "cancel" {
			if current.Status != "draft" && current.Status != "running" && current.Status != "paused" {
				return web.Errorf(http.StatusConflict, "This campaign is no longer active.")
			}
			return model.Update(ctx, &current, db.Values{"status": "canceled"})
		}
		if (decision.Action == "launch" && current.Status != "draft") ||
			(decision.Action == "resume" && current.Status != "paused") ||
			(decision.Action == "retry" && current.Status != "complete" && current.Status != "paused") {
			return web.Errorf(http.StatusConflict, "This campaign cannot be started from its current state.")
		}
		if current.ChannelConnectionID == nil || *current.ChannelConnectionID != *campaign.ChannelConnectionID {
			return lookups.Invalid("connection_id", "The campaign sender changed.")
		}
		activity, err := whatsappSenderActivity(ctx, tenant.WorkspaceID, *current.ChannelConnectionID, current.SenderPhoneID)
		if err != nil {
			return err
		}
		if activity.LastInboundAt == nil || activity.LastDeliveredAt == nil {
			return lookups.Invalid("connection_id", "Receive a real reply and delivery receipt on this sender before launching campaigns.")
		}
		if decision.Action == "retry" {
			if _, err := recipientQuery(tenant.WorkspaceID, id).WhereEq("status", "failed").WhereRaw("attempts < 3").
				Update(ctx, db.Values{"status": "pending"}); err != nil {
				return err
			}
		}
		pending, err := recipientQuery(tenant.WorkspaceID, id).WhereEq("status", "pending").Exists(ctx)
		if err != nil {
			return err
		}
		if !pending {
			return lookups.Invalid("confirm", "There are no recipients eligible for this action.")
		}
		revision := current.Revision + 1
		if err := model.Update(ctx, &current, db.Values{"status": "running", "revision": revision}); err != nil {
			return err
		}
		_, err = workflow.StartOnce(ctx, fmt.Sprintf("whatsapp-campaign.%s.%d", id, revision), WhatsAppCampaignRun{
			WorkspaceID: tenant.WorkspaceID, CampaignID: id, Revision: revision, ActorID: tenant.UserID,
		})
		return err
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"ok": true})
}

func campaignQuery(workspaceID, id uuid.UUID) *model.Builder[models.WhatsAppCampaign] {
	return model.Query[models.WhatsAppCampaign]().WhereEq("workspace_id", workspaceID).WhereEq("id", id)
}

func recipientQuery(workspaceID, campaignID uuid.UUID) *model.Builder[models.WhatsAppCampaignRecipient] {
	return model.Query[models.WhatsAppCampaignRecipient]().WhereEq("workspace_id", workspaceID).WhereEq("campaign_id", campaignID)
}

type WhatsAppCampaignRun struct {
	WorkspaceID uuid.UUID
	CampaignID  uuid.UUID
	ActorID     uuid.UUID
	Revision    int
}

func (WhatsAppCampaignRun) WorkflowName() string { return "messages.whatsapp_campaign" }

type campaignChunk struct {
	Done   bool
	WakeAt *time.Time
}

func (j WhatsAppCampaignRun) Handle(run *workflow.Run) error {
	for position := 0; ; position++ {
		result, err := run.Step(fmt.Sprintf("send batch %d", position), j.sendBatch)
		if err != nil || result.Done {
			return err
		}
		if result.WakeAt != nil {
			if err := run.SleepUntil(*result.WakeAt, workflow.Named(fmt.Sprintf("wait %d", position))); err != nil {
				return err
			}
		}
	}
}

func (j WhatsAppCampaignRun) sendBatch(ctx context.Context) (campaignChunk, error) {
	ctx = tenancy.Without(ctx)
	tenant, user, err := tenancy.Member(ctx, j.WorkspaceID, j.ActorID)
	if err != nil || tenant.RequireManager() != nil || !tenant.Features.Has(models.ModuleWhatsApp) {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	ctx = tenancy.ActAs(ctx, tenant, &user, events.SourceAutomation)
	current, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.WhatsAppCampaign, error) {
		return campaignQuery(j.WorkspaceID, j.CampaignID).First(ctx)
	})
	if db.IsNotFound(err) || (err == nil && (current.Status != "running" || current.Revision != j.Revision)) {
		return campaignChunk{Done: true}, nil
	}
	if err != nil {
		return campaignChunk{}, err
	}
	now := date.Now(ctx)
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	local := now.In(zone)
	if wake := campaignBusinessHours(local); wake.After(local) {
		return campaignChunk{WakeAt: &wake}, nil
	}
	if current.ChannelConnectionID == nil {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	route, err := channels.ConnectionRoute(ctx, j.WorkspaceID, current.ChannelConnectionID, models.ChannelWhatsApp)
	if err != nil || !campaignUsesSender(current, route) {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	template, err := campaignTemplate(ctx, route, current.TemplateName, current.TemplateLanguage, current.ParameterCount)
	if err != nil || template.Fingerprint != current.TemplateFingerprint {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	if err := checkCampaignTemplateStatus(ctx, j.WorkspaceID, current); err != nil {
		return campaignChunk{Done: true}, j.pause(ctx)
	}
	for range 10 {
		if local := date.Now(ctx).In(zone); campaignBusinessHours(local).After(local) {
			break
		}
		recipient, message, err := j.claim(ctx, current, route, template)
		if err != nil {
			return campaignChunk{}, err
		}
		if recipient.ID == uuid.Nil() {
			return campaignChunk{Done: true}, nil
		}
		if message.ID == uuid.Nil() {
			continue
		}
		externalID, sendErr := route.Send(ctx, channels.Message{
			Channel: "whatsapp", To: *message.ToAddresses, Text: valueOr(message.BodyText), Key: message.ID.String(),
			Reference: message.ID.String(), Template: &channels.Template{Name: template.Name, Language: template.Language, Parameters: recipient.Parameters.V},
		})
		if err := j.recordResult(ctx, recipient, message, externalID, sendErr); err != nil {
			return campaignChunk{}, err
		}
		if sendErr != nil {
			return campaignChunk{Done: true}, j.pause(ctx)
		}
	}
	wake := date.Now(ctx).Add(time.Minute)
	return campaignChunk{WakeAt: &wake}, nil
}

func campaignUsesSender(campaign models.WhatsAppCampaign, route channels.Route) bool {
	return route.Provider == channels.WhatsAppCloud && route.ConnectionID != nil && campaign.ChannelConnectionID != nil &&
		*route.ConnectionID == *campaign.ChannelConnectionID && route.WhatsApp.PhoneNumberID == campaign.SenderPhoneID &&
		route.WhatsApp.BusinessAccountID == campaign.SenderBusinessID
}

func checkCampaignTemplateStatus(ctx context.Context, workspaceID uuid.UUID, campaign models.WhatsAppCampaign) error {
	latest, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (string, error) {
		return db.SelectOne[string](ctx, `SELECT coalesce((
			SELECT value FROM whatsapp_template_events WHERE workspace_id = ? AND business_account_id = ?
				AND template_name = ? AND template_language = ? AND kind = 'status' AND reported_at >= ?
			ORDER BY reported_at DESC, id DESC LIMIT 1
		), '')`, workspaceID, campaign.SenderBusinessID, campaign.TemplateName, campaign.TemplateLanguage, date.Now(ctx).Add(-15*time.Minute))
	})
	if err != nil {
		return err
	}
	switch strings.ToUpper(latest) {
	case "PAUSED", "REJECTED", "DISABLED", "ARCHIVED", "DELETED", "PENDING_DELETION", "FLAGGED":
		return lookups.Invalid("template", "A recent Meta update marked this template unavailable.")
	default:
		return nil
	}
}

func campaignReply(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, phone, providerReplyID string, sentAt time.Time) (models.JSONObject, error) {
	if connectionID == nil {
		return nil, nil
	}
	query := model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("channel_connection_id", *connectionID).
		WhereEq("channel", models.ChannelWhatsApp).WhereEq("thread_key", "wa:"+phone).WhereEq("direction", "outbound").
		WhereRaw("sent_at < ?", sentAt.Add(time.Second)).Scope(models.LiveMessages)
	if providerReplyID != "" {
		query = query.WhereEq("external_id", providerReplyID)
	} else {
		query = query.WhereRaw("sent_at >= ?", sentAt.Add(-24*time.Hour)).
			WhereNotIn("status", []models.MessageStatus{models.MessageFailed})
	}
	message, err := query.OrderByDesc("sent_at").OrderByDesc("id").First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if providerReplyID == "" && message.Status == models.MessageQueued {
		return nil, nil
	}
	campaignID, err := uuid.Parse(fmt.Sprint(message.Metadata.V["whatsapp_campaign_id"]))
	if err != nil {
		return nil, nil
	}
	count, err := recipientQuery(workspaceID, campaignID).WhereEq("message_id", message.ID).WhereNull("replied_at").
		Update(ctx, db.Values{"replied_at": sentAt})
	if err != nil || count == 0 {
		return nil, err
	}
	campaign, err := campaignQuery(workspaceID, campaignID).First(ctx)
	if err != nil {
		return nil, err
	}
	return models.JSONObject{
		"whatsapp_source_id": "campaign:" + campaignID.String(), "whatsapp_source_type": "campaign",
		"whatsapp_source_headline": campaign.Name, "whatsapp_campaign_reply_to": message.ID.String(),
	}, nil
}

func campaignBusinessHours(now time.Time) time.Time {
	start := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, now.Location())
	if now.Weekday() != time.Saturday && now.Weekday() != time.Sunday && now.Hour() >= 9 && now.Hour() < 18 {
		return now
	}
	if now.Hour() >= 18 {
		start = start.AddDate(0, 0, 1)
	}
	for start.Weekday() == time.Saturday || start.Weekday() == time.Sunday {
		start = start.AddDate(0, 0, 1)
	}
	return start
}

func (j WhatsAppCampaignRun) pause(ctx context.Context) error {
	return tenancy.Run(tenancy.Without(ctx), j.WorkspaceID, func(ctx context.Context) error {
		_, err := campaignQuery(j.WorkspaceID, j.CampaignID).WhereEq("status", "running").WhereEq("revision", j.Revision).
			Update(ctx, db.Values{"status": "paused"})
		return err
	})
}

func (j WhatsAppCampaignRun) Failed(ctx context.Context, _ error) error { return j.pause(ctx) }

func (j WhatsAppCampaignRun) claim(ctx context.Context, campaign models.WhatsAppCampaign, route channels.Route, template channels.ApprovedTemplate) (models.WhatsAppCampaignRecipient, models.Message, error) {
	var recipient models.WhatsAppCampaignRecipient
	var message models.Message
	err := tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		current, err := campaignQuery(j.WorkspaceID, j.CampaignID).LockForUpdate().First(ctx)
		if err != nil || current.Status != "running" || current.Revision != j.Revision {
			return err
		}
		recipient, err = recipientQuery(j.WorkspaceID, j.CampaignID).WhereEq("status", "pending").OrderBy("id").LockForUpdate().First(ctx)
		if db.IsNotFound(err) {
			return model.Update(ctx, &current, db.Values{"status": "complete"})
		}
		if err != nil {
			return err
		}
		contact, err := model.Query[models.Contact]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", recipient.ContactID).Scope(models.LiveContacts).First(ctx)
		if err != nil && !db.IsNotFound(err) {
			return err
		}
		phone, valid := models.NormalizePhone(valueOr(contact.Phone))
		consent, err := actions.LatestConsent(ctx, j.WorkspaceID, recipient.ContactID, string(models.ChannelWhatsApp))
		if err != nil {
			return err
		}
		if !valid || phone != valueOr(recipient.Phone) || consent == nil || consent.Status != "granted" {
			return model.Update(ctx, &recipient, db.Values{"status": "skipped"})
		}
		threadKey := "wa:" + phone
		body := template.Fill(recipient.Parameters.V)
		message = models.Message{
			ID: uuid.NewV7(), WorkspaceID: j.WorkspaceID, Channel: models.ChannelWhatsApp,
			ChannelConnectionID: route.ConnectionID, Direction: "outbound", Provider: route.Provider,
			ThreadKey: &threadKey, ToAddresses: &phone, BodyText: &body, Snippet: snippet(body),
			Status: models.MessageQueued, SentAt: date.Now(ctx), ContactID: &contact.ID, UserID: &j.ActorID,
			Metadata: db.NewJSON(models.JSONObject{"whatsapp_campaign_id": campaign.ID.String(), "whatsapp_phone_number_id": route.WhatsApp.PhoneNumberID}),
		}
		if err := actions.RecordOutbound(ctx, &message); err != nil {
			return err
		}
		return model.Update(ctx, &recipient, db.Values{"status": "submitting", "message_id": message.ID, "attempts": recipient.Attempts + 1})
	})
	return recipient, message, err
}

func (j WhatsAppCampaignRun) recordResult(ctx context.Context, recipient models.WhatsAppCampaignRecipient, message models.Message, externalID string, sendErr error) error {
	return tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		status := "sent"
		if sendErr == nil {
			if err := actions.RecordSendResult(ctx, &message, externalID, models.MessageSent, nil); err != nil {
				return err
			}
		} else {
			status = "unknown"
			var rejected channels.WhatsAppRejected
			if errors.As(sendErr, &rejected) {
				status = "failed"
				failure := rejected.Error()
				if err := actions.RecordSendResult(ctx, &message, "", models.MessageFailed, &failure); err != nil {
					return err
				}
			}
		}
		return model.Update(ctx, &recipient, db.Values{"status": status})
	})
}
