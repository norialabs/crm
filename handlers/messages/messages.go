package messages

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/calcom"
	"app/channels"
	"app/events"
	"app/handlers/activities"
	"app/handlers/deals"
	"app/handlers/lookups"
	"app/jobs"
	"app/mailboxes"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/tenancy"
)

type InboxQuery struct {
	Channel             *models.Channel `json:"channel"`
	Direction           *string         `json:"direction"`
	Q                   *string         `json:"q"`
	AIState             *string         `json:"ai_state"`
	QualificationStatus *string         `json:"qualification_status"`
	ThreadStatus        *string         `json:"thread_status"`
	ThreadQueue         *string         `json:"thread_queue"`
	lookups.Table       `json:",inline"`
}

var inboxSorting = lookups.Sorting{
	Table:    "messages",
	Columns:  map[string]string{"sent": "messages.sent_at"},
	Fallback: "sent",
	Desc:     true,
}

func (f *InboxQuery) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.In(models.Channels...)),
		rule.Field(&f.Direction, rule.In("inbound", "outbound")),
		rule.Field(&f.AIState, rule.In(models.AIStateActive, models.AIStatePaused, models.AIStateHandoff)),
		rule.Field(&f.QualificationStatus, rule.In(models.QualificationStatuses...)),
		rule.Field(&f.ThreadStatus, rule.In(models.ThreadOpen, models.ThreadClosed)),
		rule.Field(&f.ThreadQueue, rule.In("mine", "unassigned", "human", "expiring")),
		rule.Field(&f.Q, rule.Max(128)),
	)
}

func Inbox(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	query := InboxQuery{}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	enabledChannels := []models.Channel{}
	for _, ch := range models.Channels {
		if tenant.Features.ChannelEnabled(ch) {
			enabledChannels = append(enabledChannels, ch)
		}
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		page, err := model.Query[models.Message]().
			With("contact", "deal", "user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveMessages).
			WhereRaw("(direction = 'inbound' OR metadata ->> 'whatsapp_campaign_id' IS NULL)").
			When(!tenant.Partners, models.WithoutPartnerOnlyMessages).
			When(len(enabledChannels) > 0, func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return q.WhereIn("channel", enabledChannels)
			}).
			When(len(enabledChannels) == 0, func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return q.WhereRaw("1 = 0")
			}).
			When(query.Channel != nil, func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return q.WhereEq("channel", *query.Channel)
			}).
			When(query.Direction != nil, func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return q.WhereEq("direction", *query.Direction)
			}).
			When(query.Q != nil, func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return lookups.MatchingEveryWord[models.Message](*query.Q,
					"messages.subject", "messages.snippet", "messages.from_name", "messages.from_address", "messages.to_addresses",
					"(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = messages.workspace_id AND c.id = messages.contact_id)")(q)
			}).
			Scope(func(q *model.Builder[models.Message]) *model.Builder[models.Message] {
				return lookups.Sorted(q, query.Table, inboxSorting)
			}).
			Paginate(ctx, r.Page(query.Size()))
		if err != nil {
			return nil, err
		}
		if !tenant.Partners {
			models.HideMessagePartners(page.Items())
		}

		mailboxes := []models.MailboxConnection{}
		if tenant.Features.Has(models.ModuleEmail) {
			mailboxes, err = Mailboxes(ctx, tenant)
			if err != nil {
				return nil, err
			}
		}

		threads := []models.WhatsAppThread{}
		threadPage, moreThreads := 1, false
		members := []lookups.Choice{}
		waConnections := []models.ChannelConnection{}
		if tenant.Features.Has(models.ModuleWhatsApp) {
			threadQuery := model.Query[models.WhatsAppThread]().
				With("contact", "deal").
				WhereEq("workspace_id", tenant.WorkspaceID).
				When(query.AIState != nil, func(q *model.Builder[models.WhatsAppThread]) *model.Builder[models.WhatsAppThread] {
					return q.WhereEq("ai_state", *query.AIState)
				}).
				When(query.QualificationStatus != nil, func(q *model.Builder[models.WhatsAppThread]) *model.Builder[models.WhatsAppThread] {
					return q.WhereEq("qualification_status", *query.QualificationStatus)
				}).
				When(query.ThreadStatus != nil, func(q *model.Builder[models.WhatsAppThread]) *model.Builder[models.WhatsAppThread] {
					return q.WhereEq("status", *query.ThreadStatus)
				}).
				When(query.Q != nil, func(q *model.Builder[models.WhatsAppThread]) *model.Builder[models.WhatsAppThread] {
					return lookups.MatchingEveryWord[models.WhatsAppThread](*query.Q, "whatsapp_threads.contact_phone", "whatsapp_threads.contact_name", "whatsapp_threads.qualification_summary")(q)
				})
			threadQuery = whatsappQueue(threadQuery, valueOr(query.ThreadQueue), tenant.UserID, date.Now(ctx))
			threadPaging := r.PageNamed("thread_page", 50)
			threadPage = threadPaging.Number
			threads, err = threadQuery.OrderByRaw("last_message_at DESC NULLS LAST").OrderBy("id").
				Offset((threadPage - 1) * 50).Limit(51).Get(ctx)
			if err != nil {
				return nil, err
			}
			moreThreads = len(threads) > 50
			if moreThreads {
				threads = threads[:50]
			}
			if err := applyThreadReadCounts(ctx, tenant, threads); err != nil {
				return nil, err
			}
			members, err = lookups.Members(ctx, tenant)
			if err != nil {
				return nil, err
			}
			for i := range members {
				members[i].Hint = nil
			}
			waConnections, err = model.Query[models.ChannelConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("channel", models.ChannelWhatsApp).
				OrderByDesc("is_default").OrderBy("created_at").Get(ctx)
			if err != nil {
				return nil, err
			}
		}

		return inertia.Props{
			"messages":             page,
			"filters":              query,
			"mailboxes":            mailboxes,
			"threads":              threads,
			"thread_page":          threadPage,
			"more_threads":         moreThreads,
			"thread_members":       members,
			"thread_viewer_id":     tenant.UserID,
			"whatsapp_connections": waConnections,
			"enabled_channels":     enabledChannels,
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("messages/Inbox", props)
}

func Mailboxes(ctx context.Context, tenant tenancy.Tenant) ([]models.MailboxConnection, error) {
	return model.Query[models.MailboxConnection]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("user_id", tenant.UserID).
		Scope(models.LiveMailboxes).
		OrderBy("created_at").
		Get(ctx)
}

func ForRecord(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]models.Message, error) {
	rows, err := model.Query[models.Message]().
		With("user").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq(entity.Column(), id).
		Scope(models.LiveMessages).
		When(!tenant.Partners, models.WithoutPartnerOnlyMessages).
		OrderByDesc("sent_at").
		OrderByDesc("id").
		Limit(100).
		Get(ctx)
	if err == nil && !tenant.Partners {
		models.HideMessagePartners(rows)
	}
	return rows, err
}

type Outgoing struct {
	Channel            models.Channel `json:"channel"`
	To                 *string        `json:"to"`
	Subject            *string        `json:"subject"`
	Body               string         `json:"body"`
	Template           string         `json:"template"`
	TemplateLanguage   string         `json:"template_language"`
	TemplateParameters []string       `json:"template_parameters"`
}

func (f *Outgoing) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.Required, rule.In(models.Channels...)),
		rule.Field(&f.To, rule.Max(256)),
		rule.Field(&f.Subject, rule.When(f.Channel == models.ChannelEmail, rule.Required), rule.Max(998)),
		rule.Field(&f.Body, rule.When(f.Template == "", rule.Required), rule.Max(50000)),
		rule.Field(&f.Template, rule.Max(128), rule.Regex(`^[a-z0-9_]+$`)),
		rule.Field(&f.TemplateLanguage, rule.Max(16), rule.Regex(`^[a-zA-Z_]+$`)),
		rule.Field(&f.TemplateParameters, rule.Max(32)),
	)
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity := models.Entity(r.PathValue("entity"))
	if !entity.Linkable() || !tenant.Offers(entity) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "record")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Outgoing]()
	if err != nil {
		return web.Fail(err)
	}

	_, err = Send(r, tenant, entity, id, form)
	if undelivered, ok := errors.AsType[*Undelivered](err); ok {
		inertia.Flash(r, "toast", "The message could not be sent: "+undelivered.Reason)
		return web.Back()
	}
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Message sent.")

	return web.Back()
}

type PhoneMessage struct {
	Channel models.Channel `json:"channel"`
	To      *string        `json:"to"`
	Body    string         `json:"body"`
	TaskID  *uuid.UUID     `json:"task_id"`
	StageID *uuid.UUID     `json:"stage_id"`
}

func (f *PhoneMessage) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.Required, rule.In(models.ChannelWhatsApp, models.ChannelSMS)),
		rule.Field(&f.To, rule.Max(256)),
		rule.Field(&f.Body, rule.Required, rule.Max(50000)),
	)
}

type PhoneDraftQuery struct {
	Channel *models.Channel `json:"channel"`
}

type PhoneDraftResponse struct {
	Body   string     `json:"body"`
	TaskID *uuid.UUID `json:"task_id,omitempty"`
	Source string     `json:"source,omitempty"`
}

func PhoneDraft(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity := models.Entity(r.PathValue("entity"))
	if !entity.Linkable() || !tenant.Offers(entity) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "record")
	if err != nil {
		return web.Fail(err)
	}

	query, err := r.Query[PhoneDraftQuery]()
	if err != nil {
		return web.Fail(err)
	}
	channel := models.ChannelWhatsApp
	if query.Channel != nil && *query.Channel == models.ChannelSMS {
		channel = models.ChannelSMS
	}

	response, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (PhoneDraftResponse, error) {
		sender, err := model.Find[models.User](ctx, tenant.UserID)
		if err != nil {
			return PhoneDraftResponse{}, err
		}
		found, err := resolve(ctx, tenant, entity, id)
		if err != nil {
			return PhoneDraftResponse{}, err
		}
		found.values["my_name"], found.values["workspace"] = sender.Name, tenant.Name

		if found.companyID != nil {
			entry, err := model.Query[models.OutreachEntry]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("company_id", *found.companyID).
				WhereNull("sent_at").
				WhereNull("finished_at").
				OrderBy("due_at").
				First(ctx)
			if err == nil && strings.TrimSpace(entry.Draft) != "" {
				return PhoneDraftResponse{
					Body:   fill(strings.TrimSpace(entry.Draft), found.values),
					TaskID: entry.TaskID,
					Source: "outreach",
				}, nil
			}
			if err != nil && !db.IsNotFound(err) {
				return PhoneDraftResponse{}, err
			}
		}

		if task, ok, err := pendingOpenerTask(ctx, tenant.WorkspaceID, found); err != nil {
			return PhoneDraftResponse{}, err
		} else if ok {
			return PhoneDraftResponse{
				Body:   fill(strings.TrimSpace(*task.Body), found.values),
				TaskID: &task.ID,
				Source: "task",
			}, nil
		}

		return PhoneDraftResponse{}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	if response.Body == "" && ai.Ready(r, tenant.WorkspaceID) == nil {
		if draft, err := ai.DraftMessage(r, tenant, entity, id, channel, ""); err == nil && strings.TrimSpace(draft.Body) != "" {
			response = PhoneDraftResponse{
				Body:   strings.TrimSpace(draft.Body),
				Source: "ai",
			}
		}
	}

	return web.JSON(response)
}

func pendingOpenerTask(ctx context.Context, workspaceID uuid.UUID, found target) (models.Activity, bool, error) {
	checks := []struct {
		column string
		id     *uuid.UUID
	}{
		{"deal_id", found.dealID},
		{"company_id", found.companyID},
		{"contact_id", found.contactID},
	}
	for _, check := range checks {
		if check.id == nil {
			continue
		}
		task, err := model.Query[models.Activity]().
			WhereEq("workspace_id", workspaceID).
			WhereEq(check.column, *check.id).
			WhereEq("kind", models.ActivityTask).
			WhereNull("completed_at").
			WhereNotNull("body").
			WhereRaw("btrim(body) <> ''").
			Scope(models.LiveActivities).
			OrderByRaw("due_at ASC NULLS LAST, created_at ASC").
			First(ctx)
		if err == nil {
			return task, true, nil
		}
		if !db.IsNotFound(err) {
			return models.Activity{}, false, err
		}
	}

	return models.Activity{}, false, nil
}

func StorePhone(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity := models.Entity(r.PathValue("entity"))
	if !entity.Linkable() || !tenant.Offers(entity) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "record")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PhoneMessage]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := LogFromPhone(r, tenant, entity, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Logged as sent from your phone.")

	return web.Back()
}

func LogFromPhone(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, form PhoneMessage) (models.Message, error) {
	if !tenant.Features.ChannelEnabled(form.Channel) {
		return models.Message{}, lookups.Invalid("channel", "This channel is turned off in workspace features.")
	}
	ctx = tenancy.With(ctx, tenant)

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Message, error) {
		sender, err := model.Find[models.User](ctx, tenant.UserID)
		if err != nil {
			return models.Message{}, err
		}
		found, err := resolve(ctx, tenant, entity, id)
		if err != nil {
			return models.Message{}, err
		}
		if found.contactID != nil {
			allowed, reason, err := actions.Reachable(ctx, tenant.WorkspaceID, *found.contactID, form.Channel, false)
			if err != nil {
				return models.Message{}, err
			}
			if !allowed {
				return models.Message{}, lookups.Invalid("channel", reason)
			}
		}

		to := found.address(form.Channel)
		if form.To != nil && strings.TrimSpace(*form.To) != "" {
			to = strings.TrimSpace(*form.To)
		}
		if to == "" {
			return models.Message{}, lookups.Invalid("to", "Add a phone number for this record first, or type one.")
		}

		if form.StageID != nil && found.dealID == nil && (found.companyID != nil || found.contactID != nil) {
			dealID, err := openDeal(ctx, tenant, found, *form.StageID)
			if err != nil {
				return models.Message{}, err
			}
			found.dealID = &dealID
		}

		found.values["my_name"], found.values["workspace"] = sender.Name, tenant.Name
		body := fill(form.Body, found.values)
		message := models.Message{
			WorkspaceID: tenant.WorkspaceID,
			Channel:     form.Channel,
			Direction:   "outbound",
			Provider:    "phone",
			ToAddresses: &to,
			BodyText:    &body,
			Snippet:     snippet(body),
			Status:      models.MessageSent,
			SentAt:      date.Now(ctx),
			ContactID:   found.contactID,
			CompanyID:   found.companyID,
			DealID:      found.dealID,
			PartnerID:   found.partnerID,
			UserID:      &tenant.UserID,
		}
		if err := actions.RecordOutbound(ctx, &message); err != nil {
			return message, err
		}
		if form.TaskID != nil {
			if _, err := activities.Complete(ctx, tenant, *form.TaskID); err != nil {
				return message, err
			}
		}
		if !tenant.Partners {
			message.PartnerID = nil
		}

		return message, nil
	})
}

func openDeal(ctx context.Context, tenant tenancy.Tenant, found target, stageID uuid.UUID) (uuid.UUID, error) {
	stage, err := model.Query[models.PipelineStage]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", stageID).
		Scope(models.ActiveStages).First(ctx)
	if db.IsNotFound(err) {
		return uuid.UUID{}, lookups.Invalid("stage_id", "Pick a stage that still exists.")
	}
	if err != nil {
		return uuid.UUID{}, err
	}

	existing := model.Query[models.Deal]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("pipeline_id", stage.PipelineID).
		WhereEq("status", models.DealOpen).Scope(models.LiveDeals)
	if found.companyID != nil {
		existing = existing.WhereEq("company_id", *found.companyID)
	} else {
		existing = existing.WhereEq("contact_id", *found.contactID)
	}
	deal, err := existing.OrderBy("created_at").First(ctx)
	if err == nil {
		return deal.ID, nil
	}
	if !db.IsNotFound(err) {
		return uuid.UUID{}, err
	}

	created, err := deals.Create(ctx, tenant, deals.NewDeal{
		Title:           cmp.Or(found.values["company"], found.values["full_name"]),
		PipelineStageID: stage.ID,
		CompanyID:       found.companyID,
		ContactID:       found.contactID,
	})

	return created.ID, err
}

type Undelivered struct {
	Reason string
}

func (e *Undelivered) Error() string {
	return "the message could not be sent: " + e.Reason
}

type deliveryKey struct{}

type deliveryAttempt struct {
	key   string
	check func(context.Context) error
}

func WithDeliveryAttempt(ctx context.Context, key string, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, deliveryKey{}, deliveryAttempt{key: key, check: check})
}

func keyFor(ctx context.Context, message models.Message) string {
	if attempt, ok := ctx.Value(deliveryKey{}).(deliveryAttempt); ok {
		return attempt.key
	}

	return "crm-message-" + message.ID.String()
}

func Send(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, form Outgoing) (models.Message, error) {
	if !tenant.Features.ChannelEnabled(form.Channel) {
		return models.Message{}, lookups.Invalid("channel", "This channel is turned off in workspace features.")
	}
	if form.Template != "" && form.Channel != models.ChannelWhatsApp {
		return models.Message{}, lookups.Invalid("template", "Approved templates can only be sent through WhatsApp.")
	}
	for _, parameter := range form.TemplateParameters {
		if strings.TrimSpace(parameter) == "" || len([]rune(parameter)) > 1024 {
			return models.Message{}, lookups.Invalid("template_parameters", "Enter a value of up to 1,024 characters for each parameter.")
		}
	}
	ctx = tenancy.With(ctx, tenant)
	sender, err := model.Find[models.User](ctx, tenant.UserID)
	if err != nil {
		return models.Message{}, err
	}

	var route channels.Route
	if form.Channel == models.ChannelWhatsApp || form.Channel == models.ChannelSMS {
		route, err = channels.Workspace(ctx, tenant.WorkspaceID, form.Channel)
		if err != nil {
			return models.Message{}, err
		}
	}
	attempt, tracked := ctx.Value(deliveryKey{}).(deliveryAttempt)
	var replayed bool
	message, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Message, error) {
		target, err := resolve(ctx, tenant, entity, id)
		if err != nil {
			return models.Message{}, err
		}

		if target.contactID != nil {
			allowed, reason, err := actions.Reachable(ctx, tenant.WorkspaceID, *target.contactID, form.Channel, false)
			if err != nil {
				return models.Message{}, err
			}
			if !allowed {
				return models.Message{}, lookups.Invalid("channel", reason)
			}
		}

		to := target.address(form.Channel)
		if form.To != nil && strings.TrimSpace(*form.To) != "" {
			to = strings.TrimSpace(*form.To)
		}
		if to == "" {
			field := "to"
			if form.Channel == models.ChannelEmail {
				return models.Message{}, lookups.Invalid(field, "Add an email address for this contact first, or type one.")
			}
			return models.Message{}, lookups.Invalid(field, "Add a phone number for this contact first, or type one.")
		}

		now := date.Now(ctx)
		target.values["my_name"], target.values["workspace"] = sender.Name, tenant.Name
		form.Body = fill(form.Body, target.values)
		if form.Template != "" && form.Body == "" {
			form.Body = "WhatsApp template: " + form.Template
		}
		if form.Subject != nil {
			filled := fill(*form.Subject, target.values)
			form.Subject = &filled
		}
		message := models.Message{
			WorkspaceID: tenant.WorkspaceID,
			Channel:     form.Channel,
			Direction:   "outbound",
			Provider:    cmp.Or(route.Provider, "unconfigured"),
			ToAddresses: &to,
			Subject:     form.Subject,
			BodyText:    &form.Body,
			Snippet:     snippet(form.Body),
			Status:      models.MessageQueued,
			SentAt:      now,
			ContactID:   target.contactID,
			CompanyID:   target.companyID,
			DealID:      target.dealID,
			PartnerID:   target.partnerID,
			UserID:      &tenant.UserID,
		}
		if form.Channel == models.ChannelWhatsApp {
			message.ChannelConnectionID = route.ConnectionID
			if route.Provider == channels.WhatsAppCloud {
				message.Metadata = db.NewJSON(models.JSONObject{"whatsapp_phone_number_id": route.WhatsApp.PhoneNumberID})
			}
			if !tracked {
				tk := "wa:" + to
				message.ThreadKey = &tk
			}
		}

		if form.Channel == models.ChannelEmail {
			token := make([]byte, 16)
			if _, err := rand.Read(token); err != nil {
				return message, err
			}
			tracking := hex.EncodeToString(token)
			message.TrackingToken = &tracking
			connections, err := Mailboxes(ctx, tenant)
			if err != nil {
				return message, err
			}
			for _, connection := range connections {
				if connection.Status == "active" {
					message.Provider = connection.Provider
					message.MailboxConnectionID = &connection.ID
					message.FromAddress = &connection.Email
					break
				}
			}
			if message.MailboxConnectionID == nil {
				message.Provider = "mailer"
			}
		}

		if tracked && attempt.check != nil {
			if err := attempt.check(ctx); err != nil {
				return message, err
			}
		}
		if tracked && (route.Provider == channels.NoriaSMS || route.Provider == channels.WhatsAppCloud) {
			if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", tenant.WorkspaceID.String()+":"+attempt.key); err != nil {
				return message, err
			}
			prior, err := model.Query[models.Message]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("direction", "outbound").WhereEq("thread_key", attempt.key).First(ctx)
			if err == nil {
				replayed = true
				return prior, nil
			}
			if !db.IsNotFound(err) {
				return message, err
			}
			message.ThreadKey = &attempt.key
		}
		return message, actions.RecordOutbound(ctx, &message)
	})
	if err != nil {
		return message, err
	}
	if replayed {
		if !tenant.Partners {
			message.PartnerID = nil
		}
		if message.Status == models.MessageQueued || message.Status == models.MessageFailed {
			return message, &Undelivered{Reason: cmp.Or(valueOr(message.Error), "This send was already attempted and delivery could not be confirmed.")}
		}
		return message, nil
	}

	var template *channels.Template
	if form.Template != "" {
		template = &channels.Template{Name: form.Template, Language: form.TemplateLanguage, Parameters: form.TemplateParameters}
	}
	externalID, sendErr := deliver(ctx, tenant, sender, message, route, template)
	status, failure := models.MessageSent, (*string)(nil)
	if sendErr != nil {
		status = models.MessageFailed
		text := sendErr.Error()
		if len(text) > 1024 {
			text = text[:1024]
		}
		failure = &text
	}

	err = tenancy.Run(ctx, tenant.WorkspaceID, func(ctx context.Context) error {
		if err := actions.RecordSendResult(ctx, &message, externalID, status, failure); err != nil {
			return err
		}
		if sendErr == nil && message.Channel == models.ChannelWhatsApp {
			var pause *int
			if form.Template == "" {
				m := takeoverMinutes(ctx, tenant.WorkspaceID, route.ConnectionID)
				pause = &m
			}
			phone := valueOr(message.ToAddresses)
			if err := actions.TouchWhatsAppOutbound(ctx, tenant.WorkspaceID, route.ConnectionID, phone, message.ContactID, message.DealID, message.SentAt, pause, "A team member replied"); err != nil {
				return err
			}
			if _, source := events.Actor(ctx); source == events.SourceWeb {
				return actions.FinishWhatsAppHumanReply(ctx, tenant.WorkspaceID, route.ConnectionID, phone, message.SentAt)
			}
		}
		return nil
	})
	if err == nil && failure != nil && message.Status == models.MessageFailed {
		err = &Undelivered{Reason: *failure}
	}
	if !tenant.Partners {
		message.PartnerID = nil
	}

	return message, err
}

func deliver(ctx context.Context, tenant tenancy.Tenant, sender models.User, message models.Message, route channels.Route, template *channels.Template) (string, error) {
	to := valueOr(message.ToAddresses)

	switch message.Channel {
	case models.ChannelWhatsApp, models.ChannelSMS:
		return route.Send(ctx, channels.Message{
			Channel: string(message.Channel), To: to, Text: valueOr(message.BodyText),
			Key: keyFor(ctx, message), Reference: message.ID.String(), Template: template,
		})
	}

	if message.MailboxConnectionID != nil {
		connection, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.MailboxConnection, error) {
			return model.Query[models.MailboxConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("id", *message.MailboxConnectionID).
				First(ctx)
		})
		if err != nil {
			return "", err
		}
		token, err := jobs.Token(ctx, &connection)
		if err != nil {
			return "", err
		}

		from := mail.Address{Name: cmp.Or(strings.TrimSpace(sender.Name), strings.TrimSpace(tenant.Name)), Email: connection.Email}.String()
		return mailboxes.Send(ctx, connection.Provider, token, from, []string{to}, valueOr(message.Subject), trackedBody(ctx, message))
	}

	pixel := ""
	if message.TrackingToken != nil {
		pixel = strings.TrimRight(config.From(ctx).App.URL, "/") + "/t/" + message.WorkspaceID.String() + "/" + *message.TrackingToken + "/open.gif"
	}

	email := mails.MessageEmail{
		From:      mails.From(ctx, tenant.Name),
		Subject:   valueOr(message.Subject),
		Body:      trackedBody(ctx, message),
		Pixel:     pixel,
		Sender:    sender.Name,
		Workspace: tenant.Name,
		ReplyName: sender.Name,
		ReplyTo:   sender.Email,
	}
	if _, tracked := ctx.Value(deliveryKey{}).(deliveryAttempt); tracked {
		if config.From(ctx).Mail.Mailer == "reach" {
			return "", mail.Use("reach_delivery").To(mail.Addr(to)).Send(ctx, email)
		}
		return "", mail.To(mail.Addr(to)).Send(ctx, email)
	}
	return "", mail.To(mail.Addr(to)).Queue(ctx, email)
}

func trackedBody(ctx context.Context, message models.Message) string {
	if message.TrackingToken == nil {
		return valueOr(message.BodyText)
	}

	return Tracked(ctx, message.WorkspaceID, *message.TrackingToken, valueOr(message.BodyText))
}

type target struct {
	contactID *uuid.UUID
	companyID *uuid.UUID
	dealID    *uuid.UUID
	partnerID *uuid.UUID
	email     string
	phone     string
	values    map[string]string
}

func (t target) address(channel models.Channel) string {
	if channel == models.ChannelEmail {
		return t.email
	}

	return t.phone
}

func resolve(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) (target, error) {
	found := target{values: map[string]string{}}
	var contactID *uuid.UUID

	switch entity {
	case models.EntityContact:
		contactID = &id
	case models.EntityDeal:
		deal, err := model.Query[models.Deal]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveDeals).First(ctx)
		if err != nil {
			return found, err
		}
		found.dealID, found.companyID, found.partnerID, contactID = &deal.ID, deal.CompanyID, deal.PartnerID, deal.ContactID
		found.values["deal"] = deal.Title
	case models.EntityCompany:
		company, err := model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveCompanies).First(ctx)
		if err != nil {
			return found, err
		}
		found.companyID = &company.ID
		found.email, found.phone = valueOr(company.Email), valueOr(company.Phone)
	case models.EntityPartner:
		partner, err := model.Query[models.Partner]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LivePartners).First(ctx)
		if err != nil {
			return found, err
		}
		found.partnerID = &partner.ID
		found.email, found.phone = valueOr(partner.Email), valueOr(partner.Phone)
	}

	if contactID != nil {
		contact, err := model.Query[models.Contact]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", *contactID).Scope(models.LiveContacts).First(ctx)
		if err != nil {
			return found, err
		}
		found.contactID = &contact.ID
		if found.companyID == nil {
			found.companyID = contact.CompanyID
		}
		found.email, found.phone = valueOr(contact.Email), valueOr(contact.Phone)
		found.values["first_name"], found.values["last_name"], found.values["full_name"] = contact.FirstName, valueOr(contact.LastName), contact.FullName()
	}
	if found.companyID != nil {
		if company, err := model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", *found.companyID).First(ctx); err == nil {
			found.values["company"] = company.Name
		}
	}

	return found, nil
}

var mergeField = regexp.MustCompile(`\{\{\s*([a-z_]+)\s*\}\}`)

func fill(text string, values map[string]string) string {
	return mergeField.ReplaceAllStringFunc(text, func(match string) string {
		return values[mergeField.FindStringSubmatch(match)[1]]
	})
}

var linkPattern = regexp.MustCompile(`https?://[^\s<>"')\]]+`)

func Tracked(ctx context.Context, workspaceID uuid.UUID, token, body string) string {
	base := strings.TrimRight(config.From(ctx).App.URL, "/") + "/t/" + workspaceID.String()

	return linkPattern.ReplaceAllStringFunc(body, func(match string) string {
		link := strings.TrimRight(match, ".,;:!?")
		trailing := match[len(link):]
		if strings.HasPrefix(link, base+"/") {
			return match
		}
		encoded := base64.RawURLEncoding.EncodeToString([]byte(link))
		return base + "/" + token + "/" + LinkSignature(ctx, token, encoded) + "/" + encoded + trailing
	})
}

func LinkSignature(ctx context.Context, token, encoded string) string {
	mac := hmac.New(sha256.New, []byte(config.From(ctx).App.Key))
	mac.Write([]byte(token + "/" + encoded))

	return hex.EncodeToString(mac.Sum(nil))[:16]
}

const mailboxStateKey = "mailbox_state"

type mailboxState struct {
	State     string `json:"state"`
	Provider  string `json:"provider"`
	Workspace string `json:"workspace"`
}

func Connect(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	provider := r.PathValue("provider")
	if provider != mailboxes.Google {
		return web.Abort(http.StatusNotFound)
	}

	state := uuid.New().String()
	address, err := mailboxes.AuthorizationURL(r, provider, callbackURL(r), state)
	if errors.Is(err, mailboxes.ErrNotConfigured) {
		inertia.Flash(r, "toast", "Connecting this kind of mailbox isn't set up on this server yet.")
		return web.Back()
	}
	if err != nil {
		return web.Fail(err)
	}

	r.Session().Put(mailboxStateKey, mailboxState{State: state, Provider: provider, Workspace: tenant.Slug})

	return inertia.Location(address)
}

func Callback(r *web.Request) *web.Response {
	saved, ok := r.Session().Pull[mailboxState](mailboxStateKey)
	query := r.URL.Query()
	if !ok || query.Get("state") != saved.State {
		return web.Redirect("/workspaces")
	}
	back := "/account"
	if query.Get("code") == "" {
		inertia.Flash(r, "toast", "The mailbox wasn't connected.")
		return web.Redirect(back)
	}

	user := models.CurrentUser(r)
	workspace, err := model.Query[models.Workspace]().WhereEq("slug", saved.Workspace).First(r)
	if err != nil {
		return web.Fail(err)
	}

	tokens, email, err := mailboxes.Exchange(r, saved.Provider, callbackURL(r), query.Get("code"))
	if err != nil {
		inertia.Flash(r, "toast", "The mailbox provider refused the connection.")
		return web.Redirect(back)
	}

	connection, err := tenancy.RunValue(r, workspace.ID, func(ctx context.Context) (models.MailboxConnection, error) {
		seated, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).WhereEq("user_id", user.ID).Scope(models.LiveMemberships).Exists(ctx)
		if err != nil {
			return models.MailboxConnection{}, err
		}
		if !seated {
			return models.MailboxConnection{}, &web.Error{Status: http.StatusNotFound}
		}

		existing, err := model.Query[models.MailboxConnection]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", user.ID).
			WhereEq("provider", saved.Provider).
			WhereRaw("lower(email) = ?", email).
			Scope(models.LiveMailboxes).
			First(ctx)
		change := db.Values{
			"access_token": tokens.AccessToken,
			"expires_at":   tokens.ExpiresAt,
			"status":       "active",
			"last_error":   nil,
		}
		if tokens.RefreshToken != "" {
			change["refresh_token"] = tokens.RefreshToken
		}
		if err == nil {
			return existing, model.Update(ctx, &existing, change)
		}
		if !db.IsNotFound(err) {
			return existing, err
		}

		connection := models.MailboxConnection{
			WorkspaceID: workspace.ID,
			UserID:      user.ID,
			Provider:    saved.Provider,
			Email:       email,
		}
		if err := model.Create(ctx, &connection); err != nil {
			return connection, err
		}

		return connection, model.Update(ctx, &connection, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	if _, err := queue.Dispatch(r, jobs.SyncMailbox{WorkspaceID: workspace.ID, ConnectionID: connection.ID}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", email+" connected. Recent mail and meetings with your contacts will appear shortly.")

	return web.Redirect(back)
}

func SyncNow(r *web.Request) *web.Response {
	tenant, connection, err := ownConnection(r)
	if err != nil {
		return web.Fail(err)
	}

	if _, err := queue.Dispatch(r, jobs.SyncMailbox{WorkspaceID: tenant.WorkspaceID, ConnectionID: connection.ID}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Syncing "+connection.Email+".")

	return web.Back()
}

func Disconnect(r *web.Request) *web.Response {
	tenant, connection, err := ownConnection(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		return model.Update(ctx, &connection, db.Values{"deleted_at": date.Now(ctx), "access_token": "", "refresh_token": nil})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", connection.Email+" disconnected. Messages already synced are kept.")

	return web.Back()
}

func ownConnection(r *web.Request) (tenancy.Tenant, models.MailboxConnection, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, models.MailboxConnection{}, err
	}
	id, err := lookups.RouteID(r, "mailbox")
	if err != nil {
		return tenant, models.MailboxConnection{}, err
	}

	connection, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.MailboxConnection, error) {
		return model.Query[models.MailboxConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", tenant.UserID).
			WhereEq("id", id).
			Scope(models.LiveMailboxes).
			First(ctx)
	})

	return tenant, connection, err
}

type MessagingSettings struct {
	ReachSigningSecret *string `json:"reach_signing_secret"`
}

func (f *MessagingSettings) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ReachSigningSecret, rule.Max(256)))
}

func UpdateSettings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[MessagingSettings]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		var secret any
		if form.ReachSigningSecret != nil && strings.TrimSpace(*form.ReachSigningSecret) != "" {
			secret = strings.TrimSpace(*form.ReachSigningSecret)
		}

		return model.Update(ctx, &workspace, db.Values{"reach_signing_secret": secret})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Messaging saved.")

	return web.Back()
}

type reachEvent struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Data      struct {
		ID             string    `json:"id"`
		Channel        string    `json:"channel"`
		Direction      string    `json:"direction"`
		From           string    `json:"from"`
		FromName       string    `json:"from_name"`
		To             string    `json:"to"`
		Text           string    `json:"text"`
		Subject        string    `json:"subject"`
		Reference      string    `json:"reference"`
		ConversationID string    `json:"conversation_id"`
		ErrorMessage   string    `json:"error_message"`
		CreatedAt      time.Time `json:"created_at"`
	} `json:"data"`
}

func ReachHook(r *web.Request) *web.Response {
	workspaceID, err := uuid.Parse(r.PathValue("workspace"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	workspace, err := model.Find[models.Workspace](r, workspaceID)
	if err != nil || workspace.ReachSigningSecret == nil || workspace.Closing() {
		return web.Abort(http.StatusNotFound)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if !ValidSignature(workspace.ReachSigningSecret.Value, r.Header.Get("Reach-Signature"), body, date.Now(r)) {
		return web.Abort(http.StatusUnauthorized)
	}

	var event reachEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return web.Abort(http.StatusBadRequest)
	}

	ctx := tenancy.Without(r)
	err = tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
		switch event.Type {
		case "message.received":
			channel := models.Channel(event.Data.Channel)
			if channel != models.ChannelWhatsApp && channel != models.ChannelSMS {
				return nil
			}
			sentAt := event.Data.CreatedAt
			if sentAt.IsZero() {
				sentAt = date.Now(ctx)
			}
			_, err := actions.RecordInbound(ctx, workspace.ID, actions.Inbound{
				Channel: channel, From: event.Data.From, FromName: event.Data.FromName, Text: event.Data.Text,
				ExternalID: event.Data.ID, ThreadKey: event.Data.ConversationID, SentAt: sentAt,
			})
			return err
		case "message.sent", "message.delivered", "message.read", "message.failed":
			status := models.MessageStatus(strings.TrimPrefix(event.Type, "message."))
			reference := event.Data.Reference
			if reference == "" {
				reference = event.Data.ID
			}
			var failure *string
			if event.Data.ErrorMessage != "" {
				failure = &event.Data.ErrorMessage
			}
			_, err := actions.UpdateDelivery(ctx, workspace.ID, channels.Reach, event.Data.ID, reference, status, failure)
			return err
		}

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ValidSignature(secret, header string, body []byte, now time.Time) bool {
	var timestamp, signature string
	for _, part := range strings.Split(header, ",") {
		key, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		switch key {
		case "t":
			timestamp = value
		case "v1":
			signature = value
		}
	}

	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || now.Sub(time.Unix(seconds, 0)).Abs() > 5*time.Minute {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	return hmac.Equal([]byte(expected), []byte(signature))
}

func callbackURL(ctx context.Context) string {
	return config.From(ctx).App.URL + "/mailboxes/callback"
}

func snippet(body string) *string {
	text := strings.Join(strings.Fields(body), " ")
	if len([]rune(text)) > 512 {
		text = string([]rune(text)[:512])
	}

	return &text
}

func valueOr(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

type BookingSetup struct {
	APIKey  string  `json:"api_key"`
	BaseURL *string `json:"base_url"`
}

func (f *BookingSetup) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.APIKey, rule.Required, rule.Max(256)).Label("API key"),
		rule.Field(&f.BaseURL, rule.Max(256)).Label("address"),
	)
}

func ownBooking(ctx context.Context, tenant tenancy.Tenant) (models.BookingConnection, error) {
	return model.Query[models.BookingConnection]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("user_id", tenant.UserID).
		WhereEq("provider", actions.BookingSource).
		Scope(models.LiveBookingConnections).
		First(ctx)
}

func Booking(ctx context.Context, tenant tenancy.Tenant) (*models.BookingConnection, error) {
	connection, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.BookingConnection, error) {
		return ownBooking(ctx, tenant)
	})
	if db.IsNotFound(err) {
		return nil, nil
	}

	return &connection, err
}

func ConnectBooking(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[BookingSetup]()
	if err != nil {
		return web.Fail(err)
	}

	base := calcom.CloudURL
	if form.BaseURL != nil && strings.TrimSpace(*form.BaseURL) != "" {
		base = strings.TrimRight(strings.TrimSpace(*form.BaseURL), "/")
		parsed, err := url.Parse(base)
		production := config.From(r).App.Env == config.Production
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && (production || parsed.Scheme != "http")) {
			return web.Fail(lookups.Invalid("base_url", "Enter the https address of your Cal.com API, such as https://api.cal.com."))
		}
	}
	key := strings.TrimSpace(form.APIKey)

	profile, err := calcom.Me(r, base, key)
	if errors.Is(err, calcom.ErrRefused) {
		return web.Fail(lookups.Invalid("api_key", "Cal.com did not accept this API key."))
	}
	if err != nil {
		return web.Fail(lookups.Invalid("api_key", "Cal.com could not be reached: "+err.Error()))
	}

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return web.Fail(err)
	}
	connection := models.BookingConnection{
		WorkspaceID:   tenant.WorkspaceID,
		UserID:        tenant.UserID,
		Provider:      actions.BookingSource,
		BaseURL:       base,
		APIKey:        crypt.NewEncrypted(key),
		Username:      optionalText(profile.Username),
		WebhookSecret: crypt.NewEncrypted(hex.EncodeToString(secret)),
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if existing, err := ownBooking(ctx, tenant); err == nil {
			disconnectBooking(ctx, existing)
		} else if !db.IsNotFound(err) {
			return err
		}

		return model.Create(ctx, &connection)
	})
	if err != nil {
		return web.Fail(err)
	}

	subscriber := config.From(r).App.URL + "/hooks/calcom/" + tenant.WorkspaceID.String() + "/" + connection.ID.String()
	webhookID, hookErr := calcom.CreateWebhook(r, base, key, subscriber, connection.WebhookSecret.Value)
	err = tenant.Scope(r, func(ctx context.Context) error {
		if hookErr != nil {
			message := clipString("Bookings will not arrive: Cal.com refused the webhook address. "+hookErr.Error(), 1024)
			return model.Update(ctx, &connection, db.Values{"status": "error", "last_error": message})
		}

		return model.Update(ctx, &connection, db.Values{"webhook_id": webhookID, "status": "active", "last_error": nil})
	})
	if err != nil {
		return web.Fail(err)
	}

	if hookErr != nil {
		inertia.Flash(r, "toast", "Cal.com connected as "+profile.Username+", but bookings can't reach this server yet.")
	} else {
		inertia.Flash(r, "toast", "Cal.com connected as "+profile.Username+". New bookings will land on your contacts.")
	}

	return web.Back()
}

func DisconnectBooking(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		connection, err := ownBooking(ctx, tenant)
		if err != nil {
			return err
		}
		disconnectBooking(ctx, connection)

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Cal.com disconnected. Meetings already booked stay on their records.")

	return web.Back()
}

func disconnectBooking(ctx context.Context, connection models.BookingConnection) {
	if connection.WebhookID != nil {
		if err := calcom.DeleteWebhook(ctx, connection.BaseURL, connection.APIKey.Value, *connection.WebhookID); err != nil {
			slog.WarnContext(ctx, "the Cal.com webhook could not be removed", "error", err)
		}
	}
	_ = model.Update(ctx, &connection, db.Values{"deleted_at": date.Now(ctx), "api_key": crypt.NewEncrypted(""), "webhook_id": nil})
}

type bookingLink struct {
	Title   string `json:"title"`
	Minutes int    `json:"minutes"`
	URL     string `json:"url"`
}

func BookingLinks(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	connection, err := Booking(r, tenant)
	if err != nil {
		return web.Fail(err)
	}
	if connection == nil || connection.Username == nil {
		return web.JSON(map[string]any{"connected": false, "links": []bookingLink{}})
	}

	types, err := calcom.EventTypes(r, connection.BaseURL, connection.APIKey.Value, *connection.Username)
	if err != nil {
		return web.JSON(map[string]any{"connected": true, "links": []bookingLink{}, "error": err.Error()})
	}
	links := make([]bookingLink, 0, len(types))
	for _, kind := range types {
		if kind.Hidden || kind.BookingURL == "" {
			continue
		}
		links = append(links, bookingLink{Title: kind.Title, Minutes: kind.LengthInMinutes, URL: kind.BookingURL})
	}

	return web.JSON(map[string]any{"connected": true, "links": links})
}

func CalcomHook(r *web.Request) *web.Response {
	workspaceID, err := uuid.Parse(r.PathValue("workspace"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}
	connectionID, err := uuid.Parse(r.PathValue("connection"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}
	workspace, err := model.Find[models.Workspace](r, workspaceID)
	if err != nil || workspace.Closing() {
		return web.Abort(http.StatusNotFound)
	}

	connection, err := tenancy.RunValue(r, workspaceID, func(ctx context.Context) (models.BookingConnection, error) {
		return model.Query[models.BookingConnection]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("id", connectionID).
			Scope(models.LiveBookingConnections).
			First(ctx)
	})
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if !calcom.ValidSignature(connection.WebhookSecret.Value, r.Header.Get("X-Cal-Signature-256"), body) {
		return web.Abort(http.StatusUnauthorized)
	}

	var event calcom.Event
	if err := json.Unmarshal(body, &event); err != nil {
		return web.Abort(http.StatusBadRequest)
	}

	outcome, err := tenancy.RunValue(r, workspaceID, func(ctx context.Context) (*actions.BookingOutcome, error) {
		outcome, err := actions.RecordBooking(ctx, connection, event)
		if err != nil {
			return nil, err
		}
		return outcome, model.Update(ctx, &connection, db.Values{"last_booking_at": date.Now(ctx), "status": "active", "last_error": nil})
	})
	if err != nil {
		return web.Fail(err)
	}
	if outcome != nil {
		guest := ""
		if person, ok := event.Payload.Guest(); ok {
			guest = cmpOr(person.Name, person.Email)
		}
		notifications.Settle(r, notifications.Booking(r, workspaceID, connection.UserID, outcome.Activity, guest, outcome.Kind))
	}

	return web.JSON(map[string]bool{"received": true})
}

func optionalText(text string) *string {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return &text
}

func clipString(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit])
	}

	return text
}

func cmpOr(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}

	return ""
}

var transparentGIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00, 0x01, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00,
	0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00, 0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00,
	0x01, 0x00, 0x01, 0x00, 0x00, 0x02, 0x02, 0x44, 0x01, 0x00, 0x3b,
}

func TrackOpen(r *web.Request) *web.Response {
	_ = track(r, r.PathValue("workspace"), r.PathValue("token"), false)

	return web.Text(string(transparentGIF)).WithHeader("Content-Type", "image/gif").WithHeader("Cache-Control", "no-store")
}

func TrackClick(r *web.Request) *web.Response {
	token, encoded := r.PathValue("token"), r.PathValue("link")
	if !hmac.Equal([]byte(LinkSignature(r, token, encoded)), []byte(r.PathValue("signature"))) {
		return web.Abort(http.StatusNotFound)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	link := string(decoded)
	if err != nil || !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") {
		return web.Abort(http.StatusNotFound)
	}
	_ = track(r, r.PathValue("workspace"), token, true)

	return web.Redirect(link)
}

func track(ctx context.Context, workspace, token string, clicked bool) error {
	ctx = tenancy.Without(ctx)
	workspaceID, err := uuid.Parse(workspace)
	if err != nil {
		return err
	}
	message, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("tracking_token", token).First(ctx)
	})
	if err != nil {
		return err
	}

	return tenancy.Run(events.As(ctx, nil, events.SourcePublic), message.WorkspaceID, func(ctx context.Context) error {
		now := date.Now(ctx)
		column, at, first := "opens", "opened_at", message.OpenedAt == nil
		if clicked {
			column, at, first = "clicks", "clicked_at", message.ClickedAt == nil
		}
		if _, err := db.Exec(ctx, "UPDATE messages SET "+column+" = "+column+" + 1, "+at+" = coalesce("+at+", ?) WHERE workspace_id = ? AND id = ?",
			now, message.WorkspaceID, message.ID); err != nil {
			return err
		}
		if !clicked || !first || message.ContactID == nil {
			return nil
		}
		subject := valueOr(message.Subject)

		return events.Record(ctx, message.WorkspaceID, models.EntityContact, *message.ContactID, "clicked", events.Change{Field: "email", After: &subject})
	})
}

type TemplateForm struct {
	Name    string         `json:"name"`
	Channel models.Channel `json:"channel"`
	Subject *string        `json:"subject"`
	Body    string         `json:"body"`
	Shared  bool           `json:"shared"`
}

func (f *TemplateForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Channel, rule.Required, rule.In(models.Channels...)),
		rule.Field(&f.Subject, rule.Max(256)),
		rule.Field(&f.Body, rule.Required, rule.Max(20000)),
	)
}

func usableTemplates(tenant tenancy.Tenant) *model.Builder[models.MessageTemplate] {
	return model.Query[models.MessageTemplate]().With("creator").WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveTemplates).
		WhereRaw("(shared OR creator_id = ?)", tenant.UserID).OrderBy("name").OrderBy("id")
}

func Templates(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	templates, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.MessageTemplate, error) {
		return usableTemplates(tenant).Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	if r.Header.Get("X-Inertia") == "" && strings.Contains(r.Header.Get("Accept"), "application/json") {
		return web.JSON(map[string]any{"templates": templates})
	}

	return inertia.Render("settings/Templates", inertia.Props{"templates": templates, "channels": models.Channels})
}

func StoreTemplate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[TemplateForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		template := models.MessageTemplate{WorkspaceID: tenant.WorkspaceID, Name: strings.TrimSpace(form.Name), Channel: form.Channel,
			Subject: form.Subject, Body: form.Body, CreatorID: tenant.UserID, Shared: form.Shared}
		if form.Channel != models.ChannelEmail {
			template.Subject = nil
		}
		if err := model.Create(ctx, &template); err != nil {
			return err
		}
		return model.Update(ctx, &template, db.Values{"shared": form.Shared})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Template saved.")

	return web.Back()
}

func UpdateTemplate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "template")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[TemplateForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		template, err := ownTemplate(ctx, tenant, id)
		if err != nil {
			return err
		}
		subject := form.Subject
		if form.Channel != models.ChannelEmail {
			subject = nil
		}
		return model.Update(ctx, &template, db.Values{"name": strings.TrimSpace(form.Name), "channel": form.Channel, "subject": subject, "body": form.Body, "shared": form.Shared})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Template saved.")

	return web.Back()
}

func DestroyTemplate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "template")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		template, err := ownTemplate(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &template, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Template removed.")

	return web.Back()
}

func ownTemplate(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.MessageTemplate, error) {
	template, err := usableTemplates(tenant).WhereEq("id", id).First(ctx)
	if db.IsNotFound(err) {
		return template, &web.Error{Status: http.StatusNotFound}
	}
	if err == nil && template.CreatorID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
		return template, &web.Error{Status: http.StatusForbidden}
	}

	return template, err
}

func filterThreadConnection(q *model.Builder[models.Message], connectionID *uuid.UUID) *model.Builder[models.Message] {
	if connectionID == nil {
		return q.WhereNull("channel_connection_id")
	}
	return q.WhereEq("channel_connection_id", *connectionID)
}

func takeoverMinutes(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID) int {
	rows, err := model.Query[models.Agent]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("kind", models.AgentWhatsApp).
		WhereEq("enabled", true).
		Scope(models.LiveAgents).
		OrderBy("created_at").
		Get(ctx)
	if err != nil || len(rows) == 0 {
		return 30
	}
	target := ""
	if connectionID != nil {
		target = connectionID.String()
	}
	var fallback *models.Agent
	for i := range rows {
		conn := rows[i].WhatsApp().ChannelConnectionID
		if conn != "" && conn == target {
			return rows[i].WhatsApp().TakeoverMinutes()
		}
		if conn == "" && fallback == nil {
			fallback = &rows[i]
		}
	}
	if fallback != nil {
		return fallback.WhatsApp().TakeoverMinutes()
	}
	return 30
}

func findThread(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.WhatsAppThread, error) {
	thread, err := model.Query[models.WhatsAppThread]().
		With("contact", "deal").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		First(ctx)
	if db.IsNotFound(err) {
		return thread, &web.Error{Status: http.StatusNotFound}
	}
	return thread, err
}

func whatsappQueue(query *model.Builder[models.WhatsAppThread], queue string, userID uuid.UUID, now time.Time) *model.Builder[models.WhatsAppThread] {
	switch queue {
	case "mine":
		return query.WhereEq("status", models.ThreadOpen).WhereEq("assignee_id", userID)
	case "unassigned":
		return query.WhereEq("status", models.ThreadOpen).WhereNull("assignee_id")
	case "human":
		return query.WhereEq("status", models.ThreadOpen).WhereNotNull("handoff_urgency").
			OrderByRaw("coalesce(handoff_at, last_inbound_at) ASC NULLS LAST")
	case "expiring":
		return query.WhereEq("status", models.ThreadOpen).
			WhereRaw("last_inbound_at > ? AND last_inbound_at <= ? AND (handoff_urgency IS NOT NULL OR last_outbound_at IS NULL OR last_outbound_at < last_inbound_at)",
				now.Add(-24*time.Hour), now.Add(-22*time.Hour)).
			OrderBy("last_inbound_at")
	default:
		return query
	}
}

func ReadWhatsAppQueue(ctx context.Context, tenant tenancy.Tenant, queue, qualification string) ([]models.WhatsAppThread, error) {
	if !slices.Contains([]string{"", "all", "mine", "unassigned", "human", "expiring"}, queue) {
		return nil, lookups.Invalid("queue", "Choose a conversation queue.")
	}
	if qualification != "" && !slices.Contains(models.QualificationStatuses, qualification) {
		return nil, lookups.Invalid("qualification", "Choose an existing qualification status.")
	}
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]models.WhatsAppThread, error) {
		query := model.Query[models.WhatsAppThread]().WhereEq("workspace_id", tenant.WorkspaceID).With("contact", "deal")
		if qualification != "" {
			query = query.WhereEq("qualification_status", qualification)
		}
		threads, err := whatsappQueue(query, queue, tenant.UserID, date.Now(ctx)).
			OrderByRaw("last_message_at DESC NULLS LAST").OrderBy("id").Limit(25).Get(ctx)
		if err != nil {
			return nil, err
		}
		return threads, applyThreadReadCounts(ctx, tenant, threads)
	})
}

func whatsappThreadHistory(tenant tenancy.Tenant, thread models.WhatsAppThread) *model.Builder[models.Message] {
	return filterThreadConnection(model.Query[models.Message]().
		WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("channel", models.ChannelWhatsApp).
		WhereEq("thread_key", "wa:"+thread.ContactPhone), thread.ChannelConnectionID).Scope(models.LiveMessages)
}

func ReadWhatsAppConversation(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (map[string]any, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (map[string]any, error) {
		thread, err := findThread(ctx, tenant, id)
		if err != nil {
			return nil, err
		}
		messages, err := whatsappThreadHistory(tenant, thread).OrderByDesc("sent_at").OrderByDesc("id").Limit(20).Get(ctx)
		if err != nil {
			return nil, err
		}
		slices.Reverse(messages)
		threads := []models.WhatsAppThread{thread}
		if err := applyThreadReadCounts(ctx, tenant, threads); err != nil {
			return nil, err
		}
		return map[string]any{"thread": threads[0], "messages": messages, "window_open": thread.WindowOpen(date.Now(ctx)),
			"path": tenant.Path("/inbox?thread=" + id.String())}, nil
	})
}

func ShowThread(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	var before *uuid.UUID
	if raw := r.URL.Query().Get("before"); raw != "" {
		cursor, err := uuid.Parse(raw)
		if err != nil {
			return web.Abort(http.StatusBadRequest)
		}
		before = &cursor
	}

	payload, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (map[string]any, error) {
		thread, err := findThread(ctx, tenant, id)
		if err != nil {
			return nil, err
		}
		page := whatsappThreadHistory(tenant, thread).
			With("user").
			OrderByDesc("sent_at").OrderByDesc("id").Limit(51)
		if before != nil {
			cursor, err := whatsappThreadHistory(tenant, thread).WhereEq("id", *before).First(ctx)
			if db.IsNotFound(err) {
				return nil, web.Errorf(http.StatusNotFound, "That message no longer belongs to this conversation.")
			}
			if err != nil {
				return nil, err
			}
			page = page.WhereRaw("(sent_at, id) < (?, ?)", cursor.SentAt, cursor.ID)
		}
		msgs, err := page.Get(ctx)
		if err != nil {
			return nil, err
		}
		var older *uuid.UUID
		if len(msgs) > 50 {
			msgs = msgs[:50]
			cursor := msgs[len(msgs)-1].ID
			older = &cursor
		}
		slices.Reverse(msgs)
		now := date.Now(ctx)
		if before == nil && thread.UnreadCount > 0 {
			if _, err := db.Exec(ctx, `INSERT INTO whatsapp_thread_reads (id, workspace_id, thread_id, user_id, read_count, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (workspace_id, thread_id, user_id) DO UPDATE SET
					read_count = greatest(whatsapp_thread_reads.read_count, excluded.read_count), updated_at = excluded.updated_at`,
				uuid.NewV7(), tenant.WorkspaceID, id, tenant.UserID, thread.UnreadCount, now, now); err != nil {
				return nil, err
			}
		}
		thread.UnreadCount = 0
		var windowExpires *time.Time
		if thread.LastInboundAt != nil {
			exp := thread.LastInboundAt.Add(24 * time.Hour)
			windowExpires = &exp
		}
		return map[string]any{
			"thread":            thread,
			"messages":          msgs,
			"window_open":       thread.WindowOpen(now),
			"window_expires_at": windowExpires,
			"ai_live":           thread.AIActive(now),
			"older":             older,
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(payload)
}

func applyThreadReadCounts(ctx context.Context, tenant tenancy.Tenant, threads []models.WhatsAppThread) error {
	if len(threads) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(threads))
	for i, thread := range threads {
		ids[i] = thread.ID
	}
	type cursor struct {
		ThreadID  uuid.UUID
		ReadCount int32
	}
	rows, err := db.Select[cursor](ctx, `SELECT thread_id, read_count FROM whatsapp_thread_reads
		WHERE workspace_id = ? AND user_id = ? AND thread_id = ANY(?::uuid[])`, tenant.WorkspaceID, tenant.UserID, ids)
	if err != nil {
		return err
	}
	counts := make(map[uuid.UUID]int32, len(rows))
	for _, row := range rows {
		counts[row.ThreadID] = row.ReadCount
	}
	for i := range threads {
		threads[i].UnreadCount = max(0, threads[i].UnreadCount-counts[threads[i].ID])
	}
	return nil
}

type ThreadReplyForm struct {
	Body               string   `json:"body"`
	Template           string   `json:"template"`
	TemplateLanguage   string   `json:"template_language"`
	TemplateParameters []string `json:"template_parameters"`
	KeepAI             bool     `json:"keep_ai"`
}

func (f *ThreadReplyForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Body, rule.When(f.Template == "", rule.Required), rule.Max(4096)),
		rule.Field(&f.Template, rule.Max(128), rule.Regex(`^[a-z0-9_]+$`)),
		rule.Field(&f.TemplateLanguage, rule.Max(16), rule.Regex(`^[a-zA-Z_]+$`)),
		rule.Field(&f.TemplateParameters, rule.Max(32)),
	)
}

func ReplyThread(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ThreadReplyForm]()
	if err != nil {
		return web.Fail(err)
	}

	thread, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppThread, error) {
		return findThread(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}
	now := date.Now(r)
	if form.Template == "" && !thread.WindowOpen(now) {
		return web.Fail(lookups.Invalid("body", "The 24-hour WhatsApp reply window has closed. Use an approved template to reach out."))
	}
	route, err := channels.ConnectionRoute(r, tenant.WorkspaceID, thread.ChannelConnectionID, models.ChannelWhatsApp)
	if err != nil {
		return web.Fail(err)
	}
	if route.Provider == "" || route.Provider == "disabled" {
		return web.Fail(lookups.Invalid("body", "No WhatsApp sender is enabled for this conversation."))
	}

	threadKey := "wa:" + thread.ContactPhone
	to := thread.ContactPhone
	body := strings.TrimSpace(form.Body)
	if form.Template != "" && body == "" {
		body = "[template] " + form.Template
	}
	msg := models.Message{
		ID:                  uuid.NewV7(),
		WorkspaceID:         tenant.WorkspaceID,
		Channel:             models.ChannelWhatsApp,
		ChannelConnectionID: thread.ChannelConnectionID,
		Metadata:            db.NewJSON(models.JSONObject{"whatsapp_phone_number_id": route.WhatsApp.PhoneNumberID}),
		Direction:           "outbound",
		Provider:            route.Provider,
		ThreadKey:           &threadKey,
		ToAddresses:         &to,
		BodyText:            &body,
		Snippet:             snippet(body),
		Status:              models.MessageQueued,
		SentAt:              now,
		ContactID:           thread.ContactID,
		DealID:              thread.DealID,
		UserID:              &tenant.UserID,
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		return actions.RecordOutbound(ctx, &msg)
	})
	if err != nil {
		return web.Fail(err)
	}

	var template *channels.Template
	if form.Template != "" {
		template = &channels.Template{Name: form.Template, Language: form.TemplateLanguage, Parameters: form.TemplateParameters}
	}
	externalID, sendErr := route.Send(r, channels.Message{
		Channel:   string(models.ChannelWhatsApp),
		To:        thread.ContactPhone,
		Text:      body,
		Key:       "crm-wa-reply-" + msg.ID.String(),
		Reference: msg.ID.String(),
		Template:  template,
	})
	status, failure := models.MessageSent, (*string)(nil)
	if sendErr != nil {
		status = models.MessageFailed
		text := sendErr.Error()
		if len(text) > 1024 {
			text = text[:1024]
		}
		failure = &text
	}

	var pauseMinutes *int
	if sendErr == nil && form.Template == "" && !form.KeepAI {
		minutes := 30
		pauseMinutes = &minutes
		_ = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
			m := takeoverMinutes(ctx, tenant.WorkspaceID, thread.ChannelConnectionID)
			pauseMinutes = &m
			return nil
		})
	}
	if err := tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		if err := actions.RecordSendResult(ctx, &msg, externalID, status, failure); err != nil {
			return err
		}
		if sendErr == nil {
			if err := actions.TouchWhatsAppOutbound(ctx, tenant.WorkspaceID, thread.ChannelConnectionID, thread.ContactPhone, thread.ContactID, thread.DealID, now, pauseMinutes, "A team member replied"); err != nil {
				return err
			}
			return actions.FinishWhatsAppHumanReply(ctx, tenant.WorkspaceID, thread.ChannelConnectionID, thread.ContactPhone, now)
		}
		return nil
	}); err != nil {
		return web.Fail(err)
	}
	if sendErr != nil {
		return web.Fail(web.Errorf(http.StatusBadGateway, "%s", sendErr.Error()))
	}
	return web.JSON(map[string]any{"message": msg})
}

type PauseAIForm struct {
	Minutes *int    `json:"minutes"`
	Note    *string `json:"note"`
}

func (f *PauseAIForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Minutes, rule.Min(1), rule.Max(10080)),
		rule.Field(&f.Note, rule.Max(512)),
	)
}

func PauseThreadAI(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[PauseAIForm]()
	if err != nil {
		return web.Fail(err)
	}
	thread, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppThread, error) {
		thread, err := findThread(ctx, tenant, id)
		if err != nil {
			return thread, err
		}
		var until any
		if form.Minutes != nil {
			until = date.Now(ctx).Add(time.Duration(*form.Minutes) * time.Minute)
		}
		note := "Paused by team"
		if form.Note != nil && strings.TrimSpace(*form.Note) != "" {
			note = strings.TrimSpace(*form.Note)
		}
		if err := model.Update(ctx, &thread, db.Values{"ai_state": models.AIStatePaused, "ai_paused_until": until, "ai_note": note,
			"intake": db.NewJSON(models.WhatsAppIntake{})}); err != nil {
			return thread, err
		}
		return thread, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"thread": thread})
}

func ResumeThreadAI(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	thread, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppThread, error) {
		thread, err := findThread(ctx, tenant, id)
		if err != nil {
			return thread, err
		}
		if err := model.Update(ctx, &thread, db.Values{"ai_state": models.AIStateActive, "ai_paused_until": nil, "ai_note": nil, "handoff_urgency": nil, "handoff_at": nil,
			"intake": db.NewJSON(models.WhatsAppIntake{})}); err != nil {
			return thread, err
		}
		return thread, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"thread": thread})
}

type ThreadStatusForm struct {
	Status string `json:"status"`
}

func (f *ThreadStatusForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Status, rule.Required, rule.In(models.ThreadOpen, models.ThreadClosed)),
	)
}

func UpdateThreadStatus(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ThreadStatusForm]()
	if err != nil {
		return web.Fail(err)
	}
	thread, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppThread, error) {
		thread, err := findThread(ctx, tenant, id)
		if err != nil {
			return thread, err
		}
		if err := model.Update(ctx, &thread, db.Values{"status": form.Status, "intake": db.NewJSON(models.WhatsAppIntake{})}); err != nil {
			return thread, err
		}
		return thread, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"thread": thread})
}

type ThreadAssignmentForm struct {
	AssigneeID *uuid.UUID `json:"assignee_id"`
	PreviousID *uuid.UUID `json:"previous_id"`
}

func UpdateThreadAssignment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Features.Has(models.ModuleWhatsApp) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "thread")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Bind[ThreadAssignmentForm]()
	if err != nil {
		return web.Fail(err)
	}
	thread, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.WhatsAppThread, error) {
		thread, err := model.Query[models.WhatsAppThread]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).LockForUpdate().First(ctx)
		if db.IsNotFound(err) {
			return thread, &web.Error{Status: http.StatusNotFound}
		}
		if err != nil {
			return thread, err
		}
		if !equalAssignee(thread.AssigneeID, form.PreviousID) && !equalAssignee(thread.AssigneeID, form.AssigneeID) {
			return thread, web.Errorf(http.StatusConflict, "The assignee changed. Refresh the conversation and try again.")
		}
		if err := lookups.EnsureOwner(ctx, tenant, form.AssigneeID, "assignee_id"); err != nil {
			return thread, err
		}
		if err := model.Update(ctx, &thread, db.Values{"assignee_id": form.AssigneeID}); err != nil {
			return thread, err
		}
		return thread, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]any{"thread": thread})
}

func equalAssignee(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
