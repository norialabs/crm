package telegram

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestUserTextIsEscapedAndStructureIsKept(t *testing.T) {
	message := Titled("🏆", "Deal won").
		Headline("Tills <& printers>").
		Figure("Value", "Ksh 54,000").
		Field("Partner", `Savannah "Systems"`)

	want := "🏆 <b>Deal won</b>\n\n<b>Tills &lt;&amp; printers&gt;</b>\nValue: <code>Ksh 54,000</code>\nPartner: Savannah &quot;Systems&quot;"
	if got := message.HTML(); got != want {
		t.Errorf("HTML() = %q, want %q", got, want)
	}
}

func TestLocalLinksBecomeTextBecauseTelegramRefusesThemAsButtons(t *testing.T) {
	local := Titled("🏆", "Deal won").Button("Open deal", "http://localhost:8600/deals/1")
	public := Titled("🏆", "Deal won").Button("Open deal", "https://crm.noria.co.ke/deals/1")

	if keyboard := local.Keyboard(); keyboard != nil {
		t.Errorf("local keyboard = %v, want none", keyboard)
	}
	if !strings.HasSuffix(local.HTML(), `<a href="http://localhost:8600/deals/1">Open deal</a>`) {
		t.Errorf("local HTML = %q, want it to end with the link", local.HTML())
	}

	want := map[string]any{"inline_keyboard": []any{[]any{map[string]any{"text": "Open deal", "url": "https://crm.noria.co.ke/deals/1"}}}}
	if got := public.Keyboard(); !reflect.DeepEqual(got, want) {
		t.Errorf("public keyboard = %v, want %v", got, want)
	}
	if strings.Contains(public.HTML(), "<a href") {
		t.Errorf("public HTML = %q, want no inline link", public.HTML())
	}
}

func TestOnlyTheButtonsReachAcceptsStayButtons(t *testing.T) {
	message := Titled("🔔", "Many links").Button(strings.Repeat("x", 65), "https://crm.noria.co.ke/a")
	for index := range 11 {
		message = message.Button("Link "+strconv.Itoa(index), "https://crm.noria.co.ke/b")
	}

	if got := len(message.LinkButtons()); got != buttonLimit {
		t.Errorf("%d link buttons, want %d", got, buttonLimit)
	}
	if !strings.Contains(message.HTML(), strings.Repeat("x", 65)) {
		t.Error("the long label is missing from the text")
	}
	if !strings.Contains(message.HTML(), ">Link 10</a>") {
		t.Error("the eleventh link is missing from the text")
	}
	if message.Key == "" {
		t.Error("the message has no key")
	}
}

func TestTheSameFailureAlertsOncePerCooldown(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	key := "test|" + t.Name()

	if !shouldAlert(now, key) {
		t.Error("the first failure did not alert")
	}
	if shouldAlert(now, key) {
		t.Error("the same failure alerted twice within the cooldown")
	}
}

func TestTopicsAreReadFromALinkOrANumber(t *testing.T) {
	chat := "-1005735427700"
	for raw, want := range map[string]int64{
		"":                                       0,
		"  ":                                     0,
		"4":                                      4,
		"1":                                      0,
		"https://t.me/c/5735427700/4/3":          4,
		"t.me/c/5735427700/8":                    8,
		"https://t.me/c/5735427700/1/3":          0,
		"https://t.me/c/5735427700/12/99?single": 12,
	} {
		got, err := TopicFrom(raw, chat)
		if err != nil || got != want {
			t.Errorf("TopicFrom(%q) = %d, %v; want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"0", "-3", "99999999999", "general", "https://t.me/c/1111111111/4/3", "https://example.com/c/5735427700/4/3", "https://t.me/c/5735427700"} {
		if got, err := TopicFrom(raw, chat); err == nil {
			t.Errorf("TopicFrom(%q) = %d, want an error", raw, got)
		}
	}
	if got, err := TopicFrom("https://t.me/noria_sales/6/40", "@noria_sales"); err != nil || got != 6 {
		t.Errorf("public group link = %d, %v; want 6", got, err)
	}
	if _, err := TopicFrom("https://t.me/someone_else/6/40", "@noria_sales"); err == nil {
		t.Error("a public link from another group was accepted")
	}
}
