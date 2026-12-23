package channels

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/crypt"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/models"
	"app/reach"
	"app/services"
	"app/tenancy"
)

const (
	SES            = "ses"
	NoriaSMS       = "noriasms"
	AfricasTalking = "africas_talking"
	Twilio         = "twilio"
	WhatsAppCloud  = "whatsapp_cloud"
	Telegram       = "telegram"
	Reach          = "reach"
)

func DefaultProvider(channel models.Channel) string {
	switch channel {
	case models.ChannelEmail:
		return SES
	case models.ChannelSMS:
		return NoriaSMS
	case models.ChannelWhatsApp:
		return WhatsAppCloud
	case models.ChannelTelegram:
		return Telegram
	}
	return ""
}

func ProvidersFor(channel models.Channel) []string {
	switch channel {
	case models.ChannelEmail:
		return []string{SES, Reach}
	case models.ChannelSMS:
		return []string{NoriaSMS, AfricasTalking, Twilio, Reach}
	case models.ChannelWhatsApp:
		return []string{WhatsAppCloud, Reach}
	case models.ChannelTelegram:
		return []string{Telegram, Reach}
	}
	return nil
}

type Message struct {
	Channel     string
	To          string
	Key         string
	Text        string
	Reference   string
	Template    *Template
	Interactive *WhatsAppInteractive
}

type Template struct {
	Name       string
	Language   string
	Parameters []string
}

type Route struct {
	Provider     string
	ConnectionID *uuid.UUID
	SMS          services.SMS
	WhatsApp     services.WhatsApp
}

func AllConnections(ctx context.Context, workspaceID uuid.UUID) ([]models.ChannelConnection, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]models.ChannelConnection, error) {
		return model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", workspaceID).
			OrderBy("channel").
			OrderByDesc("is_default").
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
	})
}

func Connections(ctx context.Context, workspaceID uuid.UUID, channel models.Channel) ([]models.ChannelConnection, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]models.ChannelConnection, error) {
		return model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("channel", channel).
			OrderByDesc("is_default").
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
	})
}

func Connection(ctx context.Context, workspaceID uuid.UUID, channel models.Channel) (models.ChannelConnection, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.ChannelConnection, error) {
		return model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("channel", channel).
			OrderByDesc("is_default").
			OrderBy("created_at").
			OrderBy("id").
			First(ctx)
	})
}

func RouteFromConnection(ctx context.Context, connection models.ChannelConnection) Route {
	if !connection.Enabled {
		return Route{Provider: "disabled"}
	}
	settings := services.From(ctx).Messaging
	provider := cmp.Or(connection.Provider, DefaultProvider(connection.Channel))
	secrets := connection.Credentials.Value
	id := connection.ID
	switch connection.Channel {
	case models.ChannelEmail:
		if provider == SES && connection.Sender != "" {
			return Route{Provider: SES, ConnectionID: &id}
		}
	case models.ChannelSMS:
		if provider == NoriaSMS {
			settings.SMS = services.SMS{
				BaseURL:      cmp.Or(stringConfig(connection.Config.V, "base_url"), settings.SMS.BaseURL),
				AllowedHosts: settings.SMS.AllowedHosts,
				SenderID:     connection.Sender,
				APIKey:       secrets["api_key"], ClientID: secrets["client_id"], AccessKey: secrets["access_key"], WebhookSecret: secrets["webhook_secret"],
			}
			route := nativeRoute(settings, models.ChannelSMS)
			route.ConnectionID = &id
			return route
		}
	case models.ChannelWhatsApp:
		if provider == WhatsAppCloud {
			settings.WhatsApp = services.WhatsApp{
				Version:       cmp.Or(stringConfig(connection.Config.V, "graph_version"), settings.WhatsApp.Version),
				PhoneNumberID: connection.Sender, Token: secrets["token"],
				AppSecret: secrets["app_secret"], VerifyToken: secrets["verify_token"],
				BusinessAccountID: cmp.Or(stringConfig(connection.Config.V, "business_account_id"), secrets["business_account_id"]),
			}
			route := nativeRoute(settings, models.ChannelWhatsApp)
			route.ConnectionID = &id
			return route
		}
	case models.ChannelTelegram:
		if provider == Telegram {
			return Route{Provider: Telegram, ConnectionID: &id}
		}
	}
	return Route{}
}

func stringConfig(values models.JSONObject, key string) string {
	value, _ := values[key].(string)
	return strings.TrimSpace(value)
}

func ConnectionRoute(ctx context.Context, workspaceID uuid.UUID, connectionID *uuid.UUID, channel models.Channel) (Route, error) {
	if connectionID == nil {
		return Workspace(ctx, workspaceID, channel)
	}
	connection, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.ChannelConnection, error) {
		return model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("id", *connectionID).
			WhereEq("channel", channel).
			First(ctx)
	})
	if err != nil {
		return Route{}, err
	}
	if !connection.Enabled {
		return Route{Provider: "disabled"}, nil
	}
	return RouteFromConnection(ctx, connection), nil
}

func Workspace(ctx context.Context, workspaceID uuid.UUID, channel models.Channel) (Route, error) {
	route, err := NativeWorkspace(ctx, workspaceID, channel)
	if err != nil {
		return Route{}, err
	}
	selected := selectRoute(ctx, route)
	if selected.Provider == Reach && services.From(ctx).Messaging.Primary != Reach {
		workspace, err := model.Find[models.Workspace](ctx, workspaceID)
		if err != nil {
			return Route{}, err
		}
		if workspace.ReachSigningSecret == nil {
			return Route{}, nil
		}
	}
	return selected, nil
}

func NativeWorkspace(ctx context.Context, workspaceID uuid.UUID, channel models.Channel) (Route, error) {
	settings := services.From(ctx).Messaging
	rows, err := Connections(ctx, workspaceID, channel)
	if err != nil {
		return Route{}, err
	}
	if len(rows) == 0 {
		if channel == models.ChannelEmail {
			return Route{Provider: SES}, nil
		}
		if settings.WorkspaceID == workspaceID.String() && (channel != models.ChannelWhatsApp || settings.WhatsApp.Number == "") {
			return nativeRoute(settings, channel), nil
		}
		return Route{}, nil
	}
	for _, connection := range rows {
		if !connection.Enabled {
			continue
		}
		if route := RouteFromConnection(ctx, connection); route.Provider != "" && route.Provider != "disabled" {
			return route, nil
		}
	}
	if channel == models.ChannelEmail {
		return Route{Provider: SES}, nil
	}
	return Route{Provider: "disabled"}, nil
}

func destinationPhone(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw != "" && raw[0] >= '1' && raw[0] <= '9' {
		raw = "+" + raw
	}
	return models.NormalizePhone(raw)
}

func Platform(ctx context.Context, channel models.Channel) Route {
	return selectRoute(ctx, nativeRoute(services.From(ctx).Messaging, channel))
}

func AssistantWhatsAppNumber(ctx context.Context) string {
	settings := services.From(ctx)
	if Platform(ctx, models.ChannelWhatsApp).Provider == WhatsAppCloud {
		whatsapp := settings.Messaging.WhatsApp
		if whatsapp.AppSecret != "" && whatsapp.VerifyToken != "" {
			return whatsapp.Number
		}
		return ""
	}
	if settings.Messaging.Primary == Reach || settings.Messaging.ReachFallback {
		return settings.Reach.WhatsAppNumber
	}
	return ""
}

func WhatsAppAlert(ctx context.Context) Template {
	settings := services.From(ctx)
	switch Platform(ctx, models.ChannelWhatsApp).Provider {
	case WhatsAppCloud:
		return Template{Name: settings.Messaging.WhatsApp.AlertTemplate, Language: settings.Messaging.WhatsApp.AlertLanguage}
	case Reach:
		return Template{Name: settings.Reach.AlertTemplate, Language: settings.Reach.AlertLanguage}
	}
	return Template{}
}

func nativeRoute(settings services.Messaging, channel models.Channel) Route {
	switch channel {
	case models.ChannelSMS:
		if settings.SMS.SenderID != "" && settings.SMS.APIKey != "" && settings.SMS.ClientID != "" {
			return Route{Provider: NoriaSMS, SMS: settings.SMS}
		}
	case models.ChannelWhatsApp:
		if settings.WhatsApp.PhoneNumberID != "" && settings.WhatsApp.Token != "" {
			return Route{Provider: WhatsAppCloud, WhatsApp: settings.WhatsApp}
		}
	}
	return Route{}
}

func selectRoute(ctx context.Context, direct Route) Route {
	config := services.From(ctx).Messaging
	if direct.Provider == "disabled" {
		return Route{}
	}
	if config.Primary == Reach {
		return Route{Provider: Reach}
	}
	if direct.Provider != "" {
		return direct
	}
	if reach.Configured(ctx) && config.ReachFallback {
		return Route{Provider: Reach}
	}
	return direct
}

func (r Route) Send(ctx context.Context, message Message) (string, error) {
	switch r.Provider {
	case NoriaSMS, WhatsAppCloud:
		return r.sendNative(ctx, message)
	case Reach:
		outgoing, err := reachMessage(ctx, message)
		if err != nil {
			return "", err
		}
		accepted, err := reach.Send(ctx, outgoing)
		return accepted.ID, err
	default:
		return "", errors.New("No delivery provider is configured for this channel.")
	}
}

func (r Route) sendNative(ctx context.Context, message Message) (string, error) {
	if message.Key == "" {
		return "", errors.New("a send key is required for native messaging")
	}
	// Neither provider deduplicates retries. Reserve the key before contacting it.
	sum := sha256.Sum256([]byte(message.Key))
	key := "channels:send:" + hex.EncodeToString(sum[:])
	const lifetime = 7 * 24 * time.Hour
	type delivery struct {
		Provider string `json:"provider"`
		ID       string `json:"id"`
	}
	fresh, err := cache.Add(ctx, key, delivery{Provider: r.Provider}, lifetime)
	if err != nil {
		return "", err
	}
	if !fresh {
		result, _, err := cache.Get[delivery](ctx, key)
		if err != nil {
			return "", err
		}
		if result.Provider == r.Provider && result.ID != "" {
			return result.ID, nil
		}
		return "", errors.New("This send was already attempted and delivery could not be confirmed.")
	}
	var id string
	if r.Provider == NoriaSMS {
		id, err = sendNoriaSMS(ctx, r.SMS, message)
	} else {
		id, err = sendWhatsApp(ctx, r.WhatsApp, message)
	}
	if err == nil {
		_ = cache.Put(ctx, key, delivery{Provider: r.Provider, ID: id}, lifetime)
	}
	return id, err
}

func Queue(ctx context.Context, message Message) error {
	return Platform(ctx, models.Channel(message.Channel)).Queue(ctx, message)
}

func (r Route) Queue(ctx context.Context, message Message) error {
	switch r.Provider {
	case Reach:
		outgoing, err := reachMessage(ctx, message)
		if err != nil {
			return err
		}
		return reach.Queue(ctx, outgoing)
	case NoriaSMS, WhatsAppCloud:
		sealed, err := crypt.Encrypt(ctx, message)
		if err != nil {
			return err
		}
		_, err = queue.Dispatch(ctx, Outbox{Provider: r.Provider, Sealed: sealed})
		return err
	default:
		return errors.New("No delivery provider is configured for this channel.")
	}
}

type Outbox struct {
	Provider string `json:"provider"`
	Sealed   string `json:"sealed"`
}

func (Outbox) JobName() string { return "channels.outbox" }

func (j Outbox) Handle(ctx context.Context) error {
	message, err := crypt.Decrypt[Message](ctx, j.Sealed)
	if err != nil {
		return queue.Fail(err)
	}
	route := nativeRoute(services.From(ctx).Messaging, models.Channel(message.Channel))
	if route.Provider != j.Provider {
		return queue.Fail(errors.New("the queued message's provider is unavailable"))
	}
	if _, err := route.Send(ctx, message); err != nil {
		return queue.Fail(err)
	}
	return nil
}

func reachMessage(ctx context.Context, message Message) (reach.Outgoing, error) {
	var outgoing reach.Outgoing
	switch {
	case message.Channel == "sms":
		outgoing = reach.SMS(ctx, message.To, message.Text, message.Key)
	case message.Channel == "whatsapp" && message.Template != nil:
		template := message.Template
		outgoing = reach.WhatsAppTemplate(ctx, message.To, template.Name, cmp.Or(template.Language, "en"), template.Parameters, message.Key)
	case message.Channel == "whatsapp":
		outgoing = reach.WhatsAppText(ctx, message.To, message.Text, message.Key)
	default:
		return reach.Outgoing{}, errors.New("unsupported messaging channel")
	}
	if message.Reference != "" {
		outgoing = outgoing.Reference(message.Reference)
	}
	return outgoing, nil
}
