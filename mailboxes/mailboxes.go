package mailboxes

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/httpclient"

	"app/services"
)

const (
	Google    = "google"
	Microsoft = "microsoft"
)

var ErrNotConfigured = errors.New("this mailbox provider is not configured")

type Tokens struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	ExpiresAt    time.Time `json:"-"`
	ExpiresIn    int       `json:"expires_in"`
}

type Message struct {
	ExternalID string
	ThreadKey  string
	From       Address
	To         []Address
	Cc         []Address
	Subject    string
	Body       string
	Snippet    string
	SentAt     time.Time
}

type Address struct {
	Name  string
	Email string
}

func (m Message) Participants() []string {
	emails := []string{strings.ToLower(m.From.Email)}
	for _, address := range append(append([]Address{}, m.To...), m.Cc...) {
		emails = append(emails, strings.ToLower(address.Email))
	}

	return emails
}

type Event struct {
	ExternalID  string
	Subject     string
	Description string
	Start       time.Time
	End         time.Time
	Attendees   []string
	Invite      []Address
	Cancelled   bool
}

func Configured(ctx context.Context, provider string) bool {
	config := services.From(ctx).Mailboxes
	switch provider {
	case Google:
		return config.GoogleClientID != "" && config.GoogleClientSecret != ""
	case Microsoft:
		return config.MicrosoftClientID != "" && config.MicrosoftClientSecret != ""
	}

	return false
}

func AuthorizationURL(ctx context.Context, provider, redirect, state string) (string, error) {
	if !Configured(ctx, provider) {
		return "", ErrNotConfigured
	}
	config := services.From(ctx).Mailboxes

	switch provider {
	case Google:
		return "https://accounts.google.com/o/oauth2/v2/auth?" + url.Values{
			"client_id":     {config.GoogleClientID},
			"redirect_uri":  {redirect},
			"response_type": {"code"},
			"access_type":   {"offline"},
			"prompt":        {"consent"},
			"state":         {state},
			"scope": {strings.Join([]string{
				"openid", "email",
				"https://www.googleapis.com/auth/gmail.readonly",
				"https://www.googleapis.com/auth/gmail.send",
				"https://www.googleapis.com/auth/calendar.events",
			}, " ")},
		}.Encode(), nil
	default:
		return "https://login.microsoftonline.com/" + config.MicrosoftTenant + "/oauth2/v2.0/authorize?" + url.Values{
			"client_id":     {config.MicrosoftClientID},
			"redirect_uri":  {redirect},
			"response_type": {"code"},
			"response_mode": {"query"},
			"state":         {state},
			"scope":         {"offline_access openid email User.Read Mail.Read Mail.Send Calendars.ReadWrite"},
		}.Encode(), nil
	}
}

func Exchange(ctx context.Context, provider, redirect, code string) (Tokens, string, error) {
	tokens, err := tokenRequest(ctx, provider, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {redirect},
	})
	if err != nil {
		return tokens, "", err
	}

	email, err := Identify(ctx, provider, tokens.AccessToken)

	return tokens, email, err
}

func Refresh(ctx context.Context, provider, refreshToken string) (Tokens, error) {
	tokens, err := tokenRequest(ctx, provider, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	})
	if tokens.RefreshToken == "" {
		tokens.RefreshToken = refreshToken
	}

	return tokens, err
}

func tokenRequest(ctx context.Context, provider string, form url.Values) (Tokens, error) {
	if !Configured(ctx, provider) {
		return Tokens{}, ErrNotConfigured
	}
	config := services.From(ctx).Mailboxes

	endpoint := "https://oauth2.googleapis.com/token"
	form.Set("client_id", config.GoogleClientID)
	form.Set("client_secret", config.GoogleClientSecret)
	if provider == Microsoft {
		endpoint = "https://login.microsoftonline.com/" + config.MicrosoftTenant + "/oauth2/v2.0/token"
		form.Set("client_id", config.MicrosoftClientID)
		form.Set("client_secret", config.MicrosoftClientSecret)
	}

	response, err := httpclient.Timeout(15*time.Second).AcceptJSON().Form(form).Post(ctx, endpoint)
	if err != nil {
		return Tokens{}, err
	}
	if !response.Successful() {
		return Tokens{}, fmt.Errorf("%s refused the token request (%d)", provider, response.Status)
	}

	tokens, err := response.JSON[Tokens]()
	if err != nil {
		return tokens, err
	}
	tokens.ExpiresAt = date.Now(ctx).Add(time.Duration(max(tokens.ExpiresIn-60, 60)) * time.Second)

	return tokens, nil
}

func Identify(ctx context.Context, provider, accessToken string) (string, error) {
	if provider == Google {
		profile, err := httpclient.Token(accessToken).GetJSON[struct {
			Email string `json:"emailAddress"`
		}](ctx, "https://gmail.googleapis.com/gmail/v1/users/me/profile")
		return strings.ToLower(profile.Email), err
	}

	profile, err := httpclient.Token(accessToken).GetJSON[struct {
		Mail              string `json:"mail"`
		UserPrincipalName string `json:"userPrincipalName"`
	}](ctx, "https://graph.microsoft.com/v1.0/me")
	if profile.Mail == "" {
		profile.Mail = profile.UserPrincipalName
	}

	return strings.ToLower(profile.Mail), err
}

func Messages(ctx context.Context, provider, accessToken string, since time.Time, limit int) ([]Message, error) {
	if provider == Google {
		return gmailMessages(ctx, accessToken, since, limit)
	}

	return graphMessages(ctx, accessToken, since, limit)
}

func Events(ctx context.Context, provider, accessToken string, from, until time.Time) ([]Event, error) {
	if provider == Google {
		return googleEvents(ctx, accessToken, from, until)
	}

	return graphEvents(ctx, accessToken, from, until)
}

func Send(ctx context.Context, provider, accessToken, from string, to []string, subject, body string) (string, error) {
	if provider == Google {
		raw := strings.Join([]string{
			"From: " + from,
			"To: " + strings.Join(to, ", "),
			"Subject: " + mime.QEncoding.Encode("utf-8", subject),
			"MIME-Version: 1.0",
			"Content-Type: text/plain; charset=utf-8",
			"Content-Transfer-Encoding: 8bit",
			"",
			body,
		}, "\r\n")
		sent, err := httpclient.Token(accessToken).
			JSON(map[string]string{"raw": base64.RawURLEncoding.EncodeToString([]byte(raw))}).
			PostJSON[struct {
			ID string `json:"id"`
		}](ctx, "https://gmail.googleapis.com/gmail/v1/users/me/messages/send")

		return sent.ID, err
	}

	recipients := make([]map[string]any, 0, len(to))
	for _, address := range to {
		recipients = append(recipients, map[string]any{"emailAddress": map[string]string{"address": address}})
	}
	response, err := httpclient.Token(accessToken).
		JSON(map[string]any{
			"message": map[string]any{
				"subject":      subject,
				"body":         map[string]string{"contentType": "Text", "content": body},
				"toRecipients": recipients,
			},
			"saveToSentItems": true,
		}).
		Post(ctx, "https://graph.microsoft.com/v1.0/me/sendMail")
	if err != nil {
		return "", err
	}
	if !response.Successful() {
		return "", fmt.Errorf("Microsoft refused the message (%d)", response.Status)
	}

	return "", nil
}

type gmailList struct {
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
}

type gmailPart struct {
	MimeType string `json:"mimeType"`
	Headers  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	Body struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

type gmailMessage struct {
	ID           string    `json:"id"`
	ThreadID     string    `json:"threadId"`
	Snippet      string    `json:"snippet"`
	InternalDate string    `json:"internalDate"`
	Payload      gmailPart `json:"payload"`
}

func gmailMessages(ctx context.Context, token string, since time.Time, limit int) ([]Message, error) {
	list, err := httpclient.Token(token).
		QueryParam("q", fmt.Sprintf("after:%d -in:chats", since.Unix())).
		QueryParam("maxResults", fmt.Sprint(limit)).
		GetJSON[gmailList](ctx, "https://gmail.googleapis.com/gmail/v1/users/me/messages")
	if err != nil {
		return nil, err
	}

	messages := make([]Message, 0, len(list.Messages))
	for _, item := range list.Messages {
		full, err := httpclient.Token(token).
			QueryParam("format", "full").
			GetJSON[gmailMessage](ctx, "https://gmail.googleapis.com/gmail/v1/users/me/messages/"+item.ID)
		if err != nil {
			return nil, err
		}

		header := func(name string) string {
			for _, entry := range full.Payload.Headers {
				if strings.EqualFold(entry.Name, name) {
					return entry.Value
				}
			}
			return ""
		}

		var millis int64
		fmt.Sscan(full.InternalDate, &millis)
		message := Message{
			ExternalID: full.ID,
			ThreadKey:  full.ThreadID,
			From:       first(parseAddresses(header("From"))),
			To:         parseAddresses(header("To")),
			Cc:         parseAddresses(header("Cc")),
			Subject:    decodeHeader(header("Subject")),
			Snippet:    html.UnescapeString(full.Snippet),
			SentAt:     time.UnixMilli(millis).UTC(),
			Body:       gmailBody(full.Payload),
		}
		messages = append(messages, message)
	}

	return messages, nil
}

func gmailBody(part gmailPart) string {
	if part.MimeType == "text/plain" && part.Body.Data != "" {
		return decodeBase64(part.Body.Data)
	}
	for _, child := range part.Parts {
		if body := gmailBody(child); body != "" {
			return body
		}
	}
	if part.MimeType == "text/html" && part.Body.Data != "" {
		return StripHTML(decodeBase64(part.Body.Data))
	}

	return ""
}

type graphRecipient struct {
	EmailAddress struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"emailAddress"`
}

type graphMessage struct {
	ID             string           `json:"id"`
	ConversationID string           `json:"conversationId"`
	Subject        string           `json:"subject"`
	BodyPreview    string           `json:"bodyPreview"`
	From           graphRecipient   `json:"from"`
	To             []graphRecipient `json:"toRecipients"`
	Cc             []graphRecipient `json:"ccRecipients"`
	Received       time.Time        `json:"receivedDateTime"`
	Body           struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
}

func graphMessages(ctx context.Context, token string, since time.Time, limit int) ([]Message, error) {
	list, err := httpclient.Token(token).
		QueryParam("$filter", "receivedDateTime ge "+since.UTC().Format(time.RFC3339)).
		QueryParam("$top", fmt.Sprint(limit)).
		QueryParam("$orderby", "receivedDateTime desc").
		QueryParam("$select", "id,conversationId,subject,bodyPreview,from,toRecipients,ccRecipients,receivedDateTime,body").
		GetJSON[struct {
		Value []graphMessage `json:"value"`
	}](ctx, "https://graph.microsoft.com/v1.0/me/messages")
	if err != nil {
		return nil, err
	}

	messages := make([]Message, 0, len(list.Value))
	for _, item := range list.Value {
		body := item.Body.Content
		if strings.EqualFold(item.Body.ContentType, "html") {
			body = StripHTML(body)
		}
		messages = append(messages, Message{
			ExternalID: item.ID,
			ThreadKey:  item.ConversationID,
			From:       Address{Name: item.From.EmailAddress.Name, Email: item.From.EmailAddress.Address},
			To:         graphAddresses(item.To),
			Cc:         graphAddresses(item.Cc),
			Subject:    item.Subject,
			Snippet:    item.BodyPreview,
			Body:       body,
			SentAt:     item.Received.UTC(),
		})
	}

	return messages, nil
}

var ErrCalendarAccess = errors.New("the calendar refused the change; connect the mailbox again to allow calendar writes")

func SaveEvent(ctx context.Context, provider, accessToken, externalID string, event Event) (string, error) {
	request := httpclient.Token(accessToken).AcceptJSON()
	var endpoint string
	var body map[string]any

	if provider == Google {
		endpoint = "https://www.googleapis.com/calendar/v3/calendars/primary/events"
		attendees := make([]map[string]string, 0, len(event.Invite))
		for _, guest := range event.Invite {
			attendees = append(attendees, map[string]string{"email": guest.Email, "displayName": guest.Name})
		}
		body = map[string]any{
			"summary":     event.Subject,
			"description": event.Description,
			"start":       map[string]string{"dateTime": event.Start.UTC().Format(time.RFC3339)},
			"end":         map[string]string{"dateTime": event.End.UTC().Format(time.RFC3339)},
			"attendees":   attendees,
		}
		updates := "none"
		if len(event.Invite) > 0 {
			updates = "all"
		}
		request = request.QueryParam("sendUpdates", updates)
	} else {
		endpoint = "https://graph.microsoft.com/v1.0/me/events"
		attendees := make([]map[string]any, 0, len(event.Invite))
		for _, guest := range event.Invite {
			attendees = append(attendees, map[string]any{"emailAddress": map[string]string{"address": guest.Email, "name": guest.Name}, "type": "required"})
		}
		body = map[string]any{
			"subject":   event.Subject,
			"body":      map[string]string{"contentType": "Text", "content": event.Description},
			"start":     map[string]string{"dateTime": event.Start.UTC().Format("2006-01-02T15:04:05"), "timeZone": "UTC"},
			"end":       map[string]string{"dateTime": event.End.UTC().Format("2006-01-02T15:04:05"), "timeZone": "UTC"},
			"attendees": attendees,
		}
	}

	var response *httpclient.Response
	var err error
	if externalID == "" {
		response, err = request.JSON(body).Post(ctx, endpoint)
	} else {
		response, err = request.JSON(body).Patch(ctx, endpoint+"/"+url.PathEscape(externalID))
	}
	if err != nil {
		return "", err
	}
	if response.Status == http.StatusForbidden || response.Status == http.StatusUnauthorized {
		return "", ErrCalendarAccess
	}
	if externalID != "" && (response.Status == http.StatusNotFound || response.Status == http.StatusGone) {
		return SaveEvent(ctx, provider, accessToken, "", event)
	}
	if !response.Successful() {
		return "", fmt.Errorf("%s refused the calendar event (%d)", provider, response.Status)
	}

	saved, err := response.JSON[struct {
		ID string `json:"id"`
	}]()
	if err != nil || saved.ID == "" {
		return externalID, err
	}

	return saved.ID, nil
}

func DeleteEvent(ctx context.Context, provider, accessToken, externalID string, guests bool) error {
	var response *httpclient.Response
	var err error
	switch {
	case provider == Google:
		updates := "none"
		if guests {
			updates = "all"
		}
		response, err = httpclient.Token(accessToken).QueryParam("sendUpdates", updates).
			Delete(ctx, "https://www.googleapis.com/calendar/v3/calendars/primary/events/"+url.PathEscape(externalID))
	case guests:
		response, err = httpclient.Token(accessToken).JSON(map[string]string{"comment": "This meeting was cancelled."}).
			Post(ctx, "https://graph.microsoft.com/v1.0/me/events/"+url.PathEscape(externalID)+"/cancel")
	default:
		response, err = httpclient.Token(accessToken).Delete(ctx, "https://graph.microsoft.com/v1.0/me/events/"+url.PathEscape(externalID))
	}
	if err != nil {
		return err
	}
	if response.Status == http.StatusForbidden || response.Status == http.StatusUnauthorized {
		return ErrCalendarAccess
	}
	if !response.Successful() && response.Status != http.StatusNotFound && response.Status != http.StatusGone {
		return fmt.Errorf("%s refused to delete the calendar event (%d)", provider, response.Status)
	}

	return nil
}

func googleEvents(ctx context.Context, token string, from, until time.Time) ([]Event, error) {
	type googleTime struct {
		DateTime time.Time `json:"dateTime"`
		Date     string    `json:"date"`
	}
	list, err := httpclient.Token(token).
		QueryParam("timeMin", from.UTC().Format(time.RFC3339)).
		QueryParam("timeMax", until.UTC().Format(time.RFC3339)).
		QueryParam("singleEvents", "true").
		QueryParam("maxResults", "250").
		GetJSON[struct {
		Items []struct {
			ID          string     `json:"id"`
			Status      string     `json:"status"`
			Summary     string     `json:"summary"`
			Description string     `json:"description"`
			Start       googleTime `json:"start"`
			End         googleTime `json:"end"`
			Attendees   []struct {
				Email string `json:"email"`
			} `json:"attendees"`
		} `json:"items"`
	}](ctx, "https://www.googleapis.com/calendar/v3/calendars/primary/events")
	if err != nil {
		return nil, err
	}

	moment := func(value googleTime) time.Time {
		if !value.DateTime.IsZero() {
			return value.DateTime.UTC()
		}
		day, _ := time.Parse("2006-01-02", value.Date)
		return day
	}

	events := make([]Event, 0, len(list.Items))
	for _, item := range list.Items {
		attendees := make([]string, 0, len(item.Attendees))
		for _, attendee := range item.Attendees {
			attendees = append(attendees, strings.ToLower(attendee.Email))
		}
		events = append(events, Event{
			ExternalID: item.ID, Subject: item.Summary, Description: StripHTML(item.Description),
			Start: moment(item.Start), End: moment(item.End), Attendees: attendees, Cancelled: item.Status == "cancelled",
		})
	}

	return events, nil
}

func graphEvents(ctx context.Context, token string, from, until time.Time) ([]Event, error) {
	type graphTime struct {
		DateTime string `json:"dateTime"`
		TimeZone string `json:"timeZone"`
	}
	list, err := httpclient.Token(token).
		Header("Prefer", `outlook.timezone="UTC"`).
		QueryParam("startDateTime", from.UTC().Format(time.RFC3339)).
		QueryParam("endDateTime", until.UTC().Format(time.RFC3339)).
		QueryParam("$top", "250").
		QueryParam("$select", "id,subject,bodyPreview,start,end,attendees,isCancelled").
		GetJSON[struct {
		Value []struct {
			ID          string           `json:"id"`
			Subject     string           `json:"subject"`
			BodyPreview string           `json:"bodyPreview"`
			IsCancelled bool             `json:"isCancelled"`
			Start       graphTime        `json:"start"`
			End         graphTime        `json:"end"`
			Attendees   []graphRecipient `json:"attendees"`
		} `json:"value"`
	}](ctx, "https://graph.microsoft.com/v1.0/me/calendarView")
	if err != nil {
		return nil, err
	}

	moment := func(value graphTime) time.Time {
		parsed, _ := time.Parse("2006-01-02T15:04:05.9999999", value.DateTime)
		return parsed.UTC()
	}

	events := make([]Event, 0, len(list.Value))
	for _, item := range list.Value {
		attendees := make([]string, 0, len(item.Attendees))
		for _, attendee := range item.Attendees {
			attendees = append(attendees, strings.ToLower(attendee.EmailAddress.Address))
		}
		events = append(events, Event{
			ExternalID: item.ID, Subject: item.Subject, Description: item.BodyPreview,
			Start: moment(item.Start), End: moment(item.End), Attendees: attendees, Cancelled: item.IsCancelled,
		})
	}

	return events, nil
}

func graphAddresses(recipients []graphRecipient) []Address {
	addresses := make([]Address, 0, len(recipients))
	for _, recipient := range recipients {
		addresses = append(addresses, Address{Name: recipient.EmailAddress.Name, Email: recipient.EmailAddress.Address})
	}

	return addresses
}

func parseAddresses(header string) []Address {
	if strings.TrimSpace(header) == "" {
		return nil
	}

	parsed, err := (&mail.AddressParser{WordDecoder: new(mime.WordDecoder)}).ParseList(header)
	if err != nil {
		return nil
	}

	addresses := make([]Address, 0, len(parsed))
	for _, address := range parsed {
		addresses = append(addresses, Address{Name: address.Name, Email: strings.ToLower(address.Address)})
	}

	return addresses
}

func first(addresses []Address) Address {
	if len(addresses) == 0 {
		return Address{}
	}

	return addresses[0]
}

func decodeHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}

	return decoded
}

func decodeBase64(data string) string {
	raw, err := base64.URLEncoding.DecodeString(data)
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(strings.TrimRight(data, "="))
		if err != nil {
			return ""
		}
	}

	return string(raw)
}

var (
	scriptTags = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>`)
	breakTags  = regexp.MustCompile(`(?i)<(br|/p|/div|/li|/tr|/h[1-6])[^>]*>`)
	anyTag     = regexp.MustCompile(`<[^>]+>`)
	blankLines = regexp.MustCompile(`\n{3,}`)
)

func StripHTML(markup string) string {
	text := scriptTags.ReplaceAllString(markup, "")
	text = breakTags.ReplaceAllString(text, "\n")
	text = anyTag.ReplaceAllString(text, "")
	text = html.UnescapeString(text)
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		lines[index] = strings.TrimSpace(line)
	}

	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}
