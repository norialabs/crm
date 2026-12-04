package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/httpclient"
	"go.laravel.com/notification"
	"go.laravel.com/web"

	"app/reach"
	"app/services"
)

type Notifiable interface {
	TelegramRoute() string
}

var Channel = notification.NewChannel("telegram", Notifiable.TelegramRoute, send)

func send(ctx context.Context, chat string, message Message) error {
	return reach.Deliver(ctx, outgoing(ctx, chat, message))
}

func (m Message) Validate() error {
	if utf8.RuneCountInString(m.HTML()) > MaxLength {
		return errors.New("a Telegram message holds at most 4,096 characters")
	}

	return nil
}

func SendNow(ctx context.Context, chat string, message Message) error {
	if !reach.Configured(ctx) {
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

	url := strings.TrimRight(settings.APIURL, "/") + "/bot" + settings.BotToken + "/sendMessage"

	response, err := httpclient.JSON(payload).Timeout(10*time.Second).Post(ctx, url)
	if err != nil {
		return badGateway("Telegram could not be reached")
	}

	if response.Successful() {
		return nil
	}

	reason := fmt.Sprintf("status %d %s", response.Status, http.StatusText(response.Status))
	if body, err := response.JSON[map[string]any](); err == nil {
		if description, ok := body["description"].(string); ok {
			reason = description
		}
	}

	return badGateway("Telegram refused the message: " + reason)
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
