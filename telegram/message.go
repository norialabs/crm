package telegram

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"
)

const (
	MaxLength        = 4096
	buttonLimit      = 10
	buttonLabelLimit = 64
)

type Button struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type Message struct {
	Key     string   `json:"key"`
	Lines   []string `json:"lines"`
	Buttons []Button `json:"buttons"`
	Thread  int64    `json:"thread,omitempty"`
}

func Titled(icon, title string) Message {
	return Message{
		Key:   uuid.NewV7().String(),
		Lines: []string{fmt.Sprintf("%s <b>%s</b>", icon, Escape(title))},
	}
}

func (m Message) Headline(text string) Message {
	return m.with("", "<b>"+Escape(text)+"</b>")
}

func (m Message) Line(text string) Message {
	return m.with(Escape(text))
}

func (m Message) Muted(text string) Message {
	return m.with("<i>" + Escape(text) + "</i>")
}

func (m Message) Gap() Message {
	return m.with("")
}

func (m Message) Field(label, value string) Message {
	return m.with(Escape(label) + ": " + Escape(value))
}

func (m Message) Figure(label, value string) Message {
	return m.with(Escape(label) + ": <code>" + Escape(value) + "</code>")
}

func (m Message) Preformatted(text string) Message {
	return m.with("<pre>" + Escape(text) + "</pre>")
}

func (m Message) InTopic(thread int64) Message {
	m.Thread = thread

	return m
}

func (m Message) Button(label, url string) Message {
	m.Buttons = append(append([]Button(nil), m.Buttons...), Button{Label: label, URL: url})

	return m
}

func (m Message) HTML() string {
	var text strings.Builder
	text.WriteString(strings.Join(m.Lines, "\n"))

	_, links := m.splitButtons()
	if len(links) > 0 {
		text.WriteString("\n")
		for _, button := range links {
			fmt.Fprintf(&text, "\n<a href=\"%s\">%s</a>", Escape(button.URL), Escape(button.Label))
		}
	}

	return text.String()
}

func (m Message) LinkButtons() []Button {
	buttons, _ := m.splitButtons()

	return buttons
}

func (m Message) Keyboard() map[string]any {
	buttons := m.LinkButtons()
	if len(buttons) == 0 {
		return nil
	}

	rows := make([]any, 0, len(buttons))
	for _, button := range buttons {
		rows = append(rows, []any{map[string]any{"text": button.Label, "url": button.URL}})
	}

	return map[string]any{"inline_keyboard": rows}
}

func Escape(text string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(text)
}

func (m Message) with(lines ...string) Message {
	m.Lines = append(append([]string(nil), m.Lines...), lines...)

	return m
}

func (m Message) splitButtons() ([]Button, []Button) {
	var buttons, links []Button

	for _, button := range m.Buttons {
		fits := len(buttons) < buttonLimit &&
			acceptsButton(button.URL) &&
			!strings.Contains(button.Label, "\n") &&
			utf8.RuneCountInString(button.Label) <= buttonLabelLimit

		if fits {
			buttons = append(buttons, button)
		} else {
			links = append(links, button)
		}
	}

	return buttons, links
}

func acceptsButton(url string) bool {
	_, rest, _ := strings.Cut(url, "://")
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(host, ":")
	host, _, _ = strings.Cut(host, "?")

	return strings.HasPrefix(url, "https://") &&
		host != "" &&
		host != "localhost" &&
		!strings.HasSuffix(host, ".test") &&
		strings.Contains(host, ".")
}

func TopicFrom(raw, chat string) (int64, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, nil
	}
	if thread, err := strconv.ParseInt(value, 10, 64); err == nil {
		return generalOr(thread)
	}

	link := strings.TrimPrefix(strings.TrimPrefix(value, "https://"), "http://")
	path, ok := strings.CutPrefix(link, "t.me/")
	if !ok {
		return 0, errors.New("Paste a topic link from Telegram, or the topic's number.")
	}
	path, _, _ = strings.Cut(path, "?")
	parts := strings.Split(strings.Trim(path, "/"), "/")

	var group, thread string
	switch {
	case len(parts) >= 3 && parts[0] == "c":
		group, thread = "-100"+parts[1], parts[2]
	case len(parts) == 3:
		group, thread = "@"+parts[0], parts[1]
	default:
		return 0, errors.New("Paste a link to a message inside the topic, or the topic's number.")
	}
	if strings.HasPrefix(group, "-100") && strings.TrimSpace(chat) != group || strings.HasPrefix(group, "@") && strings.HasPrefix(chat, "@") && !strings.EqualFold(chat, group) {
		return 0, errors.New("This link is from a different Telegram group than the one saved above.")
	}

	number, err := strconv.ParseInt(thread, 10, 64)
	if err != nil {
		return 0, errors.New("Paste a link to a message inside the topic, or the topic's number.")
	}

	return generalOr(number)
}

func generalOr(thread int64) (int64, error) {
	switch {
	case thread == 1:
		return 0, nil
	case thread < 1 || thread > math.MaxInt32:
		return 0, errors.New("That is not a Telegram topic number.")
	}

	return thread, nil
}

func IsGroup(chat string) bool {
	chat = strings.TrimSpace(chat)

	return strings.HasPrefix(chat, "-") || strings.HasPrefix(chat, "@")
}
