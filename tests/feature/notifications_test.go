package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/notificationtest"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"

	"app/actions"
	"app/automations"
	"app/database/factories"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/reach"
	"app/telegram"
	"app/tenancy"
	"app/tests"
)

func withTelegram(t *testing.T) *laraveltest.Client {
	return tests.New(t, laraveltest.Env(map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:secret-token",
		"TELEGRAM_API_URL":   "https://api.telegram.org",
	}))
}

func withReach(t *testing.T) *laraveltest.Client {
	return tests.New(t, laraveltest.Env(map[string]string{
		"MAIL_MAILER":           "reach",
		"MAIL_FROM_ADDRESS":     "crm@noria.co.ke",
		"MAIL_FROM_NAME":        "Noria CRM",
		"REACH_URL":             "https://reach.test/",
		"REACH_KEY":             "reach_test_secret",
		"REACH_RETRY_WINDOW":    "5",
		"REACH_TELEGRAM_SENDER": "11111111-2222-3333-4444-555555555555",
	}))
}

func withReachAndAFallback(t *testing.T) *laraveltest.Client {
	return tests.New(t, laraveltest.Env(map[string]string{
		"MAIL_MAILER":          "reach",
		"MAIL_SIGNIN_FALLBACK": "log",
		"REACH_URL":            "https://reach.test",
		"REACH_KEY":            "reach_test_secret",
		"REACH_ATTEMPTS":       "1",
	}))
}

func accepted() httpclienttest.Response {
	return httpclienttest.JSON(map[string]any{"id": "01a2-reach-message", "status": "queued"})
}

func connectTelegram(t *testing.T, client *laraveltest.Client, workspace models.Workspace) models.Workspace {
	t.Helper()

	if err := model.Update(client.Context(), &workspace, db.Values{"telegram_chat": "-1001234567890"}); err != nil {
		t.Fatal(err)
	}

	return workspace
}

func at(value any, path ...any) any {
	for _, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := value.(map[string]any)
			value = object[key]
		case int:
			list, _ := value.([]any)
			if key >= len(list) {
				return nil
			}
			value = list[key]
		}
	}

	return value
}

func TestRegisteringSendsAWelcome(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)

	client.WithSession(map[string]any{"pending_sign_up": map[string]any{"email": "wanjiku@example.com"}}).
		Post("/register", url.Values{
			"name":      {"Wanjiku Kamau"},
			"workspace": {"Noria Technologies"},
			"currency":  {"KES"},
		}).
		AssertRedirectContains("/")

	emails.AssertQueued(func(m mails.WelcomeEmail, email mail.QueuedEmail) bool {
		return email.HasTo("wanjiku@example.com") &&
			email.Subject == "Welcome to Noria CRM" &&
			strings.Contains(email.HTML, "Welcome to Noria CRM, Wanjiku") &&
			strings.Contains(email.Text, "Add your products")
	})
}

func TestAnInvitationIsEmailedWithItsLink(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	emails := mailtest.New(client)

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {"baraka@example.com"}, "role": {"admin"}}).
		AssertRedirectContains("/")

	emails.AssertQueued(func(m mails.InvitationEmail, email mail.QueuedEmail) bool {
		return email.HasTo("baraka@example.com") &&
			email.Subject == owner.Name+" invited you to Acme on Noria CRM" &&
			strings.Contains(m.URL, "/invitations/") &&
			strings.Contains(email.HTML, "as an <strong>admin</strong>")
	})
}

func TestTheInviterHearsWhenSomeoneJoins(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "baraka@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	emails := mailtest.New(client)

	client.Post("/invitations/"+token, url.Values{
		"name":     {"Baraka"},
		"password": {"a-long-passphrase"},
	}).AssertRedirectContains("/")

	emails.AssertQueued(func(m mails.MemberJoinedEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email) && email.Subject == "Baraka joined Acme"
	})
}

func TestAForgottenPasswordCanBeResetFromTheEmail(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	emails := mailtest.New(client)

	client.Post("/forgot-password", url.Values{"email": {user.Email}}).AssertRedirectContains("/")

	queued := emails.Queued[mails.ResetPasswordEmail]()
	if len(queued) != 1 {
		t.Fatalf("%d reset emails were queued, want 1", len(queued))
	}
	_, rest, found := strings.Cut(queued[0].Mailable.URL, "/reset-password/")
	token, _, _ := strings.Cut(rest, "?")
	if !found || token == "" {
		t.Fatalf("the reset link %q has no token", queued[0].Mailable.URL)
	}

	client.Get("/reset-password/"+token+"?email="+strings.ReplaceAll(user.Email, "@", "%40")).
		AssertInertia("auth/ResetPassword").
		AssertProp("expired", false)

	client.Post("/reset-password", url.Values{
		"token":    {token},
		"email":    {user.Email},
		"password": {"a-brand-new-passphrase"},
	}).
		AssertRedirectContains("/").
		AssertAuthenticatedAs(&user)

	emails.AssertQueued(func(m mails.PasswordChangedEmail, email mail.QueuedEmail) bool {
		return email.HasTo(user.Email)
	})

	client.Post("/forgot-password", url.Values{"email": {"nobody@example.com"}}).AssertRedirectContains("/")
	emails.AssertQueuedTimes[mails.ResetPasswordEmail](1)
}

func TestWinningAPartnerDealTellsTheManagersAndTheGroup(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	workspace = connectTelegram(t, client, workspace)
	admin := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	sold := tests.Deal(t, client, workspace, seller, "Licences", 50_000, &reseller.ID)
	emails := mailtest.New(client)
	alerts := notificationtest.New(client)

	client.ActingAs(&seller).
		Post(tests.Path(workspace, "/deals/"+sold.ID.String()+"/outcome"), url.Values{"outcome": {"won"}}).
		AssertRedirectContains("/")

	emails.AssertQueuedTimes[mails.DealWonEmail](2)
	emails.AssertQueued(func(m mails.DealWonEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email)
	})
	emails.AssertQueued(func(m mails.DealWonEmail, email mail.QueuedEmail) bool {
		return email.HasTo(admin.Email) && m.Value == "Ksh 50,000" && m.Commission == "Ksh 5,000 at 10%"
	})
	emails.AssertQueuedTimes[mails.CommissionApprovalEmail](2)

	alerts.AssertSentTimes[notifications.WorkspaceAlert](2)
	alerts.AssertSentTo(&workspace, func(sent notificationtest.Sent[notifications.WorkspaceAlert]) bool {
		return strings.Contains(sent.Notification.Message.HTML(), "Deal won")
	})
}

func TestNothingGoesToTelegramWithoutAGroup(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	sold := tests.Deal(t, client, workspace, owner, "Licences", 5_000, nil)
	alerts := notificationtest.New(client)

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals/"+sold.ID.String()+"/outcome"), url.Values{"outcome": {"lost"}, "lost_reason": {"Price"}}).
		AssertRedirectContains("/")

	alerts.AssertNothingSent()
}

func TestHandingADealToSomeoneEmailsThem(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	stageID := tests.Stages(t, client, workspace)[0].ID.String()
	emails := mailtest.New(client)

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals"), url.Values{
			"title":             {"Fleet tracking"},
			"pipeline_stage_id": {stageID},
			"owner_id":          {seller.ID.String()},
		}).
		AssertRedirectContains("/")

	emails.AssertQueued(func(m mails.DealAssignedEmail, email mail.QueuedEmail) bool {
		return email.HasTo(seller.Email) && email.Subject == "You now own Fleet tracking"
	})

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals"), url.Values{"title": {"My own deal"}, "pipeline_stage_id": {stageID}}).
		AssertRedirectContains("/")

	emails.AssertQueuedTimes[mails.DealAssignedEmail](1)
}

func TestTheDigestListsOverdueAndTodayForEachAssignee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	emails := mailtest.New(client)

	location, err := time.LoadLocation(workspace.Timezone)
	if err != nil {
		t.Fatal(err)
	}
	now := date.Now(client.Context())
	local := now.In(location)
	startOfToday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)

	tests.Scoped(t, client, workspace, func(ctx context.Context) (struct{}, error) {
		for subject, due := range map[string]time.Time{
			"Overdue call": now.Add(-30 * time.Hour),
			"Today's demo": startOfToday.Add(23 * time.Hour),
			"Next week":    now.AddDate(0, 0, 7),
		} {
			task := models.Activity{
				WorkspaceID: workspace.ID,
				Kind:        models.ActivityTask,
				Subject:     subject,
				DueAt:       new(due),
				AssigneeID:  &owner.ID,
				CreatorID:   owner.ID,
			}
			if err := model.Create(ctx, &task); err != nil {
				return struct{}{}, err
			}
		}

		return struct{}{}, nil
	})

	sent, err := notifications.TaskDigests(client.Context(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 1 {
		t.Errorf("%d digests were sent, want 1", sent)
	}

	emails.AssertQueued(func(m mails.TaskDigestEmail, email mail.QueuedEmail) bool {
		hasToday, hasNextWeek := false, false
		for _, task := range m.Today {
			hasToday = hasToday || task.Subject == "Today's demo"
			hasNextWeek = hasNextWeek || task.Subject == "Next week"
		}

		return email.HasTo(owner.Email) && len(m.Overdue) == 1 && hasToday && !hasNextWeek
	})
}

func TestTelegramMessagesAreSentAsHTMLWithLinkButtons(t *testing.T) {
	client := withTelegram(t)
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.JSON(map[string]any{"ok": true}))

	message := telegram.Titled("🏆", "Deal won").
		Headline("Tills & printers").
		Figure("Value", "Ksh 54,000").
		Button("Open deal", "https://crm.noria.co.ke/deals/1")

	if err := telegram.DeliverDirect(client.Context(), "-1001234567890", message); err != nil {
		t.Fatal(err)
	}

	http.AssertSent(func(req *httpclienttest.Request) bool {
		body := req.Data()
		text, _ := body["text"].(string)

		return req.URL == "https://api.telegram.org/bot-redacted/sendMessage" &&
			body["chat_id"] == "-1001234567890" &&
			body["parse_mode"] == "HTML" &&
			strings.Contains(text, "<b>Tills &amp; printers</b>") &&
			at(body, "reply_markup", "inline_keyboard", 0, 0, "text") == "Open deal"
	})
}

func sentTelegram(t *testing.T, messages ...telegram.Message) []map[string]any {
	t.Helper()

	client := withTelegram(t)
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.JSON(map[string]any{"ok": true}))
	for _, message := range messages {
		if err := telegram.DeliverDirect(client.Context(), "-1001234567890", message); err != nil {
			t.Fatal(err)
		}
	}
	http.AssertSentCount(len(messages))

	bodies := []map[string]any{}
	for _, request := range http.Sent() {
		bodies = append(bodies, request.Data())
	}

	return bodies
}

func TestTelegramTextIsEscapedAndKeepsItsStructure(t *testing.T) {
	body := sentTelegram(t, telegram.Titled("🏆", "Deal won").
		Headline("Tills <& printers>").
		Figure("Value", "Ksh 54,000").
		Field("Partner", `Savannah "Systems"`))[0]

	want := "🏆 <b>Deal won</b>\n\n<b>Tills &lt;&amp; printers&gt;</b>\nValue: <code>Ksh 54,000</code>\nPartner: Savannah &quot;Systems&quot;"
	if body["text"] != want {
		t.Errorf("text = %q, want %q", body["text"], want)
	}
}

func TestLocalLinksBecomeTextBecauseTelegramRefusesThemAsButtons(t *testing.T) {
	sent := sentTelegram(t,
		telegram.Titled("🏆", "Deal won").Button("Open deal", "http://localhost:8600/deals/1"),
		telegram.Titled("🏆", "Deal won").Button("Open deal", "https://crm.noria.co.ke/deals/1"),
	)
	local, public := sent[0], sent[1]

	if _, has := local["reply_markup"]; has {
		t.Errorf("local keyboard = %v, want none", local["reply_markup"])
	}
	if text, _ := local["text"].(string); !strings.HasSuffix(text, `<a href="http://localhost:8600/deals/1">Open deal</a>`) {
		t.Errorf("local text = %q, want it to end with the link", text)
	}

	if at(public, "reply_markup", "inline_keyboard", 0, 0, "url") != "https://crm.noria.co.ke/deals/1" {
		t.Errorf("public keyboard = %v", public["reply_markup"])
	}
	if text, _ := public["text"].(string); strings.Contains(text, "<a href") {
		t.Errorf("public text = %q, want no inline link", text)
	}
}

func TestOnlyTheButtonsTelegramAcceptsStayButtons(t *testing.T) {
	message := telegram.Titled("🔔", "Many links").Button(strings.Repeat("x", 65), "https://crm.noria.co.ke/a")
	for index := range 11 {
		message = message.Button("Link "+strconv.Itoa(index), "https://crm.noria.co.ke/b")
	}

	body := sentTelegram(t, message)[0]
	text, _ := body["text"].(string)
	if keyboard, _ := at(body, "reply_markup", "inline_keyboard").([]any); len(keyboard) != 10 {
		t.Errorf("%d buttons, want 10", len(keyboard))
	}
	if !strings.Contains(text, strings.Repeat("x", 65)) {
		t.Error("the long label is missing from the text")
	}
	if !strings.Contains(text, ">Link 10</a>") {
		t.Error("the eleventh link is missing from the text")
	}
}

func TestARefusalNamesTelegramsReasonAndNeverTheToken(t *testing.T) {
	client := withTelegram(t)
	httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.NewSequence(
		httpclienttest.JSON(map[string]any{"ok": false, "description": "Bad Request: chat not found"}).WithStatus(400),
		httpclienttest.FailedConnection(),
	))

	err := telegram.DeliverDirect(client.Context(), "-100999", telegram.Titled("🔔", "Test"))
	if err == nil {
		t.Fatal("the refusal returned no error")
	}
	if text := err.Error(); !strings.Contains(text, "chat not found") || strings.Contains(text, "secret-token") {
		t.Errorf("the refusal says %q", text)
	}

	offline := telegram.DeliverDirect(client.Context(), "-100999", telegram.Titled("🔔", "Test"))
	if offline == nil {
		t.Fatal("the failed connection returned no error")
	}
	if strings.Contains(offline.Error(), "secret-token") {
		t.Errorf("the failed connection says %q", offline.Error())
	}
}

func TestEmailGoesToReachWithAKeyThatSurvivesRetries(t *testing.T) {
	client := withReach(t)
	user := client.Create(factories.User)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.NewSequence(httpclienttest.Status(503), accepted()))

	welcome := mails.WelcomeEmail{
		Name:      "Wanjiku",
		Email:     user.Email,
		Workspace: "Noria Technologies",
		URL:       "https://crm.noria.co.ke/",
	}
	if err := mail.Use("reach").To(mail.Addr(user.Email, user.Name)).Send(client.Context(), welcome); err != nil {
		t.Fatal(err)
	}

	http.AssertSentCount(2)
	requests := http.Sent()
	first, second := requests[0].Header.Get("Idempotency-Key"), requests[1].Header.Get("Idempotency-Key")
	if first != second {
		t.Errorf("the retry used the key %q, then %q", first, second)
	}
	if !strings.HasPrefix(first, "crm:email:") || !strings.HasSuffix(first, ":0") {
		t.Errorf("the key is %q", first)
	}

	body := requests[1].Data()
	html, _ := body["html"].(string)
	_, hasText := body["text"].(string)
	_, sensitive := body["sensitive"]
	switch {
	case requests[1].URL != "https://reach.test/v1/messages":
		t.Errorf("the request went to %s", requests[1].URL)
	case !requests[1].HasHeader("Authorization", "Bearer reach_test_secret"):
		t.Error("the request has no bearer token")
	case body["channel"] != "email",
		body["to"] != strings.ToLower(user.Email),
		body["from"] != "crm@noria.co.ke",
		body["from_name"] != "Noria CRM",
		body["subject"] != "Welcome to Noria CRM",
		!strings.Contains(html, "Wanjiku"),
		!hasText,
		sensitive:
		t.Errorf("the body is %v", body)
	}
}

func TestEmailToReachCarriesOnlyHeadersThatCannotAddRecipients(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", accepted())

	message := mail.Message{
		Subject: "Your weekly digest",
		Text:    "Three tasks are due today.",
		Headers: map[string]string{
			"List-Unsubscribe":            "<https://crm.noria.co.ke/unsubscribe>",
			"list-unsubscribe-post":       "List-Unsubscribe=One-Click",
			"X-Workspace":                 "acme",
			"Resent-Bcc":                  "someone@example.com",
			"Disposition-Notification-To": "someone@example.com",
		},
	}
	if err := mail.Use("reach").To(mail.Addr("amina@example.com", "Amina")).Send(client.Context(), message); err != nil {
		t.Fatal(err)
	}

	http.AssertSentCount(1)
	headers, _ := http.Sent()[0].Data()["headers"].(map[string]any)
	names := slices.Sorted(maps.Keys(headers))
	if want := []string{"List-Unsubscribe", "X-Workspace", "list-unsubscribe-post"}; !slices.Equal(names, want) {
		t.Errorf("the headers sent are %q, want %q", names, want)
	}
}

func TestSignInCodesResetsAndInvitationsAreSentAsSensitive(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", accepted())

	client.Post("/login/code", url.Values{"email": {"amina@example.com"}}).AssertRedirectContains("/")

	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {"baraka@example.com"}, "role": {"member"}}).
		AssertRedirectContains("/")

	var sensitive []string
	for _, request := range http.Sent() {
		if body := request.Data(); body["sensitive"] == true {
			subject, _ := body["subject"].(string)
			sensitive = append(sensitive, subject)
		}
	}

	hasCode, hasInvitation := false, false
	for _, subject := range sensitive {
		hasCode = hasCode || strings.HasSuffix(subject, "is your Noria CRM sign-in code")
		hasInvitation = hasInvitation || strings.Contains(subject, "invited you to Acme")
	}
	if !hasCode || !hasInvitation {
		t.Errorf("the sensitive subjects are %q", sensitive)
	}

	http.AssertNotSent(func(req *httpclienttest.Request) bool {
		subject, _ := req.Data()["subject"].(string)

		return strings.HasPrefix(subject, "Welcome") && req.Data()["sensitive"] == true
	})
}

func TestARefusalIsNotRetriedAndSaysWhy(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.JSON(map[string]any{
		"error": map[string]any{"code": "validation_error", "message": "to must be one bare email address", "request_id": "req_1"},
	}).WithStatus(422))

	_, err := reach.Send(client.Context(), reach.SMS(client.Context(), "+254712345678", "Hi", "test-1"))

	http.AssertSentCount(1)
	refused, ok := errors.AsType[*reach.Refused](err)
	if !ok || refused.Status != 422 {
		t.Fatalf("Send returned %v, want a 422 refusal", err)
	}
	if !strings.Contains(err.Error(), "to must be one bare email address") || strings.Contains(err.Error(), "reach_test_secret") {
		t.Errorf("the refusal says %q", err.Error())
	}
}

func TestBusyAndUnreachableReachIsRetriedWithTheSameKey(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.NewSequence(
		httpclienttest.FailedConnection(),
		httpclienttest.JSON(map[string]any{"error": map[string]any{"code": "request_in_progress", "message": "In progress"}}).WithStatus(409),
		accepted(),
	))

	started := date.Now(client.Context())
	sent, err := reach.Send(client.Context(), reach.SMS(client.Context(), "+254712345678", "Your code is 4829", "code-7").Sensitive())
	if err != nil {
		t.Fatalf("Send failed on the third try: %v", err)
	}

	if sent.ID != "01a2-reach-message" {
		t.Errorf("the accepted ID is %q", sent.ID)
	}
	http.AssertSentCount(3)
	for _, request := range http.Sent() {
		if !request.HasHeader("Idempotency-Key", "crm:sms:code-7") {
			t.Errorf("a retry used the key %q", request.Header.Get("Idempotency-Key"))
		}
	}
	if elapsed := date.Now(client.Context()).Sub(started); elapsed >= 5*time.Second {
		t.Errorf("the retries took %s", elapsed)
	}
}

func TestWhenReachStaysDownTheMessageWaitsInTheOutbox(t *testing.T) {
	client := withReach(t)
	httpclienttest.New(client).Respond("reach.test/*", httpclienttest.Status(503))
	queued := queuetest.New(client, queuetest.Only(reach.Outbox{}))

	if err := reach.Deliver(client.Context(), reach.SMS(client.Context(), "+254712345678", "Deal won", "alert-9")); err != nil {
		t.Fatal(err)
	}

	queued.AssertPushedTimes[reach.Outbox](1)
}

func TestTheOutboxSendsOnceReachIsBack(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.NewSequence(
		httpclienttest.Status(503),
		httpclienttest.Status(503),
		httpclienttest.Status(503),
		accepted(),
	))

	if err := reach.Deliver(client.Context(), reach.SMS(client.Context(), "+254712345678", "Deal won", "alert-10")); err != nil {
		t.Fatal(err)
	}

	http.AssertSentCount(4)
	for _, request := range http.Sent() {
		if !request.HasHeader("Idempotency-Key", "crm:sms:alert-10") {
			t.Errorf("a retry used the key %q", request.Header.Get("Idempotency-Key"))
		}
	}
}

func TestWorkspaceAlertsGoToReachWithLinkButtons(t *testing.T) {
	client := withReach(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	workspace = connectTelegram(t, client, workspace)
	http := httpclienttest.New(client).Respond("reach.test/*", accepted())

	message := telegram.Titled("🏆", "Deal won").
		Headline("Tills & printers").
		Button("Open deal", "https://crm.noria.co.ke/deals/1")
	if err := notifications.Alert(client.Context(), workspace, models.AlertDeals, message); err != nil {
		t.Fatal(err)
	}

	http.AssertSent(func(req *httpclienttest.Request) bool {
		body := req.Data()
		text, _ := body["text"].(string)

		return req.HasHeader("Idempotency-Key", "crm:telegram:"+message.Key) &&
			body["channel"] == "telegram" &&
			body["to"] == "-1001234567890" &&
			body["sender_id"] == "11111111-2222-3333-4444-555555555555" &&
			body["parse_mode"] == "HTML" &&
			body["disable_link_preview"] == true &&
			strings.Contains(text, "<b>Tills &amp; printers</b>") &&
			at(body, "buttons", 0, "text") == "Open deal" &&
			at(body, "buttons", 0, "url") == "https://crm.noria.co.ke/deals/1"
	})
}

func TestWithoutReachWorkspaceAlertsAreLoggedNotLost(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	workspace = connectTelegram(t, client, workspace)
	http := httpclienttest.New(client)

	if err := notifications.Alert(client.Context(), workspace, models.AlertDeals, telegram.Titled("🏆", "Deal won")); err != nil {
		t.Fatal(err)
	}

	http.AssertSentCount(0)
}

func TestDirectTelegramWorkspaceAlertsUseTheirConfiguredBot(t *testing.T) {
	requests := make(chan string, 2)
	bot := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.URL.Path
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer bot.Close()
	client := tests.New(t, laraveltest.Env(map[string]string{
		"TELEGRAM_API_URL": bot.URL, "TELEGRAM_WORKSPACE_BOT_TOKEN": "321:workspace-token",
		"TELEGRAM_ASSISTANT_BOT_TOKEN": "123:assistant-token", "REACH_KEY": "reach-test-key", "REACH_URL": bot.URL,
	}))
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	workspace = connectTelegram(t, client, workspace)
	if err := notifications.Alert(client.Context(), workspace, models.AlertDeals, telegram.Titled("🏆", "Deal won")); err != nil {
		t.Fatal(err)
	}
	select {
	case path := <-requests:
		if path != "/bot321:workspace-token/sendMessage" {
			t.Fatalf("request used unexpected path %q", path)
		}
	default:
		t.Fatal("workspace alert did not reach the direct bot")
	}
}

func TestASignInCodeFallsBackWhenReachIsUnreachable(t *testing.T) {
	client := withReachAndAFallback(t)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.FailedConnection())
	queued := queuetest.New(client, queuetest.Only(reach.Outbox{}))

	client.Post("/login/code", url.Values{"email": {"amina@example.com"}}).AssertRedirectContains("/")

	http.AssertSentCount(1)
	queued.AssertNothingPushed()
}

func TestSESSignInFallsBackToSensitiveReachMail(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MAIL_MAILER": "", "MAIL_SIGNIN_FALLBACK": "reach_signin",
		"AWS_DEFAULT_REGION": "us-east-1", "AWS_ACCESS_KEY_ID": "test", "AWS_SECRET_ACCESS_KEY": "test",
		"AWS_ENDPOINT_URL_SESV2": "https://ses.test", "REACH_URL": "https://reach.test", "REACH_KEY": "test",
	}))
	http := httpclienttest.New(client).
		Respond("ses.test/*", httpclienttest.NewSequence(httpclienttest.JSON(map[string]string{"MessageId": "accepted"}), httpclienttest.Status(503))).
		Respond("reach.test/*", accepted())
	queued := queuetest.New(client, queuetest.Only(reach.Outbox{}))

	client.NewBrowser().Post("/login/code", url.Values{"email": {"amina@example.com"}}).AssertRedirectContains("/")
	http.AssertSentCount(1)
	client.NewBrowser().Post("/login/code", url.Values{"email": {"kamau@example.com"}}).AssertRedirectContains("/")
	http.AssertSentCount(3)
	http.AssertSent(func(req *httpclienttest.Request) bool {
		body := req.Data()
		return strings.HasPrefix(req.URL, "https://reach.test/") && body["to"] == "kamau@example.com" && body["sensitive"] == true
	})
	queued.AssertNothingPushed()
}

func TestWhatsappTemplatesCarryTheirBodyParameters(t *testing.T) {
	client := withReach(t)
	http := httpclienttest.New(client).Respond("reach.test/*", accepted())

	outgoing := reach.WhatsAppTemplate(client.Context(), "+254712345678", "deal_won", "en", []string{"Tills", "Ksh 54,000"}, "deal-won-1")
	if _, err := reach.Send(client.Context(), outgoing); err != nil {
		t.Fatal(err)
	}

	http.AssertSent(func(req *httpclienttest.Request) bool {
		body := req.Data()

		return req.HasHeader("Idempotency-Key", "crm:whatsapp:deal-won-1") &&
			body["channel"] == "whatsapp" &&
			at(body, "template", "name") == "deal_won" &&
			at(body, "template", "language", "code") == "en" &&
			at(body, "template", "components", 0, "parameters", 1, "text") == "Ksh 54,000"
	})
}

func TestTheTelegramTestPostsToTheSavedChat(t *testing.T) {
	client := withTelegram(t)
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.NewSequence(
		httpclienttest.JSON(map[string]any{"ok": true}),
		httpclienttest.JSON(map[string]any{"ok": false, "description": "Bad Request: chat not found"}).WithStatus(400),
	))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&member).Post("/telegram-test", nil).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").Post("/telegram-test", nil).AssertInvalid("telegram_chat")
	http.AssertNothingSent()

	connectTelegram(t, client, workspace)
	client.ActingAs(&owner).From("/settings/workspace").Post("/telegram-test", nil).AssertRedirectBack().AssertValid()
	http.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)

		return req.URL == "https://api.telegram.org/bot-redacted/sendMessage" && body["chat_id"] == "-1001234567890"
	})

	client.ActingAs(&owner).From("/settings/workspace").Post("/telegram-test", nil).AssertInvalid("telegram_chat")
}

func TestEveryEmailPreviewRendersAndNoneInProduction(t *testing.T) {
	client := tests.New(t)
	index := client.Get("/dev/mail").AssertOK().Body
	names := regexp.MustCompile(`href="/dev/mail/([^"]+)"`).FindAllStringSubmatch(index, -1)
	if len(names) == 0 {
		t.Fatal("the preview index lists no emails")
	}
	for _, name := range names {
		client.Get("/dev/mail/" + name[1]).AssertOK().AssertSee("</html>")
	}
	client.Get("/dev/mail/nothing").AssertNotFound()

	production := tests.New(t, laraveltest.Env(map[string]string{"APP_ENV": "production", "APP_DEBUG": "false", "APP_URL": "http://example.com"}))
	production.Get("/dev/mail").AssertNotFound()
	production.Get("/dev/mail/" + names[0][1]).AssertNotFound()
}

func TestEmailsAlwaysIncludeAppOrWorkspaceNameInFromHeader(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"APP_NAME":          "Noria CRM",
		"MAIL_FROM_ADDRESS": "crm@noria.co.ke",
		"MAIL_FROM_NAME":    "",
	}))

	ctx := client.Context()
	appEmail, err := mail.Render(ctx, mails.Sample(ctx, "sign-in-code"))
	if err != nil {
		t.Fatalf("rendering sign-in-code: %v", err)
	}
	if appEmail.From.Name != "Noria CRM" || appEmail.From.Email != "crm@noria.co.ke" {
		t.Fatalf("app email From = %+v, want Noria CRM <crm@noria.co.ke>", appEmail.From)
	}

	wsEmail, err := mail.Render(ctx, mails.Sample(ctx, "quote"))
	if err != nil {
		t.Fatalf("rendering quote: %v", err)
	}
	if wsEmail.From.Name != "Noria Technologies via Noria CRM" || wsEmail.From.Email != "crm@noria.co.ke" {
		t.Fatalf("workspace email From = %+v, want Noria Technologies via Noria CRM <crm@noria.co.ke>", wsEmail.From)
	}

	raw, err := wsEmail.MIME(ctx)
	if err != nil {
		t.Fatalf("encoding MIME: %v", err)
	}
	if !strings.Contains(string(raw), `From: "Noria Technologies via Noria CRM" <crm@noria.co.ke>`) {
		t.Fatalf("MIME From header missing display name and address:\n%s", string(raw[:min(len(raw), 400)]))
	}

	sesClient := tests.New(t, laraveltest.Env(map[string]string{
		"APP_NAME":              "Noria CRM",
		"MAIL_MAILER":           "ses",
		"MAIL_FROM_ADDRESS":     "crm@noria.co.ke",
		"MAIL_FROM_NAME":        "",
		"AWS_DEFAULT_REGION":    "af-south-1",
		"AWS_ACCESS_KEY_ID":     "AKIAEXAMPLE",
		"AWS_SECRET_ACCESS_KEY": "secret-example",
	}))
	sesHTTP := httpclienttest.New(sesClient).Respond(
		"https://email.af-south-1.amazonaws.com/v2/email/outbound-emails",
		httpclienttest.JSON(map[string]string{"MessageId": "ses-test-1"}),
	)
	if err := mail.Use("ses").To(mail.Addr("buyer@example.com")).Send(sesClient.Context(), mails.Sample(sesClient.Context(), "quote")); err != nil {
		t.Fatalf("SES send: %v", err)
	}
	sesHTTP.AssertSent(func(req *httpclienttest.Request) bool {
		var body struct {
			FromEmailAddress string
		}
		_ = json.Unmarshal(req.Body, &body)
		return body.FromEmailAddress == `"Noria Technologies via Noria CRM" <crm@noria.co.ke>`
	})
}

func inAppNotices(t *testing.T, client *laraveltest.Client, workspace models.Workspace, user models.User) []models.Notification {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", user.ID).OrderBy("created_at").Get(ctx)
	})
}

func TestAHandedOverDealArrivesInTheAppAndOpensWhereItPoints(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]

	client.ActingAs(&owner).Post("/deals", url.Values{
		"title": {"Fleet tracking"}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {member.ID.String()},
	}).AssertRedirectContains("/deals/")
	emails.AssertQueuedTimes[mails.DealAssignedEmail](1)

	notices := inAppNotices(t, client, workspace, member)
	if len(notices) != 1 || notices[0].Kind != "deal_assigned" || !strings.Contains(notices[0].Title, "Fleet tracking") {
		t.Fatalf("notices = %+v", notices)
	}
	client.ActingAs(&member).Get("/tasks").AssertProp("unread", float64(1))
	client.ActingAs(&member).Get("/notifications").AssertInertia("notifications/Index").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("notifications", 1) })
	client.ActingAs(&owner).Post("/notifications/"+notices[0].ID.String()+"/reading", nil).AssertNotFound()

	client.WithoutRedirects().ActingAs(&member).Post("/notifications/"+notices[0].ID.String()+"/reading", nil).
		AssertRedirectContains("/workspaces/" + workspace.ID.String() + "/open?to=%2Fdeals%2F")
	client.ActingAs(&member).Get("/tasks").AssertProp("unread", float64(0))
	client.ActingAs(&member).GetJSON("/notifications/latest").AssertOK().AssertJSONCount("notifications", 1)
	client.ActingAs(&owner).GetJSON("/notifications/latest").AssertOK().AssertJSONCount("notifications", 0)

	client.ActingAs(&owner).From("/notifications").Delete("/notifications/" + notices[0].ID.String() + "/reading").AssertNotFound()
	client.ActingAs(&member).From("/notifications").Delete("/notifications/" + notices[0].ID.String() + "/reading").AssertRedirectBack()
	client.ActingAs(&member).Get("/tasks").AssertProp("unread", float64(1))
}

func TestEachPersonChoosesHowTheyHearAboutEachKind(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]
	handOver := func(title string) {
		client.ActingAs(&owner).Post("/deals", url.Values{
			"title": {title}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {member.ID.String()},
		}).AssertRedirectContains("/deals/")
	}

	client.ActingAs(&member).From("/account").Put("/notification-preferences", url.Values{"kind": {"deal_assigned"}, "in_app": {"1"}, "email": {"0"}}).
		AssertRedirectBack()
	handOver("In the app only")
	emails.AssertQueuedTimes[mails.DealAssignedEmail](0)
	if notices := inAppNotices(t, client, workspace, member); len(notices) != 1 {
		t.Fatalf("got %d notices, want 1", len(notices))
	}

	client.ActingAs(&member).From("/account").Put("/notification-preferences", url.Values{"kind": {"deal_assigned"}, "in_app": {"0"}, "email": {"1"}}).
		AssertRedirectBack()
	handOver("By email only")
	emails.AssertQueuedTimes[mails.DealAssignedEmail](1)
	if notices := inAppNotices(t, client, workspace, member); len(notices) != 1 {
		t.Fatalf("got %d notices after switching the app off, want still 1", len(notices))
	}

	client.ActingAs(&member).From("/account").Put("/notification-preferences", url.Values{"kind": {"task_digest"}, "in_app": {"1"}, "email": {"0"}}).
		AssertRedirectBack()
	client.ActingAs(&member).From("/account").Put("/notification-preferences", url.Values{"kind": {"gossip"}}).AssertInvalid("kind")
	client.ActingAs(&member).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("notifications", func(list []any) bool {
			for _, item := range list {
				entry := item.(map[string]any)
				if entry["kind"] == "task_digest" {
					return entry["in_app"] == false && entry["email"] == false
				}
			}
			return false
		})
	})
	client.ActingAs(&owner).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("notifications", func(list []any) bool { return list[0].(map[string]any)["email"] == true })
	})
}

func TestStalledDealsOverdueTasksAndDeclinedQuotesReachTheirPeople(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PipelineStage, error) {
		return stage, model.Update(ctx, &stage, db.Values{"rot_days": int16(3)})
	})
	deal := tests.Deal(t, client, workspace, member, "Quiet deal", 5_000, nil)
	client.ActingAs(&member).From("/tasks").Post("/timeline", url.Values{
		"kind": {"task"}, "subject": {"Send the proposal"}, "due_at": {client.Now().Add(24 * time.Hour).Format("2006-01-02T15:04")},
	}).AssertRedirectBackWithoutErrors()

	client.Travel(4 * 24 * time.Hour)
	if err := automations.DetectStalled(client.Context()); err != nil {
		t.Fatal(err)
	}
	kinds := func(user models.User) []string {
		var list []string
		for _, notice := range inAppNotices(t, client, workspace, user) {
			list = append(list, notice.Kind)
		}
		return list
	}
	if got := kinds(member); !slices.Contains(got, "deal_stalled") || !slices.Contains(got, "task_overdue") {
		t.Errorf("the member was told %v", got)
	}
	emails.AssertQueuedTimes[mails.NoticeEmail](0)

	quote := draftQuote(t, client, owner, workspace, deal)
	client.ActingAs(&owner).Post("/quotes/"+quote.ID.String()+"/lines", url.Values{"name": {"Setup"}, "quantity": {"1"}, "unit_price": {"5000"}})
	client.ActingAs(&owner).From("/quotes/"+quote.ID.String()).Post("/quotes/"+quote.ID.String()+"/sending", nil).AssertRedirectBack()
	token := tests.Scoped(t, client, workspace, func(ctx context.Context) (string, error) {
		sent, err := model.Find[models.Quote](ctx, quote.ID)
		return sent.PublicToken.Value, err
	})
	client.NewBrowser().From("/q/"+token).Post("/q/"+token, url.Values{"decision": {"decline"}, "reason": {"Too expensive"}}).AssertRedirectBack()
	for _, who := range []models.User{owner, member} {
		if got := kinds(who); !slices.Contains(got, "quote_answered") {
			t.Errorf("%s was not told the quote was declined: %v", who.Name, got)
		}
	}
}

func TestMentionsInANoteTellThePersonOnce(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	achieng := tests.MemberOf(t, client, workspace, models.RoleMember)
	baraka := tests.MemberOf(t, client, workspace, models.RoleMember)
	twin := tests.MemberOf(t, client, workspace, models.RoleMember)
	for user, name := range map[*models.User]string{&achieng: "Achieng Odhiambo", &baraka: "Baraka Otieno", &twin: "Baraka Mwangi"} {
		if err := model.Update(client.Context(), user, db.Values{"name": name}); err != nil {
			t.Fatal(err)
		}
	}
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)
	note := url.Values{"kind": {"note"}, "subject": {"Pricing"}, "body": {"@achieng can you call them? @baraka too."}, "deal_id": {deal.ID.String()}}

	client.ActingAs(&owner).From("/deals/"+deal.ID.String()).Post("/timeline", note).AssertRedirectBackWithoutErrors()
	notices := inAppNotices(t, client, workspace, achieng)
	if len(notices) != 1 || notices[0].Kind != "mention" || !strings.Contains(notices[0].Title, owner.Name) {
		t.Fatalf("achieng got %+v", notices)
	}
	if got := inAppNotices(t, client, workspace, baraka); len(got) != 0 {
		t.Errorf("an ambiguous @baraka told %d people", len(got))
	}
	emails.AssertQueuedTimes[mails.NoticeEmail](1)

	activity := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("subject", "Pricing").First(ctx)
	})
	note.Set("body", "@achieng can you call them? Adding @baraka.otieno.")
	client.ActingAs(&owner).From("/deals/"+deal.ID.String()).Put("/timeline/"+activity.ID.String(), note).AssertRedirectBackWithoutErrors()
	if got := inAppNotices(t, client, workspace, achieng); len(got) != 1 {
		t.Errorf("editing the note told achieng again: %d notices", len(got))
	}
	if got := inAppNotices(t, client, workspace, baraka); len(got) != 1 {
		t.Errorf("@baraka.otieno told baraka %d times, want 1", len(got))
	}
}

func TestReadNotificationsArePrunedAfterNinetyDays(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		read := date.Now(ctx)
		for _, notice := range []models.Notification{
			{WorkspaceID: workspace.ID, UserID: owner.ID, Kind: "deal_won", Title: "Read", URL: "/", ReadAt: &read},
			{WorkspaceID: workspace.ID, UserID: owner.ID, Kind: "deal_won", Title: "Unread", URL: "/"},
		} {
			if err := model.Create(ctx, &notice); err != nil {
				return 0, err
			}
		}
		return 2, nil
	})

	client.Travel(91 * 24 * time.Hour)
	if err := notifications.PruneNotifications(client.Context()); err != nil {
		t.Fatal(err)
	}
	if left := inAppNotices(t, client, workspace, owner); len(left) != 1 || left[0].Title != "Unread" {
		t.Errorf("after pruning, left = %+v", left)
	}
}

func TestNotificationsFromEveryWorkspaceReachThePersonWhereverTheyAre(t *testing.T) {
	client := tests.New(t)
	owner, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	boss, globex := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Scoped(t, client, globex, func(ctx context.Context) (models.Membership, error) {
		seat := models.Membership{WorkspaceID: globex.ID, UserID: owner.ID, Role: models.RoleMember}
		return seat, model.Create(ctx, &seat)
	})
	stage := tests.Stages(t, client, globex)[0]
	client.ActingAs(&boss).Post("/deals", url.Values{
		"title": {"Globex fleet"}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {owner.ID.String()},
	}).AssertRedirectContains("/deals/")
	tests.Scoped(t, client, acme, func(ctx context.Context) (models.Workspace, error) {
		return acme, tenancy.SwitchTo(ctx, owner.ID, acme.ID)
	})

	client.ActingAs(&owner).Get("/tasks").AssertProp("tenant.name", "Acme").AssertProp("unread", float64(1))
	client.ActingAs(&owner).Get("/notifications").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("notifications", 1).Equals("notifications.0.workspace", "Globex").Equals("workspaces", float64(2))
	})
	notice := inAppNotices(t, client, globex, owner)[0]
	client.WithoutRedirects().ActingAs(&owner).Post("/notifications/"+notice.ID.String()+"/reading", nil).
		AssertRedirectContains("/workspaces/" + globex.ID.String() + "/open")
	client.ActingAs(&owner).Get("/tasks").AssertProp("unread", float64(0))

	client.ActingAs(&boss).Post("/deals", url.Values{
		"title": {"Globex trucks"}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {owner.ID.String()},
	}).AssertRedirectContains("/deals/")
	client.ActingAs(&owner).From("/notifications").Post("/notifications/reading", nil).AssertRedirectBack()
	client.ActingAs(&owner).Get("/tasks").AssertProp("unread", float64(0))
}

func TestAMentionHandleDropsPunctuationFromTheName(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	brian := tests.MemberOf(t, client, workspace, models.RoleMember)
	if err := model.Update(client.Context(), &brian, db.Values{"name": "Brian O'Neill"}); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{
		"kind": {"note"}, "subject": {"Renewal"}, "body": {"Over to @brian.oneill for the renewal."},
	}).AssertRedirectBackWithoutErrors()

	if got := inAppNotices(t, client, workspace, brian); len(got) != 1 || got[0].Kind != "mention" {
		t.Errorf("Brian O'Neill got %+v", got)
	}
}

func routeTopics(t *testing.T, client *laraveltest.Client, workspace models.Workspace, topics db.Values) models.Workspace {
	t.Helper()

	if err := model.Update(client.Context(), &workspace, topics); err != nil {
		t.Fatal(err)
	}

	return workspace
}

func TestWorkspaceAlertsGoToTheTopicForTheirKind(t *testing.T) {
	client := withReach(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	workspace = routeTopics(t, client, connectTelegram(t, client, workspace), db.Values{"telegram_deals_topic": int32(4), "telegram_team_topic": int32(7)})
	http := httpclienttest.New(client).Respond("reach.test/*", accepted())

	won := telegram.Titled("🏆", "Deal won")
	automation := telegram.Titled("⚙️", "Follow up")
	for topic, message := range map[models.AlertTopic]telegram.Message{models.AlertDeals: won, models.AlertAutomations: automation} {
		if err := notifications.Alert(client.Context(), workspace, topic, message); err != nil {
			t.Fatal(err)
		}
	}

	http.AssertSent(func(req *httpclienttest.Request) bool {
		return req.HasHeader("Idempotency-Key", "crm:telegram:"+won.Key) && fmt.Sprint(req.Data()["thread_id"]) == "4"
	})
	http.AssertSent(func(req *httpclienttest.Request) bool {
		_, routed := req.Data()["thread_id"]

		return req.HasHeader("Idempotency-Key", "crm:telegram:"+automation.Key) && !routed
	})
}

func TestTopicsAreSavedFromALinkOrANumberAndKeptByOtherForms(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	save := func(values url.Values) *webtest.Response {
		form := url.Values{"name": {"Acme"}, "timezone": {"Africa/Nairobi"}, "telegram_chat": {"-1001234567890"}}
		for key, value := range values {
			form[key] = value
		}

		return client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).Put(tests.Path(workspace, "/settings/workspace"), form)
	}
	topics := func() []string {
		saved, err := model.Find[models.Workspace](client.Context(), workspace.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, topic := range models.AlertTopics() {
			out = append(out, fmt.Sprint(saved.TelegramThread(topic)))
		}

		return out
	}

	save(url.Values{
		"telegram_deals_topic":       {"https://t.me/c/1234567890/4/31"},
		"telegram_partners_topic":    {"5"},
		"telegram_commissions_topic": {"1"},
		"telegram_team_topic":        {""},
		"telegram_automations_topic": {"t.me/c/1234567890/8"},
	}).AssertValid()
	if got := strings.Join(topics(), ","); got != "4,5,0,0,8" {
		t.Fatalf("saved topics %s", got)
	}

	save(url.Values{"telegram_deals_topic": {"https://t.me/c/999999999/4/31"}}).AssertInvalid("telegram_deals_topic")
	save(url.Values{"telegram_partners_topic": {"the sales topic"}}).AssertInvalid("telegram_partners_topic")
	save(url.Values{"telegram_team_topic": {"0"}}).AssertInvalid("telegram_team_topic")
	save(url.Values{"tax_percent": {"16"}}).AssertValid()
	if got := strings.Join(topics(), ","); got != "4,5,0,0,8" {
		t.Fatalf("a form without the topics changed them: %s", got)
	}

	save(url.Values{"telegram_chat": {"-1009876543210"}, "telegram_deals_topic": {"https://t.me/c/9876543210/12/1"}}).AssertValid()
	if got := strings.Join(topics(), ","); got != "12,5,0,0,8" {
		t.Fatalf("topics after moving to another group %s", got)
	}

	save(url.Values{"telegram_chat": {"412345678"}, "telegram_deals_topic": {"7"}}).AssertValid()
	if got := strings.Join(topics(), ","); got != "0,0,0,0,0" {
		t.Fatalf("a personal chat kept group topics: %s", got)
	}
	saved, err := model.Find[models.Workspace](client.Context(), workspace.ID)
	if err != nil || saved.TelegramChat == nil || *saved.TelegramChat != "412345678" {
		t.Fatalf("personal chat = %v, %v", saved.TelegramChat, err)
	}
}

func TestTopicLinksMustPointIntoTheSavedGroup(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	save := func(chat, topic string) *webtest.Response {
		form := url.Values{"name": {"Acme"}, "timezone": {"Africa/Nairobi"}, "telegram_chat": {chat}, "telegram_deals_topic": {topic}}

		return client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).Put(tests.Path(workspace, "/settings/workspace"), form)
	}
	dealsTopic := func() int64 {
		saved, err := model.Find[models.Workspace](client.Context(), workspace.ID)
		if err != nil {
			t.Fatal(err)
		}

		return saved.TelegramThread(models.AlertDeals)
	}

	for topic, want := range map[string]int64{
		"  ":                                     0,
		"https://t.me/c/5735427700/1/3":          0,
		"https://t.me/c/5735427700/12/99?single": 12,
	} {
		save("-1005735427700", topic).AssertValid()
		if got := dealsTopic(); got != want {
			t.Errorf("topic %q saved as %d, want %d", topic, got, want)
		}
	}
	for _, topic := range []string{"-3", "99999999999", "https://example.com/c/5735427700/4/3", "https://t.me/c/5735427700"} {
		save("-1005735427700", topic).AssertInvalid("telegram_deals_topic")
	}

	save("@noria_sales", "https://t.me/noria_sales/6/40").AssertValid()
	if got := dealsTopic(); got != 6 {
		t.Errorf("public group topic = %d, want 6", got)
	}
	save("@noria_sales", "https://t.me/someone_else/6/40").AssertInvalid("telegram_deals_topic")
}

func sentThreads(t *testing.T, http *httpclienttest.Fake) []string {
	t.Helper()

	threads := []string{}
	for _, req := range http.Sent() {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		threads = append(threads, fmt.Sprint(body["chat_id"])+"#"+fmt.Sprint(body["message_thread_id"]))
	}

	return threads
}

func TestTheTelegramTestPostsIntoGeneralAndEveryMappedTopic(t *testing.T) {
	client := withTelegram(t)
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.NewSequence(
		httpclienttest.JSON(map[string]any{"ok": true}),
		httpclienttest.JSON(map[string]any{"ok": true}),
		httpclienttest.JSON(map[string]any{"ok": true}),
		httpclienttest.JSON(map[string]any{"ok": false, "description": "Bad Request: message thread not found"}).WithStatus(400),
	))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	routeTopics(t, client, connectTelegram(t, client, workspace), db.Values{"telegram_deals_topic": int32(4)})

	client.ActingAs(&owner).From("/settings/workspace").Post("/telegram-test", nil).AssertRedirectBack().AssertValid()
	if got := strings.Join(sentThreads(t, http), ","); got != "-1001234567890#<nil>,-1001234567890#4" {
		t.Fatalf("test messages went to %s, want General then topic 4", got)
	}

	client.ActingAs(&owner).From("/settings/workspace").Post("/telegram-test", nil).AssertInvalid("telegram_deals_topic")
}

func TestCrashAlertsGoToTheOpsTopic(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:secret-token",
		"TELEGRAM_API_URL":   "https://api.telegram.org",
		"TELEGRAM_OPS_CHAT":  "-1004327211663",
		"TELEGRAM_OPS_TOPIC": "7",
	}))
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.JSON(map[string]any{"ok": true}))

	client.Command("telegram:test").AssertSuccessful()
	if got := strings.Join(sentThreads(t, http), ","); got != "-1004327211663#7" {
		t.Fatalf("the ops message went to %s, want the ops topic 7", got)
	}
}

func TestTheSameFailureAlertsOpsOncePerCooldown(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:secret-token",
		"TELEGRAM_API_URL":   "https://api.telegram.org",
		"TELEGRAM_OPS_CHAT":  "-1004327211663",
	}))
	http := httpclienttest.New(client).Respond("api.telegram.org/*", httpclienttest.JSON(map[string]any{"ok": true}))

	failure := errors.New("the ledger is unbalanced: " + t.Name())
	telegram.ReportFailure(client.Context(), failure)
	telegram.ReportFailure(client.Context(), failure)
	client.Get("/up").AssertOK()

	http.AssertSentCount(1)
}

func TestTextAlertsStayOffUntilTheWorkspaceAndThePersonTurnThemOn(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"REACH_KEY": "reach_test_key", "REACH_URL": "https://reach.example.com", "REACH_WHATSAPP_ALERT_TEMPLATE": "crm_alert",
	}))
	sent := httpclienttest.New(client).Respond("reach.example.com/v1/messages", httpclienttest.JSON(map[string]any{
		"id": "rm_1", "status": "queued",
	}).WithStatus(202))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	silent := tests.MemberOf(t, client, workspace, models.RoleMember)
	if err := model.Update(client.Context(), &member, db.Values{"phone": "+254729448449"}); err != nil {
		t.Fatal(err)
	}
	stage := tests.Stages(t, client, workspace)[0]
	handOver := func(to models.User, title string) {
		client.ActingAs(&owner).Post("/deals", url.Values{
			"title": {title}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {to.ID.String()},
		}).AssertRedirectContains("/deals/")
	}
	texted := func(channel, phone string) func(*httpclienttest.Request) bool {
		return func(req *httpclienttest.Request) bool {
			var body map[string]any
			_ = json.Unmarshal(req.Body, &body)
			return body["channel"] == channel && body["to"] == phone
		}
	}
	choose := func(who models.User, sms, whatsapp string) {
		client.ActingAs(&who).From("/account").Put("/notification-preferences", url.Values{
			"kind": {"deal_assigned"}, "in_app": {"1"}, "email": {"1"}, "sms": {sms}, "whatsapp": {whatsapp},
		}).AssertRedirectBack()
	}

	handOver(member, "Nothing texted by default")
	sent.AssertNotSent(texted("sms", "+254729448449"))

	choose(member, "1", "1")
	choose(silent, "1", "1")
	handOver(member, "The workspace has not turned texts on")
	sent.AssertNotSent(texted("sms", "+254729448449"))
	client.ActingAs(&member).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("text_channels.sms", false).Equals("text_channels.whatsapp", false)
	})

	client.ActingAs(&member).From("/settings/workspace").PutJSON("/text-alerts", map[string]bool{"sms": true}).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/text-alerts", map[string]bool{"sms": true, "whatsapp": true}).AssertRedirect("/settings/workspace")
	client.AssertDatabaseHas("workspaces", db.Values{"id": workspace.ID, "sms_alerts": true, "whatsapp_alerts": true})

	handOver(member, "Fleet tracking")
	sent.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		text := fmt.Sprint(body["text"])
		return body["channel"] == "sms" && body["to"] == "+254729448449" &&
			strings.HasPrefix(text, "Acme: ") && strings.Contains(text, "Fleet tracking") && strings.Contains(text, "/workspaces/"+workspace.ID.String()+"/open")
	})
	sent.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		template, _ := body["template"].(map[string]any)
		return body["channel"] == "whatsapp" && body["to"] == "+254729448449" && template != nil && template["name"] == "crm_alert"
	})
	client.ActingAs(&member).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("text_channels.sms", true).Equals("text_channels.whatsapp", true)
	})

	handOver(silent, "No phone, no text")
	client.ActingAs(&silent).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("text_channels.sms", false)
	})

	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/text-alerts", map[string]bool{"sms": false}).AssertRedirect("/settings/workspace")
	client.AssertDatabaseHas("workspaces", db.Values{"id": workspace.ID, "sms_alerts": false, "whatsapp_alerts": true})
}

func TestWhatsAppAlertsWaitForAnApprovedTemplate(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/text-alerts", map[string]bool{"whatsapp": true}).AssertInvalid("whatsapp")
	client.AssertDatabaseHas("workspaces", db.Values{"id": workspace.ID, "whatsapp_alerts": false})
	client.ActingAs(&owner).Get("/settings/workspace").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("messaging.whatsapp_ready", false).Equals("workspace.sms_alerts", false)
	})
}
