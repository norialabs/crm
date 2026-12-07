package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/httpclient"
	"go.laravel.com/notification"
	"go.laravel.com/queue"
	"go.laravel.com/web"

	"app/reach"
	"app/services"
)

type Notifiable interface {
	TelegramRoute() string
}

var Channel = notification.NewChannel("telegram", Notifiable.TelegramRoute, send)

func send(ctx context.Context, chat string, message Message) error {
	if token := services.From(ctx).Telegram.WorkspaceToken; token != "" {
		return deliverBot(ctx, token, chat, message)
	}
	if settings := services.From(ctx); settings.Telegram.Provider != "reach" && (!reach.Configured(ctx) || !settings.Messaging.ReachFallback) {
		return DeliverDirect(ctx, chat, message)
	}
	return reach.Deliver(ctx, outgoing(ctx, chat, message))
}

func (m Message) Validate() error {
	if utf8.RuneCountInString(m.HTML()) > MaxLength {
		return errors.New("a Telegram message holds at most 4,096 characters")
	}

	return nil
}

func SendNow(ctx context.Context, chat string, message Message) error {
	if token := services.From(ctx).Telegram.WorkspaceToken; token != "" {
		return deliverBot(ctx, token, chat, message)
	}
	if settings := services.From(ctx); !reach.Configured(ctx) || (settings.Telegram.Provider != "reach" && !settings.Messaging.ReachFallback) {
		return DeliverDirect(ctx, chat, message)
	}

	if _, err := reach.Send(ctx, outgoing(ctx, chat, message)); err != nil {
		return badGateway(err.Error())
	}

	return nil
}

func DeliverDirect(ctx context.Context, chat string, message Message) error {
	settings := services.From(ctx).Telegram

	if settings.BotToken == "" {
		slog.InfoContext(ctx, "Telegram is not configured, so the message was logged", "chat", chat, "text", message.HTML())

		return nil
	}
	return deliverBot(ctx, settings.BotToken, chat, message)
}

func deliverBot(ctx context.Context, token, chat string, message Message) error {
	payload := map[string]any{
		"chat_id":              chat,
		"text":                 message.HTML(),
		"parse_mode":           "HTML",
		"link_preview_options": map[string]any{"is_disabled": true},
	}
	if keyboard := message.Keyboard(); keyboard != nil {
		payload["reply_markup"] = keyboard
	}
	if message.Thread > 0 {
		payload["message_thread_id"] = message.Thread
	}

	_, err := botRequest(ctx, token, "sendMessage", payload)
	return err
}

func botRequest(ctx context.Context, token, method string, payload any) (json.RawMessage, error) {
	base := strings.TrimRight(services.From(ctx).Telegram.APIURL, "/")
	response, err := botClient(token, 10*time.Second).JSON(payload).Post(ctx, base+"/bot-redacted/"+method)
	if err != nil {
		return nil, badGateway("Telegram could not be reached")
	}

	var body struct {
		OK          bool            `json:"ok"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
	}
	decoded := json.Unmarshal([]byte(response.Text()), &body)
	if response.Successful() && decoded == nil && body.OK {
		return body.Result, nil
	}
	reason := fmt.Sprintf("status %d %s", response.Status, http.StatusText(response.Status))
	if body.Description != "" {
		reason = strings.ReplaceAll(body.Description, token, "[redacted]")
	}
	return nil, badGateway("Telegram refused the message: " + reason)
}

func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func botClient(token string, timeout time.Duration) *httpclient.Client {
	return httpclient.Timeout(timeout).CheckRedirect(refuseRedirect).Transport(botTransport{token: token})
}

type botTransport struct{ token string }

func (transport botTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	// The framework logs and traces the URL. Add the credential only at the transport boundary.
	sent := request.Clone(request.Context())
	sent.URL.Path = strings.Replace(sent.URL.Path, "/bot-redacted/", "/bot"+transport.token+"/", 1)
	sent.URL.RawPath = ""
	response, err := http.DefaultTransport.RoundTrip(sent)
	if response != nil {
		response.Request = request
	}
	return response, err
}

func Queue(ctx context.Context, chat string, message Message) error {
	config := services.From(ctx)
	settings := config.Telegram
	if !config.DirectTelegramAssistant() && (settings.Provider == "reach" || config.Messaging.ReachFallback) {
		return reach.Queue(ctx, outgoing(ctx, chat, message))
	}
	botID, _, _ := strings.Cut(settings.AssistantToken, ":")
	if botID == "" {
		return errors.New("the direct Telegram assistant bot is not configured")
	}
	sealed, err := crypt.Encrypt(ctx, queuedMessage{BotID: botID, Chat: chat, Message: message})
	if err != nil {
		return err
	}
	_, err = queue.Dispatch(ctx, Outbox{Sealed: sealed})
	return err
}

type queuedMessage struct {
	BotID   string  `json:"bot_id"`
	Chat    string  `json:"chat"`
	Message Message `json:"message"`
}

type Outbox struct {
	Sealed string `json:"sealed"`
}

func (Outbox) JobName() string { return "telegram.outbox" }

func (j Outbox) Handle(ctx context.Context) error {
	message, err := crypt.Decrypt[queuedMessage](ctx, j.Sealed)
	if err != nil {
		return queue.Fail(err)
	}
	token := services.From(ctx).Telegram.AssistantToken
	botID, _, _ := strings.Cut(token, ":")
	if botID != message.BotID {
		return queue.Fail(errors.New("the queued Telegram message belongs to another bot"))
	}
	if err := deliverBot(ctx, token, message.Chat, message.Message); err != nil {
		// Telegram has no send idempotency key. A failed request can have delivered the message.
		return queue.Fail(err)
	}
	return nil
}

var telegramFilePath = regexp.MustCompile(`^[A-Za-z0-9_-]+(?:/[A-Za-z0-9_-]+)*/[A-Za-z0-9_.-]+$`)

func DownloadVoice(ctx context.Context, fileID string) ([]byte, string, error) {
	settings := services.From(ctx).Telegram
	if settings.AssistantToken == "" {
		return nil, "", errors.New("the direct Telegram assistant bot is not configured")
	}
	result, err := botRequest(ctx, settings.AssistantToken, "getFile", map[string]string{"file_id": fileID})
	if err != nil {
		return nil, "", err
	}
	var file struct {
		Path string `json:"file_path"`
		Size int64  `json:"file_size"`
	}
	const limit = 20 << 20
	if err := json.Unmarshal(result, &file); err != nil || !telegramFilePath.MatchString(file.Path) || path.Clean(file.Path) != file.Path || file.Size > limit {
		return nil, "", errors.New("Telegram returned an invalid voice file or one larger than 20 MB")
	}
	format := map[string]string{".oga": "ogg", ".ogg": "ogg", ".mp3": "mp3", ".m4a": "m4a", ".wav": "wav", ".webm": "webm"}[strings.ToLower(path.Ext(file.Path))]
	if format == "" {
		return nil, "", errors.New("Telegram returned an unsupported voice file format")
	}
	address := strings.TrimRight(settings.APIURL, "/") + "/file/bot-redacted/" + file.Path
	response, err := botClient(settings.AssistantToken, 30*time.Second).Stream(ctx, http.MethodGet, address)
	if err != nil {
		return nil, "", errors.New("Telegram voice file could not be downloaded")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("Telegram returned %d for the voice file", response.StatusCode)
	}
	audio, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(audio) == 0 || len(audio) > limit {
		return nil, "", errors.New("Telegram voice file was unreadable, empty or larger than 20 MB")
	}
	return audio, format, nil
}

const AssistantWebhookPath = "/hooks/telegram/assistant"

var webhookSecret = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

func ConfigureWebhook(ctx context.Context, set bool) (string, error) {
	settings := services.From(ctx).Telegram
	if settings.AssistantToken == "" {
		return "", errors.New("TELEGRAM_ASSISTANT_BOT_TOKEN is required")
	}
	expectedURL := ""
	if set {
		if settings.Provider != "direct" || !webhookSecret.MatchString(settings.WebhookSecret) {
			return "", errors.New("configure TELEGRAM_PROVIDER=direct and a valid TELEGRAM_WEBHOOK_SECRET first")
		}
		base, err := url.Parse(config.From(ctx).App.URL)
		if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
			return "", errors.New("APP_URL must be HTTPS to register a Telegram webhook")
		}
		expectedURL = strings.TrimRight(base.String(), "/") + AssistantWebhookPath
		_, err = botRequest(ctx, settings.AssistantToken, "setWebhook", map[string]any{
			"url": expectedURL, "secret_token": settings.WebhookSecret, "allowed_updates": []string{"message"},
		})
		if err != nil {
			return "", err
		}
	}
	result, err := botRequest(ctx, settings.AssistantToken, "getWebhookInfo", map[string]any{})
	if err != nil {
		return "", err
	}
	var info struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(result, &info); err != nil {
		return "", errors.New("Telegram returned invalid webhook information")
	}
	if set && info.URL != expectedURL {
		return "", errors.New("Telegram reported a different webhook URL after registration")
	}
	return info.URL, nil
}

func ReportFailure(ctx context.Context, err error) {
	settings := services.From(ctx).Telegram
	chat := settings.OpsChat
	if chat == "" {
		return
	}

	chain := causes(err)
	summary := "Unknown failure"
	if len(chain) > 0 {
		summary = chain[0]
	}

	if !shouldAlert(date.Now(ctx), summary) {
		return
	}

	app := config.From(ctx).App
	message := Titled("🚨", app.Name+" failed").InTopic(settings.OpsTopic).
		Field("Environment", strings.ToLower(string(app.Env))).
		Field("Status", strconv.Itoa(web.StatusOf(err)))

	if r, ok := ctx.(*web.Request); ok {
		message = message.Field("Path", r.URL.Path)
	}

	detail := []rune(strings.Join(chain, "\n caused by: "))
	message = message.Preformatted(string(detail[:min(len(detail), 1500)]))

	laravel.Background(ctx, func(ctx context.Context) error {
		if err := DeliverDirect(ctx, chat, message); err != nil {
			slog.WarnContext(ctx, "The failure alert did not reach Telegram", "failure", err)
		}

		return nil
	})
}

func outgoing(ctx context.Context, chat string, message Message) reach.Outgoing {
	buttons := make([]reach.Button, 0, len(message.Buttons))
	for _, button := range message.LinkButtons() {
		buttons = append(buttons, reach.Button{Text: button.Label, URL: button.URL})
	}

	return reach.Telegram(ctx, chat, message.Key, message.HTML(), buttons, message.Thread)
}

func badGateway(message string) error {
	return &web.Error{Status: http.StatusBadGateway, Message: message, Err: errors.New(message)}
}

func causes(err error) []string {
	var messages []string
	for ; err != nil; err = errors.Unwrap(err) {
		messages = append(messages, err.Error())
	}

	chain := make([]string, len(messages))
	for i, message := range messages {
		if i+1 < len(messages) {
			message = strings.TrimSuffix(message, ": "+messages[i+1])
		}
		chain[i] = message
	}

	return chain
}

const (
	alertCooldown   = 5 * time.Minute
	alertsPerMinute = 20
)

var alerts = struct {
	sync.Mutex
	lastSent map[string]time.Time
	recent   []time.Time
}{lastSent: map[string]time.Time{}}

func shouldAlert(now time.Time, key string) bool {
	alerts.Lock()
	defer alerts.Unlock()

	recent := alerts.recent[:0]
	for _, sent := range alerts.recent {
		if now.Sub(sent) < time.Minute {
			recent = append(recent, sent)
		}
	}
	alerts.recent = recent

	for sentKey, sent := range alerts.lastSent {
		if now.Sub(sent) >= alertCooldown {
			delete(alerts.lastSent, sentKey)
		}
	}

	if _, sent := alerts.lastSent[key]; sent || len(alerts.recent) >= alertsPerMinute {
		return false
	}

	alerts.recent = append(alerts.recent, now)
	alerts.lastSent[key] = now

	return true
}
