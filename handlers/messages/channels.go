package messages

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"path"

	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/channels"
	"app/handlers/lookups"
	"app/jobs"
	"app/models"
	"app/services"
	"app/tenancy"
)

type ChannelSettings struct {
	Channel       string `json:"channel"`
	Provider      string `json:"provider"`
	Name          string `json:"name"`
	IsDefault     *bool  `json:"is_default"`
	Enabled       bool   `json:"enabled"`
	Sender        string `json:"sender"`
	Domain        string `json:"domain"`
	FromName      string `json:"from_name"`
	ReplyTo       string `json:"reply_to"`
	Region        string `json:"region"`
	Mode          string `json:"mode"`
	APIKey        string `json:"api_key"`
	ClientID      string `json:"client_id"`
	AccessKey     string `json:"access_key"`
	WebhookSecret string `json:"webhook_secret"`
	Token         string `json:"token"`
	AppSecret     string `json:"app_secret"`
	VerifyToken   string `json:"verify_token"`
	BusinessID    string `json:"business_account_id"`
	BotToken      string `json:"bot_token"`
	ChatID        string `json:"chat_id"`
	AccessKeyID   string `json:"access_key_id"`
	SecretKey     string `json:"secret_access_key"`
}

func (f *ChannelSettings) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.Max(16)),
		rule.Field(&f.Provider, rule.Max(32)),
		rule.Field(&f.Name, rule.Max(128)),
		rule.Field(&f.Sender, rule.Max(256)),
		rule.Field(&f.Domain, rule.Max(256)),
		rule.Field(&f.FromName, rule.Max(128)),
		rule.Field(&f.ReplyTo, rule.Max(256)),
		rule.Field(&f.Region, rule.Max(32)),
		rule.Field(&f.Mode, rule.Max(16)),
		rule.Field(&f.APIKey, rule.Max(512)),
		rule.Field(&f.ClientID, rule.Max(128)),
		rule.Field(&f.AccessKey, rule.Max(512)),
		rule.Field(&f.WebhookSecret, rule.Max(256)),
		rule.Field(&f.Token, rule.Max(2048)),
		rule.Field(&f.AppSecret, rule.Max(256)),
		rule.Field(&f.VerifyToken, rule.Max(256)),
		rule.Field(&f.BusinessID, rule.Max(64)),
		rule.Field(&f.BotToken, rule.Max(256)),
		rule.Field(&f.ChatID, rule.Max(64)),
		rule.Field(&f.AccessKeyID, rule.Max(128)),
		rule.Field(&f.SecretKey, rule.Max(256)),
	)
}

func UpdateChannel(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	channel := models.Channel(r.PathValue("channel"))
	if channel != models.ChannelSMS && channel != models.ChannelWhatsApp && channel != models.ChannelEmail && channel != models.ChannelTelegram {
		return web.Abort(http.StatusNotFound)
	}
	form, err := r.Validate[ChannelSettings]()
	if err != nil {
		return web.Fail(err)
	}
	return saveChannelConnection(r, tenant, nil, channel, form)
}

func StoreChannelConnection(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ChannelSettings]()
	if err != nil {
		return web.Fail(err)
	}
	channel := models.Channel(strings.TrimSpace(form.Channel))
	if channel != models.ChannelEmail && channel != models.ChannelSMS && channel != models.ChannelWhatsApp && channel != models.ChannelTelegram {
		return web.Fail(lookups.Invalid("channel", "Pick email, sms, whatsapp or telegram."))
	}
	return saveChannelConnection(r, tenant, new(uuid.UUID), channel, form)
}

func UpdateChannelConnection(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ChannelSettings]()
	if err != nil {
		return web.Fail(err)
	}
	return saveChannelConnection(r, tenant, &id, models.Channel(strings.TrimSpace(form.Channel)), form)
}

func DestroyChannelConnection(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		if _, err := model.Query[models.Workspace]().WhereEq("id", tenant.WorkspaceID).LockForUpdate().First(ctx); err != nil {
			return err
		}
		connection, err := model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
		if db.IsNotFound(err) {
			return &web.Error{Status: http.StatusNotFound}
		}
		if err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "DELETE FROM channel_connections WHERE workspace_id = ? AND id = ?", tenant.WorkspaceID, connection.ID); err != nil {
			return err
		}
		if connection.IsDefault {
			next, err := model.Query[models.ChannelConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("channel", connection.Channel).
				OrderByDesc("enabled").OrderBy("created_at").OrderBy("id").First(ctx)
			if err == nil {
				if err := model.Update(ctx, &next, db.Values{"is_default": true}); err != nil {
					return err
				}
			} else if !db.IsNotFound(err) {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", "Channel removed.")
	return web.Back()
}

func saveChannelConnection(r *web.Request, tenant tenancy.Tenant, targetID *uuid.UUID, channel models.Channel, form ChannelSettings) *web.Response {
	err := tenant.Scope(r, func(ctx context.Context) error {
		// Lock the workspace row so concurrent saves cannot race defaults or clobber secrets.
		workspace, err := model.Query[models.Workspace]().WhereEq("id", tenant.WorkspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		var connection models.ChannelConnection
		switch {
		case targetID == nil:
			connection, err = model.Query[models.ChannelConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("channel", channel).
				OrderByDesc("is_default").OrderBy("created_at").OrderBy("id").First(ctx)
			if db.IsNotFound(err) {
				connection = models.ChannelConnection{WorkspaceID: tenant.WorkspaceID, Channel: channel}
				err = nil
			}
		case *targetID == (uuid.UUID{}):
			connection = models.ChannelConnection{WorkspaceID: tenant.WorkspaceID, Channel: channel}
		default:
			connection, err = model.Query[models.ChannelConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", *targetID).First(ctx)
			if db.IsNotFound(err) {
				return &web.Error{Status: http.StatusNotFound}
			}
			channel = connection.Channel
		}
		if err != nil {
			return err
		}
		if channel == models.ChannelWhatsApp && (connection.ID == (uuid.UUID{}) || (!connection.Enabled && form.Enabled)) {
			spec := workspace.PlanSpec()
			if spec.MaxWhatsAppNumbers == 0 {
				return lookups.Invalid("sender", "Meta WhatsApp Cloud API numbers require the Micro plan or higher.")
			}
			if spec.MaxWhatsAppNumbers > 0 {
				query := model.Query[models.ChannelConnection]().
					WhereEq("workspace_id", tenant.WorkspaceID).
					WhereEq("channel", models.ChannelWhatsApp)
				if connection.ID != (uuid.UUID{}) {
					query = query.WhereNe("id", connection.ID)
				}
				waCount, err := query.Count(ctx)
				if err != nil {
					return err
				}
				if waCount >= spec.MaxWhatsAppNumbers {
					return lookups.Invalid("sender", fmt.Sprintf("Your %s plan allows up to %d WhatsApp number(s). Upgrade in Settings, Billing to add more.", spec.Name, spec.MaxWhatsAppNumbers))
				}
			}
		}

		provider := cmp.Or(strings.TrimSpace(form.Provider), connection.Provider, channels.DefaultProvider(channel))
		allowedProviders := channels.ProvidersFor(channel)
		validProvider := false
		for _, candidate := range allowedProviders {
			if candidate == provider {
				validProvider = true
				break
			}
		}
		if !validProvider {
			return lookups.Invalid("provider", "Pick a supported provider for this channel.")
		}

		sender := cmp.Or(strings.TrimSpace(form.Sender), connection.Sender)
		name := cmp.Or(strings.TrimSpace(form.Name), connection.Name, sender)

		cfg := maps.Clone(connection.Config.V)
		if cfg == nil {
			cfg = models.JSONObject{}
		}
		for key, value := range map[string]string{
			"domain":              form.Domain,
			"from_name":           form.FromName,
			"reply_to":            form.ReplyTo,
			"region":              form.Region,
			"mode":                form.Mode,
			"business_account_id": form.BusinessID,
			"chat_id":             form.ChatID,
		} {
			if value = strings.TrimSpace(value); value != "" {
				cfg[key] = value
			}
		}

		secrets := maps.Clone(connection.Credentials.Value)
		if secrets == nil {
			secrets = map[string]string{}
		}
		var values map[string]string
		var required []string
		switch channel {
		case models.ChannelEmail:
			values = map[string]string{"access_key_id": form.AccessKeyID, "secret_access_key": form.SecretKey}
			if mode, _ := cfg["mode"].(string); mode == "byo" {
				required = []string{"access_key_id", "secret_access_key"}
			}
		case models.ChannelSMS:
			values = map[string]string{"api_key": form.APIKey, "client_id": form.ClientID, "access_key": form.AccessKey, "webhook_secret": form.WebhookSecret}
			if provider == channels.NoriaSMS {
				required = []string{"api_key", "client_id", "webhook_secret"}
			}
		case models.ChannelWhatsApp:
			values = map[string]string{"token": form.Token, "app_secret": form.AppSecret, "verify_token": form.VerifyToken, "business_account_id": form.BusinessID}
			if provider == channels.WhatsAppCloud {
				required = []string{"token", "app_secret", "verify_token"}
			}
		case models.ChannelTelegram:
			values = map[string]string{"bot_token": form.BotToken, "webhook_secret": form.WebhookSecret}
		}
		for key, value := range values {
			if value = strings.TrimSpace(value); value != "" {
				secrets[key] = value
			}
		}
		if form.Enabled {
			if sender == "" {
				return lookups.Invalid("sender", "Enter an approved sender.")
			}
			if channel == models.ChannelWhatsApp && provider == channels.WhatsAppCloud && (!channels.ValidWhatsAppID(sender) ||
				(secrets["business_account_id"] != "" && !channels.ValidWhatsAppID(secrets["business_account_id"]))) {
				return lookups.Invalid("sender", "Enter numeric WhatsApp phone and business account IDs.")
			}
			platform := services.From(ctx).Messaging
			if channel == models.ChannelWhatsApp && provider == channels.WhatsAppCloud && platform.WhatsApp.PhoneNumberID == sender &&
				(platform.WorkspaceID != tenant.WorkspaceID.String() || platform.WhatsApp.Number != "") {
				return lookups.Invalid("sender", "This number is already configured for the platform.")
			}
			for _, key := range required {
				if secrets[key] == "" {
					return lookups.Invalid(key, "Enter this credential to enable the channel.")
				}
			}
		}

		existingCount, err := model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("channel", channel).Count(ctx)
		if err != nil {
			return err
		}
		isDefault := connection.IsDefault
		if form.IsDefault != nil {
			isDefault = *form.IsDefault
		} else if connection.ID == (uuid.UUID{}) && existingCount == 0 {
			isDefault = true
		}
		if isDefault {
			if _, err := db.Exec(ctx, "UPDATE channel_connections SET is_default = false, updated_at = ? WHERE workspace_id = ? AND channel = ? AND is_default AND id <> ?",
				date.Now(ctx), tenant.WorkspaceID, channel, connection.ID); err != nil {
				return err
			}
		}

		status := cmp.Or(connection.Status, "active")
		credentials := crypt.NewEncrypted(secrets)
		if connection.ID == (uuid.UUID{}) {
			connection.Provider, connection.Name, connection.IsDefault = provider, name, isDefault
			connection.Enabled, connection.Status, connection.Sender = form.Enabled, status, sender
			connection.Config, connection.Credentials = db.NewJSON(cfg), credentials
			return model.Create(ctx, &connection)
		}
		return model.Update(ctx, &connection, db.Values{
			"provider": provider, "name": name, "is_default": isDefault,
			"enabled": form.Enabled, "status": status, "sender": sender,
			"config": db.NewJSON(cfg), "credentials": credentials,
		})
	})
	if db.IsUniqueViolation(err) {
		err = lookups.Invalid("sender", "This sender is already connected.")
	}
	if err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", "Channel saved.")
	return web.Back()
}

func NativeWhatsAppVerify(r *web.Request) *web.Response {
	_, routes, response := whatsappHookRoutes(r)
	if response != nil {
		return response
	}
	for _, route := range routes {
		if sharedSecret(route.WhatsApp.VerifyToken, r.URL.Query().Get("hub.verify_token")) {
			return WhatsAppChallenge(r, route.WhatsApp.VerifyToken)
		}
	}
	return web.Abort(http.StatusForbidden)
}

func WhatsAppChallenge(r *web.Request, secret string) *web.Response {
	query := r.URL.Query()
	if query.Get("hub.mode") != "subscribe" || !sharedSecret(secret, query.Get("hub.verify_token")) || query.Get("hub.challenge") == "" {
		return web.Abort(http.StatusForbidden)
	}
	return web.Text(query.Get("hub.challenge"))
}

func ReadWhatsAppUpdate(r *web.Request, secret string) (channels.WhatsAppEvent, *web.Response) {
	return readWhatsAppUpdate(r, func(body []byte, signature string) bool {
		return channels.WhatsAppSignature(secret, signature, body)
	})
}

func readWhatsAppUpdate(r *web.Request, verify func([]byte, string) bool) (channels.WhatsAppEvent, *web.Response) {
	var event channels.WhatsAppEvent
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(body) > limit {
		return event, web.Abort(http.StatusBadRequest)
	}
	if !verify(body, r.Header.Get("X-Hub-Signature-256")) {
		return event, web.Abort(http.StatusForbidden)
	}
	if err := json.Unmarshal(body, &event); err != nil || event.Object != "whatsapp_business_account" {
		return event, web.Abort(http.StatusBadRequest)
	}
	return event, nil
}

func NativeWhatsAppHook(r *web.Request) *web.Response {
	workspaceID, routes, response := whatsappHookRoutes(r)
	if response != nil {
		return response
	}
	verified := map[string]channels.Route{}
	event, response := readWhatsAppUpdate(r, func(body []byte, signature string) bool {
		for _, route := range routes {
			if channels.WhatsAppSignature(route.WhatsApp.AppSecret, signature, body) {
				verified[route.WhatsApp.PhoneNumberID] = route
			}
		}
		return len(verified) > 0
	})
	if response != nil {
		return response
	}
	slog.InfoContext(r, "WhatsApp webhook received", "event", "webhook.received", "channel", "whatsapp",
		"workspace_id", workspaceID, "entries", len(event.Entries))
	err := tenancy.Run(tenancy.Without(r), workspaceID, func(ctx context.Context) error {
		for _, entry := range event.Entries {
			for _, change := range entry.Changes {
				if change.Field != "messages" {
					for _, route := range verified {
						if entry.ID != "" && entry.ID == route.WhatsApp.BusinessAccountID {
							if err := recordWhatsAppTemplateEvent(ctx, workspaceID, entry.ID, entry.Time, change.Field, change.Value); err != nil {
								return err
							}
							break
						}
					}
					continue
				}
				route, ok := verified[change.Value.Metadata.PhoneNumberID]
				if !ok || (route.WhatsApp.BusinessAccountID != "" && entry.ID != route.WhatsApp.BusinessAccountID) {
					continue
				}
				if err := recordWhatsAppChange(ctx, workspaceID, route.ConnectionID, change.Value); err != nil {
					return err
				}
				slog.InfoContext(ctx, "WhatsApp webhook processed", "event", "webhook.processed", "channel", "whatsapp",
					"workspace_id", workspaceID, "messages", len(change.Value.Messages), "statuses", len(change.Value.Statuses))
			}
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.JSON(map[string]bool{"ok": true})
}

type whatsappTemplateEvent struct {
	TemplateName string    `json:"template_name"`
	Language     string    `json:"template_language"`
	Kind         string    `json:"kind"`
	Value        string    `json:"value"`
	Reason       *string   `json:"reason"`
	ReportedAt   time.Time `json:"reported_at"`
}

func recordWhatsAppTemplateEvent(ctx context.Context, workspaceID uuid.UUID, businessID string, unix int64, field string, change channels.WhatsAppChange) error {
	var kind, value string
	switch field {
	case "message_template_status_update":
		kind, value = "status", change.TemplateEvent
	case "message_template_quality_update":
		kind, value = "quality", change.TemplateQuality
	case "message_template_components_update":
		kind, value = "components", "UPDATED"
	default:
		return nil
	}
	templateID := strings.Trim(string(change.TemplateID), `"`)
	if !channels.ValidWhatsAppID(businessID) || !channels.ValidWhatsAppID(templateID) ||
		change.TemplateName == "" || len(change.TemplateName) > 128 || len(change.TemplateLanguage) > 16 ||
		value == "" || len(value) > 64 {
		return nil
	}
	now := date.Now(ctx)
	reportedAt := now
	if unix > 0 && unix <= now.Add(time.Hour).Unix() {
		reportedAt = time.Unix(unix, 0)
	}
	reason := clipString(strings.TrimSpace(change.TemplateReason), 512)
	if unix <= 0 {
		unix = now.Truncate(5 * time.Minute).Unix()
	}
	key := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s|%s|%d|%s|%s|%s", businessID, templateID, unix, kind, value, reason)))
	_, err := db.Exec(ctx, `INSERT INTO whatsapp_template_events
		(id, workspace_id, business_account_id, template_id, template_name, template_language, kind, value, reason,
		 event_key, reported_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, nullif(?, ''), ?, ?) ON CONFLICT (workspace_id, event_key) DO NOTHING`,
		uuid.NewV7(), workspaceID, businessID, templateID, change.TemplateName, change.TemplateLanguage, kind, value,
		reason, key, reportedAt)
	return err
}

func whatsappHookRoutes(r *web.Request) (uuid.UUID, []channels.Route, *web.Response) {
	workspaceID, response := hookWorkspace(r)
	if response != nil {
		return workspaceID, nil, response
	}
	connections, err := channels.Connections(r, workspaceID, models.ChannelWhatsApp)
	if err != nil {
		return workspaceID, nil, web.Fail(err)
	}
	if len(connections) == 0 {
		route, err := channels.NativeWorkspace(r, workspaceID, models.ChannelWhatsApp)
		if err != nil {
			return workspaceID, nil, web.Fail(err)
		}
		if route.Provider == channels.WhatsAppCloud {
			return workspaceID, []channels.Route{route}, nil
		}
	}
	var routes []channels.Route
	for _, connection := range connections {
		if route := channels.RouteFromConnection(r, connection); route.Provider == channels.WhatsAppCloud {
			routes = append(routes, route)
		}
	}
	if len(routes) == 0 {
		return workspaceID, nil, web.Abort(http.StatusNotFound)
	}
	return workspaceID, routes, nil
}

func recordWhatsAppChange(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, change channels.WhatsAppChange) error {
	names := make(map[string]string, len(change.Contacts))
	for _, contact := range change.Contacts {
		names[contact.ID] = contact.Profile.Name
	}
	for _, inbound := range change.Messages {
		phone, ok := models.NormalizePhone("+" + strings.TrimPrefix(inbound.From, "+"))
		if !ok || inbound.ID == "" || len(inbound.ID) > 512 {
			continue
		}
		text, media := inbound.Content()
		metadata := models.JSONObject{"whatsapp_phone_number_id": change.Metadata.PhoneNumberID}
		if channels.ValidWhatsAppID(media.ID) {
			metadata["whatsapp_media_id"] = media.ID
			metadata["whatsapp_media_type"] = inbound.Type
			metadata["whatsapp_media_name"] = media.Name
			if text == "" {
				text = "WhatsApp " + inbound.Type
			}
		}
		referral := inbound.Referral
		if (referral.SourceType == "ad" || referral.SourceType == "post") && channels.ValidWhatsAppID(referral.SourceID) {
			metadata["whatsapp_source_id"] = referral.SourceID
			metadata["whatsapp_source_type"] = referral.SourceType
			if headline := strings.TrimSpace(referral.Headline); headline != "" {
				metadata["whatsapp_source_headline"] = clipString(headline, 256)
			}
		}
		replyID := cmp.Or(inbound.Interactive.ButtonReply.ID, inbound.Interactive.ListReply.ID)
		if inbound.Type == "interactive" && replyID != "" && len(replyID) <= 200 {
			metadata["whatsapp_reply_id"] = replyID
		}
		if text == "" {
			continue
		}
		sentAt := date.Now(ctx)
		if unix, err := strconv.ParseInt(inbound.Timestamp, 10, 64); err == nil && unix > 0 && unix <= sentAt.Add(time.Hour).Unix() {
			sentAt = time.Unix(unix, 0)
		}
		if metadata["whatsapp_source_id"] == nil {
			referral, err := campaignReply(ctx, workspaceID, connectionID, phone, inbound.Context.ID, sentAt)
			if err != nil {
				return err
			}
			if len(referral) > 0 {
				maps.Copy(metadata, referral)
			}
		}
		if _, err := actions.RecordInbound(ctx, workspaceID, actions.Inbound{
			Provider: channels.WhatsAppCloud, Channel: models.ChannelWhatsApp, ChannelConnectionID: connectionID, From: phone, FromName: names[inbound.From],
			Text: text, ExternalID: inbound.ID, SentAt: sentAt, Metadata: metadata,
		}); err != nil {
			return err
		}
	}
	for _, receipt := range change.Statuses {
		status := models.MessageStatus(receipt.Status)
		switch status {
		case models.MessageSent, models.MessageDelivered, models.MessageRead, models.MessageFailed:
		default:
			continue
		}
		if receipt.ID == "" || len(receipt.ID) > 512 {
			continue
		}
		var failure *string
		if status == models.MessageFailed && len(receipt.Errors) > 0 {
			failure = new(fmt.Sprintf("Meta could not deliver this message (code %d).", receipt.Errors[0].Code))
		}
		if _, err := actions.UpdateDelivery(ctx, workspaceID, channels.WhatsAppCloud, receipt.ID, receipt.Reference, status, failure); err != nil {
			return err
		}
	}
	return nil
}

func SMSHook(r *web.Request) *web.Response {
	workspaceID, route, response := nativeHook(r, models.ChannelSMS)
	if response != nil {
		return response
	}
	query := r.URL.Query()
	if !sharedSecret(route.SMS.WebhookSecret, cmp.Or(r.Header.Get("X-Webhook-Token"), query.Get("token"))) {
		return web.Abort(http.StatusForbidden)
	}
	receipt := jobs.SMSReceipt{
		WorkspaceID: workspaceID, ExternalID: cmp.Or(query.Get("MessageId"), query.Get("messageId"), query.Get("message_id")),
	}
	switch strings.ToLower(strings.TrimSpace(cmp.Or(query.Get("Status"), query.Get("status"), query.Get("DeliveryStatus")))) {
	case "delivered", "delivrd", "success":
		receipt.Status = models.MessageDelivered
	case "read":
		receipt.Status = models.MessageRead
	case "failed", "undeliv", "rejected", "expired", "deleted", "unknown":
		receipt.Status = models.MessageFailed
	}
	if receipt.ExternalID != "" && len(receipt.ExternalID) <= 512 && receipt.Status != "" {
		if err := receipt.ApplyOrQueue(tenancy.Without(r)); err != nil {
			return web.Fail(err)
		}
	}
	return web.JSON(map[string]bool{"ok": true})
}

func nativeHook(r *web.Request, channel models.Channel) (uuid.UUID, channels.Route, *web.Response) {
	workspaceID, response := hookWorkspace(r)
	if response != nil {
		return workspaceID, channels.Route{}, response
	}
	route, err := channels.NativeWorkspace(r, workspaceID, channel)
	if err != nil {
		return workspaceID, route, web.Fail(err)
	}
	if route.Provider != channels.WhatsAppCloud && route.Provider != channels.NoriaSMS {
		return workspaceID, route, web.Abort(http.StatusNotFound)
	}
	return workspaceID, route, nil
}

func hookWorkspace(r *web.Request) (uuid.UUID, *web.Response) {
	workspaceID, err := uuid.Parse(r.PathValue("workspace"))
	if err != nil {
		return workspaceID, web.Abort(http.StatusNotFound)
	}
	workspace, err := model.Find[models.Workspace](r, workspaceID)
	if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
		return workspaceID, web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return workspaceID, web.Fail(err)
	}
	return workspaceID, nil
}

func sharedSecret(secret, offered string) bool {
	return secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(offered)) == 1
}

type senderActivity struct {
	LastInboundAt   *time.Time `json:"last_inbound_at"`
	LastOutboundAt  *time.Time `json:"last_outbound_at"`
	LastDeliveredAt *time.Time `json:"last_delivered_message_at"`
}

func whatsappSenderActivity(ctx context.Context, workspaceID, connectionID uuid.UUID, phoneID string) (senderActivity, error) {
	return db.SelectOne[senderActivity](ctx, `SELECT
			max(sent_at) FILTER (WHERE direction = 'inbound') AS last_inbound_at,
			max(sent_at) FILTER (WHERE direction = 'outbound' AND status IN ('sent', 'delivered', 'read')) AS last_outbound_at,
			max(sent_at) FILTER (WHERE direction = 'outbound' AND status IN ('delivered', 'read')) AS last_delivered_at
			FROM messages WHERE workspace_id = ? AND channel_connection_id = ? AND deleted_at IS NULL
            AND provider = ? AND metadata ->> 'whatsapp_phone_number_id' = ?`, workspaceID, connectionID, channels.WhatsAppCloud, phoneID)
}

func WhatsAppSenderHealth(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "connection")
	if err != nil {
		return web.Fail(err)
	}
	connection, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.ChannelConnection, error) {
		return model.Query[models.ChannelConnection]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).WhereEq("channel", models.ChannelWhatsApp).WhereEq("provider", channels.WhatsAppCloud).
			WhereEq("enabled", true).First(ctx)
	})
	if db.IsNotFound(err) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}
	settings := channels.RouteFromConnection(r, connection).WhatsApp
	recent, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (senderActivity, error) {
		return whatsappSenderActivity(ctx, tenant.WorkspaceID, id, settings.PhoneNumberID)
	})
	if err != nil {
		return web.Fail(err)
	}
	resultEvents := []whatsappTemplateEvent{}
	if settings.BusinessAccountID != "" {
		updates, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]whatsappTemplateEvent, error) {
			return db.Select[whatsappTemplateEvent](ctx, `SELECT template_name, template_language, kind, value, reason, reported_at
				FROM whatsapp_template_events WHERE workspace_id = ? AND business_account_id = ?
				ORDER BY reported_at DESC, id DESC LIMIT 20`, tenant.WorkspaceID, settings.BusinessAccountID)
		})
		if err != nil {
			return web.Fail(err)
		}
		resultEvents = updates
	}
	info, err := channels.CheckWhatsAppSender(r, settings)
	result := map[string]any{"activity": recent, "meta_verified": err == nil, "template_events": resultEvents}
	if err == nil {
		result["sender"] = info
		if settings.BusinessAccountID != "" {
			templates, more, err := channels.WhatsAppTemplateStatuses(r, settings)
			if err != nil {
				result["template_error"] = "Meta could not list templates for this sender."
			} else {
				result["templates"] = templates
				result["more_templates"] = more
			}
		}
	} else {
		result["error"] = "Meta could not verify this sender. Check its credentials and phone number ID."
	}
	return web.JSON(result)
}

func WhatsAppTemplates(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	route, err := channels.Workspace(r, tenant.WorkspaceID, models.ChannelWhatsApp)
	if err != nil {
		return web.Fail(err)
	}
	if route.Provider != channels.WhatsAppCloud || route.WhatsApp.BusinessAccountID == "" {
		return web.JSON(map[string]any{"templates": []channels.ApprovedTemplate{}, "next": "", "configured": false})
	}
	cursor := r.URL.Query().Get("after")
	if len(cursor) > 512 {
		return web.Abort(http.StatusBadRequest)
	}
	templates, next, err := channels.ApprovedWhatsAppTemplates(r, route.WhatsApp, cursor)
	if err != nil {
		return web.Fail(web.Errorf(http.StatusBadGateway, "%s", err.Error()))
	}
	return web.JSON(map[string]any{"templates": templates, "next": next, "configured": true})
}

func WhatsAppAttachment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	messageID, err := uuid.Parse(r.PathValue("message"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}
	message, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", messageID).
			WhereEq("provider", channels.WhatsAppCloud).WhereEq("direction", "inbound").
			Scope(models.LiveMessages).When(!tenant.Partners, models.WithoutPartnerOnlyMessages).First(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	mediaID, _ := message.Metadata.V["whatsapp_media_id"].(string)
	sender, _ := message.Metadata.V["whatsapp_phone_number_id"].(string)
	route, err := channels.NativeWorkspace(r, tenant.WorkspaceID, models.ChannelWhatsApp)
	if err != nil {
		return web.Fail(err)
	}
	if route.WhatsApp.PhoneNumberID != sender {
		connections, err := channels.Connections(r, tenant.WorkspaceID, models.ChannelWhatsApp)
		if err != nil {
			return web.Fail(err)
		}
		for _, connection := range connections {
			if connection.Enabled && connection.Sender == sender {
				route = channels.RouteFromConnection(r, connection)
				break
			}
		}
	}
	if mediaID == "" || sender == "" || route.WhatsApp.PhoneNumberID != sender || route.Provider != channels.WhatsAppCloud {
		return web.Abort(http.StatusNotFound)
	}
	body, mime, err := channels.DownloadWhatsAppMedia(r, route.WhatsApp, mediaID)
	if err != nil {
		return web.Fail(web.Errorf(http.StatusBadGateway, "%s", err.Error()))
	}
	name, _ := message.Metadata.V["whatsapp_media_name"].(string)
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "." || name == "/" || name == "" {
		extension := map[string]string{"audio/ogg": ".ogg", "image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "video/mp4": ".mp4", "application/pdf": ".pdf"}[mime]
		name = "whatsapp-attachment" + cmp.Or(extension, ".bin")
	}
	return web.StreamDownload(name, func(w io.Writer) error {
		_, err := w.Write(body)
		return err
	}).WithHeader("Content-Type", "application/octet-stream").WithHeader("X-Content-Type-Options", "nosniff").WithHeader("Cache-Control", "private, no-store")
}
