package channels

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"strings"
	"time"

	"go.laravel.com/httpclient"

	"app/reach"
	"app/services"
)

var digits = regexp.MustCompile(`^[0-9]{1,64}$`)
var graphVersion = regexp.MustCompile(`^v[0-9]{1,3}\.[0-9]{1,2}$`)

func ValidWhatsAppID(id string) bool { return digits.MatchString(id) }

func graphURL(settings services.WhatsApp, id string) (string, error) {
	if !graphVersion.MatchString(settings.Version) || !ValidWhatsAppID(id) {
		return "", errors.New("The WhatsApp Graph version or identifier is invalid.")
	}
	return "https://graph.facebook.com/" + settings.Version + "/" + id, nil
}

func graphClient(settings services.WhatsApp) *httpclient.Client {
	return httpclient.Token(settings.Token).Timeout(10 * time.Second).ConnectTimeout(3 * time.Second).CheckRedirect(refuseRedirect)
}

type WhatsAppRejected struct{ Reason string }

func (e WhatsAppRejected) Error() string { return e.Reason }

func sendWhatsApp(ctx context.Context, settings services.WhatsApp, message Message) (string, error) {
	base, err := graphURL(settings, settings.PhoneNumberID)
	if err != nil {
		return "", err
	}
	phone, ok := destinationPhone(message.To)
	if !ok {
		return "", errors.New("Enter a valid WhatsApp phone number.")
	}
	payload := map[string]any{"messaging_product": "whatsapp", "to": strings.TrimPrefix(phone, "+")}
	if message.Reference != "" {
		payload["biz_opaque_callback_data"] = message.Reference
	}
	switch {
	case message.Interactive != nil:
		payload["type"] = "interactive"
		payload["interactive"] = message.Interactive.Payload()
	case message.Template == nil:
		payload["type"] = "text"
		payload["text"] = map[string]string{"body": message.Text}
	default:
		template := message.Template
		payload["type"] = "template"
		body := map[string]any{"name": template.Name, "language": map[string]string{"code": cmp.Or(template.Language, "en")}}
		if len(template.Parameters) > 0 {
			parameters := make([]map[string]string, 0, len(template.Parameters))
			for _, value := range template.Parameters {
				parameters = append(parameters, map[string]string{"type": "text", "text": value})
			}
			body["components"] = []map[string]any{{"type": "body", "parameters": parameters}}
		}
		payload["template"] = body
	}
	response, err := graphClient(settings).JSON(payload).Post(ctx, base+"/messages")
	if err != nil {
		return "", errors.New("Meta did not confirm whether the WhatsApp message was accepted.")
	}
	result, err := response.JSON[struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		Error struct {
			Code int `json:"code"`
		} `json:"error"`
	}]()
	if response.Successful() && err == nil && len(result.Messages) > 0 && result.Messages[0].ID != "" && len(result.Messages[0].ID) <= 512 {
		return result.Messages[0].ID, nil
	}
	if result.Error.Code == 131047 {
		return "", errors.New("The WhatsApp reply window has closed. Send an approved template to reopen the conversation.")
	}
	if response.Successful() || response.Status >= 500 {
		return "", fmt.Errorf("Meta did not confirm WhatsApp acceptance (HTTP %d).", response.Status)
	}
	return "", WhatsAppRejected{Reason: fmt.Sprintf("Meta rejected the WhatsApp message (HTTP %d, provider code %d).", response.Status, result.Error.Code)}
}

func WhatsAppSignature(secret, signature string, body []byte) bool {
	if secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal([]byte(signature), []byte("sha256="+hex.EncodeToString(mac.Sum(nil))))
}

type WhatsAppEvent struct {
	Object  string `json:"object"`
	Entries []struct {
		ID      string `json:"id"`
		Time    int64  `json:"time"`
		Changes []struct {
			Field string         `json:"field"`
			Value WhatsAppChange `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

type WhatsAppChange struct {
	TemplateID       json.RawMessage `json:"message_template_id"`
	TemplateName     string          `json:"message_template_name"`
	TemplateLanguage string          `json:"message_template_language"`
	TemplateEvent    string          `json:"event"`
	TemplateReason   string          `json:"reason"`
	TemplateQuality  string          `json:"new_quality_score"`
	Metadata         struct {
		PhoneNumberID string `json:"phone_number_id"`
	} `json:"metadata"`
	Contacts []struct {
		ID      string `json:"wa_id"`
		Profile struct {
			Name string `json:"name"`
		} `json:"profile"`
	} `json:"contacts"`
	Messages []WhatsAppInbound `json:"messages"`
	Statuses []struct {
		ID           string `json:"id"`
		Reference    string `json:"biz_opaque_callback_data"`
		Status       string `json:"status"`
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
		Errors []struct {
			Code  int    `json:"code"`
			Title string `json:"title"`
		} `json:"errors"`
	} `json:"statuses"`
}

type WhatsAppInbound struct {
	ID        string `json:"id"`
	From      string `json:"from"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Text      struct {
		Body string `json:"body"`
	} `json:"text"`
	Button struct {
		Text    string `json:"text"`
		Payload string `json:"payload"`
	} `json:"button"`
	Interactive struct {
		ButtonReply WhatsAppReply `json:"button_reply"`
		ListReply   WhatsAppReply `json:"list_reply"`
	} `json:"interactive"`
	Audio    WhatsAppMedia `json:"audio"`
	Image    WhatsAppMedia `json:"image"`
	Video    WhatsAppMedia `json:"video"`
	Document WhatsAppMedia `json:"document"`
	Sticker  WhatsAppMedia `json:"sticker"`
	Context  struct {
		ID string `json:"id"`
	} `json:"context"`
	Referral struct {
		SourceID   string `json:"source_id"`
		SourceType string `json:"source_type"`
		Headline   string `json:"headline"`
	} `json:"referral"`
}

type WhatsAppSenderInfo struct {
	DisplayPhone string `json:"display_phone_number"`
	VerifiedName string `json:"verified_name"`
	Quality      string `json:"quality_rating"`
}

type WhatsAppTemplateStatus struct {
	Name     string `json:"name"`
	Language string `json:"language"`
	Status   string `json:"status"`
}

func WhatsAppTemplateStatuses(ctx context.Context, settings services.WhatsApp) ([]WhatsAppTemplateStatus, bool, error) {
	endpoint, err := graphURL(settings, settings.BusinessAccountID)
	if err != nil {
		return nil, false, err
	}
	response, err := graphClient(settings).QueryParam("fields", "name,language,status").QueryParam("limit", "50").
		Get(ctx, endpoint+"/message_templates")
	if err != nil || !response.Successful() {
		return nil, false, errors.New("Meta could not list templates for this sender.")
	}
	result, err := response.JSON[struct {
		Data   []WhatsAppTemplateStatus `json:"data"`
		Paging struct {
			Next string `json:"next"`
		} `json:"paging"`
	}]()
	return result.Data, result.Paging.Next != "", err
}

func CheckWhatsAppSender(ctx context.Context, settings services.WhatsApp) (WhatsAppSenderInfo, error) {
	endpoint, err := graphURL(settings, settings.PhoneNumberID)
	if err != nil {
		return WhatsAppSenderInfo{}, err
	}
	response, err := graphClient(settings).QueryParam("fields", "display_phone_number,verified_name,quality_rating").Get(ctx, endpoint)
	if err != nil || !response.Successful() {
		return WhatsAppSenderInfo{}, errors.New("Meta could not verify this WhatsApp sender.")
	}
	return response.JSON[WhatsAppSenderInfo]()
}

type WhatsAppReply struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}
type WhatsAppMedia struct {
	ID      string `json:"id"`
	Mime    string `json:"mime_type"`
	Caption string `json:"caption"`
	Name    string `json:"filename"`
}

func (message WhatsAppInbound) Content() (string, WhatsAppMedia) {
	switch message.Type {
	case "button":
		return cmp.Or(message.Button.Text, message.Button.Payload), WhatsAppMedia{}
	case "interactive":
		return cmp.Or(message.Interactive.ButtonReply.Title, message.Interactive.ButtonReply.ID, message.Interactive.ListReply.Title, message.Interactive.ListReply.ID), WhatsAppMedia{}
	case "text":
		return message.Text.Body, WhatsAppMedia{}
	}
	media := map[string]WhatsAppMedia{"audio": message.Audio, "image": message.Image, "video": message.Video, "document": message.Document, "sticker": message.Sticker}[message.Type]
	if media.ID != "" {
		return media.Caption, media
	}
	return "", WhatsAppMedia{}
}

func DownloadWhatsAppAudio(ctx context.Context, provider, senderID, mediaID string) ([]byte, string, error) {
	if provider != WhatsAppCloud {
		return reach.DownloadWhatsAppAudio(ctx, senderID, mediaID)
	}
	settings := services.From(ctx).Messaging.WhatsApp
	if senderID == "" || senderID != settings.PhoneNumberID {
		return nil, "", errors.New("The voice note belongs to another WhatsApp sender.")
	}
	audio, mime, err := DownloadWhatsAppMedia(ctx, settings, mediaID)
	if err != nil {
		return nil, "", err
	}
	format := map[string]string{"audio/ogg": "ogg", "application/ogg": "ogg", "audio/mpeg": "mp3", "audio/mp4": "m4a", "audio/aac": "aac", "audio/wav": "wav", "audio/webm": "webm"}[mime]
	if format == "" {
		return nil, "", errors.New("This voice note has an unsupported audio format.")
	}
	return audio, format, nil
}

func DownloadWhatsAppMedia(ctx context.Context, settings services.WhatsApp, mediaID string) ([]byte, string, error) {
	base, err := graphURL(settings, mediaID)
	if err != nil || settings.Token == "" || !ValidWhatsAppID(settings.PhoneNumberID) {
		return nil, "", errors.New("The WhatsApp media or connection could not be found.")
	}
	client := graphClient(settings)
	response, err := client.QueryParam("phone_number_id", settings.PhoneNumberID).Get(ctx, base)
	if err != nil || !response.Successful() {
		return nil, "", errors.New("Meta could not find the WhatsApp media.")
	}
	media, err := response.JSON[struct {
		URL  string `json:"url"`
		Mime string `json:"mime_type"`
		Size int64  `json:"file_size"`
	}]()
	if err != nil {
		return nil, "", errors.New("Meta returned invalid WhatsApp media information.")
	}
	const limit = 20 << 20
	address, err := url.Parse(media.URL)
	if err != nil || address.Scheme != "https" || address.User != nil || (address.Port() != "" && address.Port() != "443") ||
		!slices.Contains([]string{"lookaside.fbsbx.com", "graph.facebook.com"}, strings.ToLower(address.Hostname())) || media.Size > limit {
		return nil, "", errors.New("The WhatsApp media URL or size is invalid.")
	}
	data, err := client.Timeout(30*time.Second).Stream(ctx, http.MethodGet, address.String())
	if err != nil {
		return nil, "", errors.New("The WhatsApp media could not be downloaded.")
	}
	defer data.Body.Close()
	if data.StatusCode != http.StatusOK {
		return nil, "", errors.New("Meta could not download the WhatsApp media.")
	}
	body, err := io.ReadAll(io.LimitReader(data.Body, limit+1))
	if err != nil || len(body) == 0 || len(body) > limit {
		return nil, "", errors.New("The WhatsApp media is empty, unreadable or larger than 20 MB.")
	}
	mime, _, _ := strings.Cut(cmp.Or(media.Mime, data.Header.Get("Content-Type")), ";")
	return body, strings.ToLower(strings.TrimSpace(mime)), nil
}

type WhatsAppButton struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type WhatsAppListRow struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

type WhatsAppInteractive struct {
	Body       string            `json:"body"`
	Buttons    []WhatsAppButton  `json:"buttons,omitempty"`
	ListButton string            `json:"list_button,omitempty"`
	ListTitle  string            `json:"list_title,omitempty"`
	ListRows   []WhatsAppListRow `json:"list_rows,omitempty"`
}

func (i WhatsAppInteractive) Payload() map[string]any {
	if len(i.ListRows) > 0 {
		rows := make([]map[string]any, 0, len(i.ListRows))
		for _, row := range i.ListRows {
			item := map[string]any{"id": row.ID, "title": row.Title}
			if strings.TrimSpace(row.Description) != "" {
				item["description"] = row.Description
			}
			rows = append(rows, item)
		}
		return map[string]any{
			"type": "list",
			"body": map[string]string{"text": i.Body},
			"action": map[string]any{
				"button":   cmp.Or(strings.TrimSpace(i.ListButton), "Options"),
				"sections": []map[string]any{{"title": cmp.Or(strings.TrimSpace(i.ListTitle), "Choices"), "rows": rows}},
			},
		}
	}
	buttons := make([]map[string]any, 0, len(i.Buttons))
	for _, btn := range i.Buttons {
		buttons = append(buttons, map[string]any{
			"type":  "reply",
			"reply": map[string]string{"id": btn.ID, "title": btn.Title},
		})
	}
	return map[string]any{
		"type":   "button",
		"body":   map[string]string{"text": i.Body},
		"action": map[string]any{"buttons": buttons},
	}
}

func MarkWhatsAppRead(ctx context.Context, settings services.WhatsApp, messageID string, typing bool) error {
	if settings.PhoneNumberID == "" || settings.Token == "" || messageID == "" {
		return nil
	}
	base, err := graphURL(settings, settings.PhoneNumberID)
	if err != nil {
		return err
	}
	body := map[string]any{
		"messaging_product": "whatsapp",
		"status":            "read",
		"message_id":        messageID,
	}
	if typing {
		body["typing_indicator"] = map[string]string{"type": "text"}
	}
	response, err := graphClient(settings).JSON(body).Post(ctx, base+"/messages")
	if err != nil {
		return err
	}
	if !response.Successful() {
		return fmt.Errorf("Meta answered HTTP %d for read receipt", response.Status)
	}
	return nil
}

type ApprovedTemplate struct {
	Name        string `json:"name"`
	Language    string `json:"language"`
	Body        string `json:"body"`
	Parameters  int    `json:"parameters"`
	Fingerprint string `json:"-"`
}

func (t ApprovedTemplate) Fill(parameters []string) string {
	return templateVariable.ReplaceAllStringFunc(t.Body, func(match string) string {
		position, _ := strconv.Atoi(templateVariable.FindStringSubmatch(match)[1])
		if position < 1 || position > len(parameters) {
			return match
		}
		return parameters[position-1]
	})
}

var templateVariable = regexp.MustCompile(`\{\{\s*([0-9]+)\s*\}\}`)

func ApprovedWhatsAppTemplates(ctx context.Context, settings services.WhatsApp, cursor string) ([]ApprovedTemplate, string, error) {
	base, err := graphURL(settings, settings.BusinessAccountID)
	if err != nil {
		return nil, "", errors.New("Connect a WhatsApp business account to list approved templates.")
	}
	client := graphClient(settings).QueryParam("fields", "name,language,status,components,parameter_format").QueryParam("limit", "100").QueryParam("status", "APPROVED")
	if cursor != "" {
		client = client.QueryParam("after", cursor)
	}
	response, err := client.Get(ctx, base+"/message_templates")
	if err != nil || !response.Successful() {
		return nil, "", errors.New("Meta could not list the approved WhatsApp templates.")
	}
	result, err := response.JSON[struct {
		Data []struct {
			Name            string `json:"name"`
			Language        string `json:"language"`
			Status          string `json:"status"`
			ParameterFormat string `json:"parameter_format"`
			Components      []struct {
				Type    string `json:"type"`
				Format  string `json:"format"`
				Text    string `json:"text"`
				Buttons []struct {
					Type string `json:"type"`
					Text string `json:"text"`
					URL  string `json:"url"`
				} `json:"buttons"`
			} `json:"components"`
		} `json:"data"`
		Paging struct {
			Next    string `json:"next"`
			Cursors struct {
				After string `json:"after"`
			} `json:"cursors"`
		} `json:"paging"`
	}]()
	if err != nil {
		return nil, "", errors.New("Meta returned invalid WhatsApp templates.")
	}
	templates := make([]ApprovedTemplate, 0, len(result.Data))
	for _, row := range result.Data {
		if row.Status != "APPROVED" || row.ParameterFormat == "NAMED" {
			continue
		}
		template := ApprovedTemplate{Name: row.Name, Language: row.Language}
		supported := true
		for _, part := range row.Components {
			switch part.Type {
			case "BODY":
				template.Body = part.Text
				for _, match := range templateVariable.FindAllStringSubmatch(part.Text, -1) {
					n, _ := strconv.Atoi(match[1])
					template.Parameters = max(template.Parameters, n)
				}
			case "HEADER":
				supported = supported && part.Format == "TEXT" && !strings.Contains(part.Text, "{{")
			case "BUTTONS":
				for _, button := range part.Buttons {
					supported = supported && !strings.Contains(button.URL, "{{") && button.Type != "COPY_CODE"
				}
			}
		}
		if supported && template.Body != "" && template.Parameters <= 32 {
			encoded, err := json.Marshal(row.Components)
			if err != nil {
				return nil, "", err
			}
			template.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(encoded))
			templates = append(templates, template)
		}
	}
	next := ""
	if result.Paging.Next != "" {
		next = result.Paging.Cursors.After
	}
	return templates, next, nil
}
