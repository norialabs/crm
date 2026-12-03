package feature_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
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

	"app/actions"
	"app/database/factories"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/reach"
	"app/telegram"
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
		"MAIL_FROM_ADDRESS":     "hello@noria.co.ke",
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
		"name":                  {"Baraka"},
		"password":              {"a-long-passphrase"},
		"password_confirmation": {"a-long-passphrase"},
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
		"token":                 {token},
		"email":                 {user.Email},
		"password":              {"a-brand-new-passphrase"},
		"password_confirmation": {"a-brand-new-passphrase"},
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

		return req.URL == "https://api.telegram.org/bot123:secret-token/sendMessage" &&
			body["chat_id"] == "-1001234567890" &&
			body["parse_mode"] == "HTML" &&
			strings.Contains(text, "<b>Tills &amp; printers</b>") &&
			at(body, "reply_markup", "inline_keyboard", 0, 0, "text") == "Open deal"
	})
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
		body["from"] != "hello@noria.co.ke",
		body["from_name"] != "Noria CRM",
		body["subject"] != "Welcome to Noria CRM",
		!strings.Contains(html, "Wanjiku"),
		!hasText,
		sensitive:
		t.Errorf("the body is %v", body)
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
	if err := notifications.Alert(client.Context(), workspace, message); err != nil {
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

	if err := notifications.Alert(client.Context(), workspace, telegram.Titled("🏆", "Deal won")); err != nil {
		t.Fatal(err)
	}

	http.AssertSentCount(0)
}

func TestASignInCodeFallsBackWhenReachIsUnreachable(t *testing.T) {
	client := withReachAndAFallback(t)
	http := httpclienttest.New(client).Respond("reach.test/*", httpclienttest.FailedConnection())
	queued := queuetest.New(client, queuetest.Only(reach.Outbox{}))

	client.Post("/login/code", url.Values{"email": {"amina@example.com"}}).AssertRedirectContains("/")

	http.AssertSentCount(1)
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
	client.ActingAs(&owner).From("/settings").Post("/telegram-test", nil).AssertInvalid("telegram_chat")
	http.AssertNothingSent()

	connectTelegram(t, client, workspace)
	client.ActingAs(&owner).From("/settings").Post("/telegram-test", nil).AssertRedirectBack().AssertValid()
	http.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)

		return req.URL == "https://api.telegram.org/bot123:secret-token/sendMessage" && body["chat_id"] == "-1001234567890"
	})

	client.ActingAs(&owner).From("/settings").Post("/telegram-test", nil).AssertInvalid("telegram_chat")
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
