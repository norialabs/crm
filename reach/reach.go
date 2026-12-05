package reach

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/httpclient"
	"go.laravel.com/mail"
	"go.laravel.com/queue"
	"go.laravel.com/task"

	"app/services"
)

const inProgressWait = 2 * time.Second

type Channel string

const (
	ChannelEmail    Channel = "email"
	ChannelSMS      Channel = "sms"
	ChannelTelegram Channel = "telegram"
	ChannelWhatsApp Channel = "whatsapp"
)

func (c Channel) sender(config services.Reach) string {
	var sender string
	switch c {
	case ChannelEmail:
		sender = config.EmailSender
	case ChannelSMS:
		sender = config.SMSSender
	case ChannelTelegram:
		sender = config.TelegramSender
	case ChannelWhatsApp:
		sender = config.WhatsAppSender
	}

	return strings.TrimSpace(sender)
}

type Outgoing struct {
	Channel Channel        `json:"channel"`
	Key     string         `json:"key"`
	Body    map[string]any `json:"body"`
}

type Button struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

func newOutgoing(ctx context.Context, channel Channel, key, to string) Outgoing {
	config := services.From(ctx).Reach
	body := map[string]any{"channel": string(channel), "to": to}
	if sender := channel.sender(config); sender != "" {
		body["sender_id"] = sender
	}

	return Outgoing{
		Channel: channel,
		Key:     fmt.Sprintf("%s:%s:%s", config.KeyPrefix, channel, key),
		Body:    body,
	}
}

func (o Outgoing) set(field string, value any) Outgoing {
	o.Body = maps.Clone(o.Body)
	o.Body[field] = value

	return o
}

func (o Outgoing) Sensitive() Outgoing {
	return o.set("sensitive", true)
}

func (o Outgoing) Reference(reference string) Outgoing {
	return o.set("reference", reference)
}

func SMS(ctx context.Context, to, text, key string) Outgoing {
	return newOutgoing(ctx, ChannelSMS, key, to).set("text", text)
}

func Telegram(ctx context.Context, chat, key, html string, buttons []Button, thread int64) Outgoing {
	if key == "" {
		key = uuid.NewV7().String()
	}

	outgoing := newOutgoing(ctx, ChannelTelegram, key, chat).
		set("text", html).
		set("parse_mode", "HTML").
		set("disable_link_preview", true)
	if thread > 0 {
		outgoing = outgoing.set("thread_id", thread)
	}

	if len(buttons) == 0 {
		return outgoing
	}

	return outgoing.set("buttons", buttons)
}

func WhatsAppText(ctx context.Context, to, text, key string) Outgoing {
	return newOutgoing(ctx, ChannelWhatsApp, key, to).set("text", text)
}

func WhatsAppTemplate(ctx context.Context, to, template, language string, parameters []string, key string) Outgoing {
	definition := map[string]any{"name": template, "language": map[string]any{"code": language}}
	if len(parameters) > 0 {
		values := make([]any, 0, len(parameters))
		for _, text := range parameters {
			values = append(values, map[string]any{"type": "text", "text": text})
		}
		definition["components"] = []any{map[string]any{"type": "body", "parameters": values}}
	}

	return newOutgoing(ctx, ChannelWhatsApp, key, to).set("template", definition)
}

func DownloadWhatsAppAudio(ctx context.Context, senderID, mediaID string) ([]byte, string, error) {
	config := services.From(ctx).Reach
	if config.Key == "" || len(mediaID) > 64 || mediaID == "" ||
		strings.ContainsFunc(mediaID, func(r rune) bool { return r < '0' || r > '9' }) {
		return nil, "", errors.New("The voice note could not be found.")
	}
	senderID = cmp.Or(senderID, config.WhatsAppSender)
	query := url.Values{"sender_id": {senderID}}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	response, err := httpclient.Token(config.Key).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }).
		Stream(ctx, http.MethodGet, strings.TrimRight(config.URL, "/")+"/v1/whatsapp/media/"+mediaID+"?"+query.Encode())
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("Reach returned %d for the voice note", response.StatusCode)
	}
	mime, _, _ := strings.Cut(response.Header.Get("Content-Type"), ";")
	format := map[string]string{
		"audio/ogg": "ogg", "application/ogg": "ogg", "audio/mpeg": "mp3", "audio/mp4": "m4a",
		"audio/aac": "aac", "audio/wav": "wav", "audio/flac": "flac", "audio/webm": "webm",
	}[mime]
	if format == "" {
		return nil, "", errors.New("This voice note has an unsupported audio format.")
	}
	const limit = 20 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) == 0 || len(body) > limit {
		return nil, "", errors.New("This voice note is empty or exceeds 20 MB.")
	}
	return body, format, nil
}

func Emails(ctx context.Context, email *mail.Email) ([]Outgoing, error) {
	attachments := make([]any, 0, len(email.Attachments))
	for _, attachment := range email.Attachments {
		content, err := attachment.Read(ctx)
		if err != nil {
			return nil, err
		}

		file := map[string]any{
			"filename":     attachment.Name(),
			"content_type": attachment.ContentType(),
			"content":      base64.StdEncoding.EncodeToString(content),
		}
		if id := attachment.ContentID(); id != "" {
			file["content_id"] = id
		}
		attachments = append(attachments, file)
	}

	headers := map[string]any{}
	for name, value := range email.Headers {
		if allowedHeader(name) {
			headers[name] = value
		}
	}

	recipients := append(append(append([]mail.Address(nil), email.To...), email.CC...), email.BCC...)
	outgoing := make([]Outgoing, 0, len(recipients))

	for index, recipient := range recipients {
		message := newOutgoing(ctx, ChannelEmail, fmt.Sprintf("%s:%d", email.ID, index), strings.ToLower(recipient.Email)).
			set("subject", email.Subject).
			set("from", strings.ToLower(email.From.Email))

		if email.From.Name != "" {
			message = message.set("from_name", email.From.Name)
		}
		if len(email.ReplyTo) > 0 {
			message = message.set("reply_to", strings.ToLower(email.ReplyTo[0].Email))
		}
		if email.Text != "" {
			message = message.set("text", email.Text)
		}
		if email.HTML != "" {
			message = message.set("html", email.HTML)
		}
		if len(headers) > 0 {
			message = message.set("headers", headers)
		}
		if len(attachments) > 0 {
			message = message.set("attachments", attachments)
		}

		outgoing = append(outgoing, message)
	}

	return outgoing, nil
}

func (o Outgoing) isSensitive() bool {
	sensitive, _ := o.Body["sensitive"].(bool)

	return sensitive
}

func (o Outgoing) recipient() string {
	to, _ := o.Body["to"].(string)

	return to
}

func allowedHeader(name string) bool {
	name = strings.ToLower(name)

	return name == "list-unsubscribe" || name == "list-unsubscribe-post" || strings.HasPrefix(name, "x-")
}

type Accepted struct {
	ID       string
	Status   string
	Replayed bool
}

type Refused struct {
	Status  int
	Code    string
	Message string
}

func (r *Refused) Error() string {
	return fmt.Sprintf("Reach refused the message (%d %s): %s", r.Status, r.Code, r.Message)
}

func (r *Refused) Permanent() bool {
	return httpclient.PermanentStatus(r.Status)
}

type Unavailable struct {
	Reason     string
	RetryAfter *time.Duration
}

func (u *Unavailable) Error() string {
	return "Reach is unavailable: " + u.Reason
}

func Configured(ctx context.Context) bool {
	return services.From(ctx).Reach.Key != ""
}

func Send(ctx context.Context, outgoing Outgoing) (Accepted, error) {
	config := services.From(ctx).Reach
	if config.Key == "" {
		return Accepted{}, &Refused{Code: "not_configured", Message: "REACH_KEY is not set"}
	}

	started := date.Now(ctx)
	attempts := max(config.Attempts, 1)

	for number := 1; ; number++ {
		accepted, err := post(ctx, config, outgoing)
		if err == nil {
			return accepted, nil
		}

		unavailable, ok := errors.AsType[*Unavailable](err)
		if !ok || number >= attempts {
			return Accepted{}, err
		}

		wait := 250 * time.Millisecond << (number - 1)
		if unavailable.RetryAfter != nil {
			wait = *unavailable.RetryAfter
		}
		if date.Now(ctx).Sub(started)+wait > config.RetryWindow {
			return Accepted{}, err
		}

		slog.WarnContext(ctx, "Retrying the Reach request", "channel", outgoing.Channel, "attempt", number, "failure", err)
		if err := task.Sleep(ctx, wait); err != nil {
			return Accepted{}, err
		}
	}
}

func post(ctx context.Context, config services.Reach, outgoing Outgoing) (Accepted, error) {
	response, err := httpclient.Token(config.Key).
		Header("Idempotency-Key", outgoing.Key).
		AcceptJSON().
		JSON(outgoing.Body).
		Timeout(config.Timeout).
		Post(ctx, strings.TrimRight(config.URL, "/")+"/v1/messages")
	if err != nil {
		reason := "it could not be reached"
		if connection, ok := errors.AsType[*httpclient.ConnectionError](err); ok && connection.Timeout() {
			reason = "the request timed out"
		}

		return Accepted{}, &Unavailable{Reason: reason}
	}

	body, _ := response.JSON[map[string]any]()

	if response.Successful() {
		id, _ := body["id"].(string)
		status, _ := body["status"].(string)
		replayed, _ := body["replayed"].(bool)

		return Accepted{ID: id, Status: status, Replayed: replayed}, nil
	}

	failure, _ := body["error"].(map[string]any)
	code, ok := failure["code"].(string)
	if !ok {
		code = "error"
	}
	message, ok := failure["message"].(string)
	if !ok {
		message = fmt.Sprintf("status %d", response.Status)
	}
	wait := retryAfter(response)

	switch {
	case response.Status == http.StatusConflict && code == "request_in_progress":
		if wait == nil {
			wait = new(inProgressWait)
		}

		return Accepted{}, &Unavailable{Reason: message, RetryAfter: wait}
	case response.Status == http.StatusRequestTimeout, response.Status == http.StatusTooEarly,
		response.Status == http.StatusTooManyRequests, response.Status >= 500 && response.Status <= 599:
		return Accepted{}, &Unavailable{Reason: message, RetryAfter: wait}
	}

	return Accepted{}, &Refused{Status: response.Status, Code: code, Message: message}
}

func retryAfter(response *httpclient.Response) *time.Duration {
	seconds, err := strconv.ParseUint(strings.TrimSpace(response.Header.Get("Retry-After")), 10, 64)
	if err != nil {
		return nil
	}

	return new(time.Duration(seconds) * time.Second)
}

func Deliver(ctx context.Context, outgoing Outgoing) error {
	if !Configured(ctx) {
		logUnsent(ctx, outgoing)

		return nil
	}

	_, err := Send(ctx, outgoing)
	if unavailable, ok := errors.AsType[*Unavailable](err); ok {
		return hold(ctx, outgoing, unavailable)
	}

	return err
}

func Queue(ctx context.Context, outgoing Outgoing) error {
	if !Configured(ctx) {
		logUnsent(ctx, outgoing)

		return nil
	}

	sealed, err := crypt.Encrypt(ctx, outgoing)
	if err != nil {
		return err
	}

	_, err = queue.Dispatch(ctx, Outbox{Sealed: sealed})

	return err
}

func hold(ctx context.Context, outgoing Outgoing, failure *Unavailable) error {
	slog.WarnContext(ctx, "Reach is unavailable, so the message waits in the outbox", "channel", outgoing.Channel, "failure", failure)

	delay := 30 * time.Second
	if failure.RetryAfter != nil {
		delay = *failure.RetryAfter
	}

	sealed, err := crypt.Encrypt(ctx, outgoing)
	if err != nil {
		return err
	}

	_, err = queue.Delay(delay).Dispatch(ctx, Outbox{Sealed: sealed})

	return err
}

func logUnsent(ctx context.Context, outgoing Outgoing) {
	if outgoing.isSensitive() {
		slog.InfoContext(ctx, "Reach is not configured, so the sensitive message was not sent", "channel", outgoing.Channel, "to", outgoing.recipient())

		return
	}

	slog.InfoContext(ctx, "Reach is not configured, so the message was logged", "channel", outgoing.Channel, "to", outgoing.recipient(), "body", outgoing.Body)
}

type Outbox struct {
	Sealed string `json:"sealed"`
}

func (Outbox) JobName() string { return "reach.outbox" }

func (Outbox) JobOptions() queue.Options {
	return queue.Options{
		RetryFor: 24 * time.Hour,
		Backoff:  []time.Duration{30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour},
	}
}

func (j Outbox) Handle(ctx context.Context) error {
	outgoing, err := crypt.Decrypt[Outgoing](ctx, j.Sealed)
	if err != nil {
		return err
	}

	_, err = Send(ctx, outgoing)
	if refused, ok := errors.AsType[*Refused](err); ok {
		return queue.Fail(refused)
	}
	if unavailable, ok := errors.AsType[*Unavailable](err); ok && unavailable.RetryAfter != nil {
		return queue.Release(*unavailable.RetryAfter)
	}

	return err
}

type Mail struct {
	Sensitive bool
	Immediate bool
}

func (m Mail) Send(ctx context.Context, email *mail.Email) error {
	if !Configured(ctx) {
		return errors.New("MAIL_MAILER is reach, but REACH_KEY is not set")
	}

	outgoing, err := Emails(ctx, email)
	if err != nil {
		return err
	}

	for _, message := range outgoing {
		if m.Sensitive {
			message = message.Sensitive()
		}

		_, err := Send(ctx, message)
		if unavailable, ok := errors.AsType[*Unavailable](err); ok && !m.Immediate {
			if err := hold(ctx, message, unavailable); err != nil {
				return err
			}

			continue
		}
		if err != nil {
			return err
		}
	}

	return nil
}
