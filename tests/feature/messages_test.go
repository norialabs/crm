package feature_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"

	"app/actions"
	"app/jobs"
	"app/mails"
	"app/models"
	"app/tests"
)

func reachSecret(t *testing.T, client *laraveltest.Client, workspace models.Workspace) string {
	t.Helper()
	if err := model.Update(client.Context(), &workspace, db.Values{"reach_signing_secret": "whsec_reach"}); err != nil {
		t.Fatal(err)
	}

	return "whsec_reach"
}

func TestInboundWhatsAppCreatesTheContactAndLinksLaterMessages(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	secret := reachSecret(t, client, workspace)
	body := func(from, id, text string) []byte {
		encoded, _ := json.Marshal(map[string]any{
			"id": "evt_" + id, "object": "event", "type": "message.received", "created_at": client.Now(),
			"data": map[string]any{"id": id, "channel": "whatsapp", "direction": "inbound", "from": from, "from_name": "Baraka", "text": text},
		})
		return encoded
	}
	send := func(payload []byte, signature string) int {
		return client.WithHeader("Reach-Signature", signature).PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).Status
	}
	sign := func(payload []byte) string {
		timestamp := fmt.Sprint(client.Now().Unix())
		return "t=" + timestamp + ",v1=" + jobs.Sign(secret, timestamp, string(payload))
	}

	first := body("+254712345678", "m1", "Hi, I'd like a demo")
	if status := send(first, "t=1,v1=bad"); status != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d", status)
	}
	if status := send(first, sign(first)); status != http.StatusNoContent {
		t.Fatalf("status = %d", status)
	}
	send(first, sign(first))

	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if contact.FirstName != "Baraka" || contact.Phone == nil {
		t.Fatalf("contact = %+v", contact)
	}

	deal := tests.Deal(t, client, workspace, owner, "Demo", 1_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return deal, model.Update(ctx, &deal, db.Values{"contact_id": contact.ID})
	})

	second := body("0712 345 678", "m2", "Is Tuesday fine?")
	send(second, sign(second))

	stored := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).OrderBy("created_at").Get(ctx)
	})
	if len(stored) != 2 {
		t.Fatalf("stored %d messages, want 2 (the retry must not duplicate)", len(stored))
	}
	if stored[1].ContactID == nil || *stored[1].ContactID != contact.ID || stored[1].DealID == nil || *stored[1].DealID != deal.ID {
		t.Errorf("second message links contact %v deal %v", stored[1].ContactID, stored[1].DealID)
	}
	if history := tests.Events(t, client, workspace, stored[0].ID); len(history) != 1 || history[0].Type != "message.received" {
		t.Errorf("events = %+v", history)
	}

	client.WithHeader("Reach-Signature", sign(first)).PostBody("/hooks/reach/"+client.Now().Format("x"), "application/json", first).AssertNotFound()
}

func TestSendingAWhatsAppGoesThroughReachAndTracksDelivery(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"REACH_KEY": "reach_test_key", "REACH_URL": "https://reach.example.com"}))
	sent := httpclienttest.New(client).Respond("reach.example.com/v1/messages", httpclienttest.JSON(map[string]any{
		"id": "rm_1", "status": "queued",
	}).WithStatus(202))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	secret := reachSecret(t, client, workspace)
	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		phone := "+254700000001"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Zawadi", Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/messages"), url.Values{
		"channel": {"whatsapp"}, "body": {"Habari Zawadi, the proposal is ready."},
	}).AssertRedirectBack()

	sent.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		return body["channel"] == "whatsapp" && body["to"] == "+254700000001" && strings.HasPrefix(fmt.Sprint(body["text"]), "Habari")
	})

	message := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if message.Status != models.MessageSent || message.ExternalID == nil || *message.ExternalID != "rm_1" {
		t.Fatalf("message = %s %v", message.Status, message.ExternalID)
	}

	payload, _ := json.Marshal(map[string]any{
		"id": "evt_2", "type": "message.delivered", "created_at": client.Now(),
		"data": map[string]any{"id": "rm_1", "reference": message.ID.String(), "channel": "whatsapp"},
	})
	timestamp := fmt.Sprint(client.Now().Unix())
	client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
		PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

	delivered := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if delivered.Status != models.MessageDelivered {
		t.Errorf("status = %s, want delivered", delivered.Status)
	}
}

func TestEmailWithoutAMailboxGoesOutWithAReplyToTheSender(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/messages"), url.Values{
		"channel": {"email"}, "body": {"See attached."},
	}).AssertInvalid("subject")
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/messages"), url.Values{
		"channel": {"email"}, "subject": {"Your proposal"}, "body": {"Here it is."},
	}).AssertRedirectBack()

	emails.AssertQueued(func(m mails.MessageEmail, email mail.QueuedEmail) bool {
		return email.HasTo("achieng@client.co.ke") && m.ReplyTo == owner.Email && m.Subject == "Your proposal"
	})
}

func TestMailboxSyncKeepsOnlyMailWithContactsAndImportsMeetings(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	encode := func(text string) string { return base64.URLEncoding.EncodeToString([]byte(text)) }
	message := func(id, from, to, subject string) map[string]any {
		return map[string]any{
			"id": id, "threadId": "t-" + id, "snippet": subject, "internalDate": fmt.Sprint(client.Now().UnixMilli()),
			"payload": map[string]any{
				"mimeType": "text/plain",
				"headers":  []map[string]string{{"name": "From", "value": from}, {"name": "To", "value": to}, {"name": "Subject", "value": subject}},
				"body":     map[string]string{"data": encode("Body of " + subject)},
			},
		}
	}

	httpclienttest.New(client).
		Respond("gmail.googleapis.com/gmail/v1/users/me/messages/g1*", httpclienttest.JSON(message("g1", "Achieng <achieng@client.co.ke>", "me@acme.co.ke", "Pricing question"))).
		Respond("gmail.googleapis.com/gmail/v1/users/me/messages/g2*", httpclienttest.JSON(message("g2", "news@shop.example", "me@acme.co.ke", "Weekend sale"))).
		Respond("gmail.googleapis.com/gmail/v1/users/me/messages*", httpclienttest.JSON(map[string]any{"messages": []map[string]string{{"id": "g1"}, {"id": "g2"}}})).
		Respond("www.googleapis.com/calendar/v3/calendars/primary/events*", httpclienttest.JSON(map[string]any{"items": []map[string]any{{
			"id": "e1", "status": "confirmed", "summary": "Pricing call",
			"start":     map[string]string{"dateTime": client.Now().Add(-2 * time.Hour).Format(time.RFC3339)},
			"end":       map[string]string{"dateTime": client.Now().Add(-1 * time.Hour).Format(time.RFC3339)},
			"attendees": []map[string]string{{"email": "achieng@client.co.ke"}, {"email": "me@acme.co.ke"}},
		}}}))

	expires := client.Now().Add(time.Hour)
	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MailboxConnection, error) {
		connection := models.MailboxConnection{
			WorkspaceID: workspace.ID, UserID: owner.ID, Provider: "google", Email: "me@acme.co.ke",
			AccessToken: crypt.NewEncrypted("token"), ExpiresAt: &expires,
		}
		return connection, model.Create(ctx, &connection)
	})

	if err := jobs.SyncConnection(client.Context(), connection); err != nil {
		t.Fatal(err)
	}

	messages := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(messages) != 1 || *messages[0].Subject != "Pricing question" || *messages[0].ContactID != contact.ID || messages[0].Direction != "inbound" {
		t.Fatalf("messages = %+v", messages)
	}

	meetings := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityMeeting).Get(ctx)
	})
	if len(meetings) != 1 || meetings[0].Subject != "Pricing call" || meetings[0].CompletedAt == nil {
		t.Fatalf("meetings = %+v", meetings)
	}

	if err := jobs.SyncConnection(client.Context(), connection); err != nil {
		t.Fatal(err)
	}
	again := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityMeeting).Count(ctx)
	})
	if again != 1 {
		t.Errorf("a second sync made %d meetings, want 1", again)
	}
}

func TestConnectingAMailboxStoresItOnceAndSyncsIt(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"GOOGLE_CLIENT_ID": "client-id", "GOOGLE_CLIENT_SECRET": "client-secret"}))
	queued := queuetest.New(client)
	httpclienttest.New(client).
		Respond("oauth2.googleapis.com/token", httpclienttest.JSON(map[string]any{"access_token": "access", "refresh_token": "refresh", "expires_in": 3600})).
		Respond("gmail.googleapis.com/gmail/v1/users/me/profile", httpclienttest.JSON(map[string]any{"emailAddress": "Me@Acme.co.ke"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	browser := client.NewBrowser().ActingAs(&owner)
	connect := func() string {
		t.Helper()
		location, err := url.Parse(browser.WithoutRedirects().Get("/mailboxes/google/connect").AssertRedirectContains("accounts.google.com").Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}

		return location.Query().Get("state")
	}

	connect()
	browser.Get("/mailboxes/callback?state=forged&code=abc").AssertOK()
	client.AssertDatabaseCount("mailbox_connections", 0)

	browser.WithoutRedirects().Get("/mailboxes/callback?state=" + connect() + "&code=abc").AssertRedirect("/account")
	browser.WithoutRedirects().Get("/mailboxes/callback?state=" + connect() + "&code=abc").AssertRedirect("/account")

	connections := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.MailboxConnection, error) {
		return model.Query[models.MailboxConnection]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(connections) != 1 || connections[0].Email != "me@acme.co.ke" || connections[0].Status != "active" {
		t.Fatalf("connections = %+v, want one active me@acme.co.ke", connections)
	}
	queued.AssertPushed(func(job queuetest.Job[jobs.SyncMailbox]) bool { return job.Job.ConnectionID == connections[0].ID })

	browser.Get("/mailboxes/microsoft/connect").AssertNotFound()
}

func TestOnlyTheOwnerOfAMailboxSyncsOrDisconnectsIt(t *testing.T) {
	client := tests.New(t)
	queued := queuetest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	colleague := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MailboxConnection, error) {
		connection := models.MailboxConnection{
			WorkspaceID: workspace.ID, UserID: owner.ID, Provider: "google", Email: "me@acme.co.ke", AccessToken: crypt.NewEncrypted("token"),
		}
		return connection, model.Create(ctx, &connection)
	})
	path := "/mailboxes/" + connection.ID.String()

	client.ActingAs(&colleague).Post(path+"/sync", nil).AssertNotFound()
	client.ActingAs(&colleague).Delete(path).AssertNotFound()
	queued.AssertNothingPushed()

	client.ActingAs(&owner).From("/account").Post(path+"/sync", nil).AssertRedirectBack()
	queued.AssertPushed(func(job queuetest.Job[jobs.SyncMailbox]) bool { return job.Job.ConnectionID == connection.ID })

	client.ActingAs(&owner).From("/account").Delete(path).AssertRedirectBack()
	gone := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MailboxConnection, error) {
		return model.Find[models.MailboxConnection](ctx, connection.ID)
	})
	if gone.DeletedAt == nil || gone.AccessToken.Value != "" || gone.RefreshToken != nil {
		t.Errorf("a disconnected mailbox keeps deleted_at = %v and its tokens", gone.DeletedAt)
	}
	client.ActingAs(&owner).Post(path+"/sync", nil).AssertNotFound()
}

func TestTheReachSecretIsSetByManagersAndStoredEncrypted(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&member).Put("/messaging", url.Values{"reach_signing_secret": {"whsec_new"}}).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").Put("/messaging", url.Values{"reach_signing_secret": {" whsec_new "}}).AssertRedirectBack()

	saved, _ := model.Find[models.Workspace](client.Context(), workspace.ID)
	if saved.ReachSigningSecret == nil || saved.ReachSigningSecret.Value != "whsec_new" {
		t.Fatalf("reach secret = %v, want whsec_new", saved.ReachSigningSecret)
	}
	raw, err := db.SelectOne[string](client.Context(), "SELECT reach_signing_secret FROM workspaces WHERE id = ?", workspace.ID)
	if err != nil || strings.Contains(raw, "whsec_new") {
		t.Errorf("the stored secret is readable: %q, %v", raw, err)
	}
	client.ActingAs(&owner).Get("/settings/workspace").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("messaging.has_reach_secret", true).Missing("messaging.reach_signing_secret")
	})
}

func TestTheInboxShowsOnlyMessagesOnRecordsThePersonCanSee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mine := tests.Deal(t, client, workspace, member, "Mine", 1_000, nil)
	theirs := tests.Deal(t, client, workspace, owner, "Theirs", 1_000, nil)
	message := func(deal models.Deal, channel models.Channel, direction, subject string) {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			message := models.Message{
				WorkspaceID: workspace.ID, Channel: channel, Direction: direction, Provider: "test", Subject: &subject,
				Status: models.MessageDelivered, SentAt: client.Now(), DealID: &deal.ID,
			}
			return message, model.Create(ctx, &message)
		})
	}
	message(mine, models.ChannelEmail, "inbound", "Renewal pricing")
	message(theirs, models.ChannelWhatsApp, "inbound", "Board approval")
	message(theirs, models.ChannelEmail, "outbound", "Proposal attached")
	setVisibility(t, client, workspace, models.VisibleToOwner)

	inbox := func(user models.User, query string, subjects ...string) {
		t.Helper()
		client.ActingAs(&user).Get("/inbox" + query).AssertOK().AssertInertia("messages/Inbox").AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("messages.data", len(subjects))
			for index, subject := range subjects {
				props.Equals(fmt.Sprintf("messages.data.%d.subject", index), subject)
			}
		})
	}
	inbox(member, "", "Renewal pricing")
	inbox(owner, "?channel=whatsapp", "Board approval")
	inbox(owner, "?direction=outbound", "Proposal attached")
	inbox(owner, "?q=renewal", "Renewal pricing")
	client.ActingAs(&owner).Get("/inbox?channel=pigeon").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("messages.data", 3).Equals("filters.channel", nil)
	})
}

func TestTheInboxHidesMessagesOnCompaniesAndPartnersThePersonCannotSee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	company := tests.Company(t, client, workspace, "Kilimo Traders")
	partner := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		if _, err := db.Exec(ctx, "UPDATE companies SET owner_id = ? WHERE id = ?", owner.ID, company.ID); err != nil {
			return false, err
		}
		_, err := db.Exec(ctx, "UPDATE partners SET owner_id = ? WHERE id = ?", owner.ID, partner.ID)
		return true, err
	})
	for subject, link := range map[string]func(*models.Message){
		"Company pricing":  func(m *models.Message) { m.CompanyID = &company.ID },
		"Partner referral": func(m *models.Message) { m.PartnerID = &partner.ID },
	} {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			message := models.Message{
				WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: "inbound", Provider: "test", Subject: &subject,
				Status: models.MessageDelivered, SentAt: client.Now(),
			}
			link(&message)
			return message, model.Create(ctx, &message)
		})
	}
	setVisibility(t, client, workspace, models.VisibleToOwner)

	client.ActingAs(&member).Get("/inbox").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) { props.Count("messages.data", 0) })
	client.ActingAs(&owner).Get("/inbox").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) { props.Count("messages.data", 2) })
}

func connectedMailbox(t *testing.T, client *laraveltest.Client, workspace models.Workspace, user models.User, provider string) models.MailboxConnection {
	t.Helper()

	expires := client.Now().Add(time.Hour)
	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MailboxConnection, error) {
		connection := models.MailboxConnection{
			WorkspaceID: workspace.ID, UserID: user.ID, Provider: provider, Email: "me@acme.co.ke",
			AccessToken: crypt.NewEncrypted("token"), ExpiresAt: &expires,
		}
		return connection, model.Create(ctx, &connection)
	})
}

func TestAMeetingLoggedInTheCRMLandsOnTheCalendarOnce(t *testing.T) {
	client := tests.New(t)
	client.TravelTo(time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC))
	calendar := "https://www.googleapis.com/calendar/v3/calendars/primary/events"
	listed := map[string]any{"items": []map[string]any{{
		"id": "evt-1", "status": "confirmed", "summary": "Pricing call, moved",
		"start":     map[string]string{"dateTime": "2026-12-10T09:00:00+03:00"},
		"end":       map[string]string{"dateTime": "2026-12-10T10:15:00+03:00"},
		"attendees": []map[string]string{{"email": "achieng@client.co.ke"}},
	}}}
	http := httpclienttest.New(client).
		Respond("www.googleapis.com/calendar/v3/calendars/primary/events*", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
			if req.Method == "GET" {
				return httpclienttest.JSON(listed)
			}
			return httpclienttest.JSON(map[string]any{"id": "evt-1"})
		})).
		Respond("gmail.googleapis.com/*", httpclienttest.JSON(map[string]any{"messages": []any{}}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	connection := connectedMailbox(t, client, workspace, owner, "google")
	meeting := url.Values{
		"kind": {"meeting"}, "subject": {"Pricing call"}, "due_at": {"2026-12-10T09:00"}, "ends_at": {"2026-12-10T10:15"},
		"contact_id": {contact.ID.String()}, "invite_contact": {"1"},
	}
	sent := func(method string, check func(body map[string]any, query string) bool) {
		t.Helper()
		http.AssertSent(func(req *httpclienttest.Request) bool {
			var body map[string]any
			_ = json.Unmarshal(req.Body, &body)
			path, query, _ := strings.Cut(req.URL, "?")
			return req.Method == method && strings.HasPrefix(path, calendar) && check(body, query)
		})
	}

	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{"kind": {"task"}, "subject": {"Send deck"}, "due_at": {"2026-12-10T09:00"}}).
		AssertRedirectBackWithoutErrors()
	http.AssertNothingSent()
	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{
		"kind": {"meeting"}, "subject": {"Backwards"}, "due_at": {"2026-12-10T09:00"}, "ends_at": {"2026-12-10T08:00"},
	}).AssertInvalid("ends_at")

	client.ActingAs(&owner).From("/tasks").Post("/timeline", meeting).AssertRedirectBackWithoutErrors()
	sent("POST", func(body map[string]any, query string) bool {
		start, _ := body["start"].(map[string]any)
		end, _ := body["end"].(map[string]any)
		guests, _ := body["attendees"].([]any)
		return body["summary"] == "Pricing call" && start["dateTime"] == "2026-12-10T06:00:00Z" && end["dateTime"] == "2026-12-10T07:15:00Z" &&
			len(guests) == 1 && guests[0].(map[string]any)["email"] == "achieng@client.co.ke" && query == "sendUpdates=all"
	})
	activity := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityMeeting).First(ctx)
	})
	if activity.Source == nil || *activity.Source != "google_calendar" || activity.ExternalID == nil || *activity.ExternalID != "evt-1" || activity.CompletedAt != nil {
		t.Fatalf("the meeting kept source %v, external id %v, completed %v", activity.Source, activity.ExternalID, activity.CompletedAt)
	}

	meeting.Set("subject", "Pricing call, moved")
	client.ActingAs(&owner).From("/tasks").Put("/timeline/"+activity.ID.String(), meeting).AssertRedirectBackWithoutErrors()
	sent("PATCH", func(body map[string]any, query string) bool { return body["summary"] == "Pricing call, moved" })

	if err := jobs.SyncConnection(client.Context(), connection); err != nil {
		t.Fatal(err)
	}
	meetings := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityMeeting).Scope(models.LiveActivities).Get(ctx)
	})
	if len(meetings) != 1 || meetings[0].EndsAt == nil || !meetings[0].EndsAt.Equal(time.Date(2026, 12, 10, 7, 15, 0, 0, time.UTC)) {
		t.Errorf("after the next import there are %d meetings, ending %v", len(meetings), meetings)
	}

	client.ActingAs(&owner).From("/tasks").Delete("/timeline/" + activity.ID.String()).AssertRedirectBack()
	sent("DELETE", func(body map[string]any, query string) bool { return query == "sendUpdates=all" })
}

func TestAMeetingThatAlreadyHappenedIsLoggedAsDone(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	yesterday := client.Now().Add(-24 * time.Hour).In(time.FixedZone("EAT", 3*3600))

	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{
		"kind": {"meeting"}, "subject": {"Met the buyer"}, "due_at": {yesterday.Format("2006-01-02T15:04")},
		"ends_at": {yesterday.Add(time.Hour).Format("2006-01-02T15:04")},
	}).AssertRedirectBackWithoutErrors()

	logged := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("subject", "Met the buyer").First(ctx)
	})
	if logged.CompletedAt == nil || logged.EndsAt == nil || !logged.CompletedAt.Equal(*logged.EndsAt) {
		t.Errorf("a past meeting should be done when it ended, completed %v, ends %v", logged.CompletedAt, logged.EndsAt)
	}
}

func TestACalendarThatRefusesWritesAsksForAReconnect(t *testing.T) {
	client := tests.New(t)
	httpclienttest.New(client).Respond("www.googleapis.com/calendar/v3/calendars/primary/events*", httpclienttest.Status(403))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	connection := connectedMailbox(t, client, workspace, owner, "google")

	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{
		"kind": {"meeting"}, "subject": {"Board review"}, "due_at": {"2026-12-10T09:00"},
	}).AssertRedirectBackWithoutErrors()

	refused := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MailboxConnection, error) {
		return model.Find[models.MailboxConnection](ctx, connection.ID)
	})
	if refused.Status != "error" || refused.LastError == nil || !strings.Contains(*refused.LastError, "connect the mailbox again") {
		t.Errorf("after a refusal the mailbox is %s: %v", refused.Status, refused.LastError)
	}
}

func TestCalcomConnectsAndItsBookingsLandOnTheRightContact(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	emails := mailtest.New(client)
	cal := httpclienttest.New(client).
		Respond("api.cal.com/v2/me", httpclienttest.NewSequence(
			httpclienttest.Status(401),
			httpclienttest.JSON(map[string]any{"status": "success", "data": map[string]any{"username": "achieng", "email": "achieng@acme.co.ke"}}),
		)).
		Respond("api.cal.com/v2/webhooks/*", httpclienttest.Status(200)).
		Respond("api.cal.com/v2/webhooks", httpclienttest.JSON(map[string]any{"status": "success", "data": map[string]any{"id": 42}})).
		Respond("api.cal.com/v2/event-types*", httpclienttest.JSON(map[string]any{"status": "success", "data": []map[string]any{
			{"title": "Discovery call", "slug": "30min", "lengthInMinutes": 30, "bookingUrl": "https://cal.com/achieng/30min"},
			{"title": "Internal", "slug": "internal", "lengthInMinutes": 15, "hidden": true, "bookingUrl": "https://cal.com/achieng/internal"},
		}}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	existing := tests.Contact(t, client, workspace, "Baraka", new("baraka@client.co.ke"))
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return deal, model.Update(ctx, &deal, db.Values{"contact_id": existing.ID})
	})

	client.ActingAs(&owner).Get("/booking-links").AssertOK().AssertJSONPath("connected", false)
	client.ActingAs(&owner).From("/account").Post("/booking-connections", url.Values{"api_key": {"cal_live_wrong"}}).AssertInvalid("api_key")
	client.ActingAs(&owner).From("/account").Post("/booking-connections", url.Values{"api_key": {"cal_live_right"}}).AssertRedirectBack().AssertValid()

	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.BookingConnection, error) {
		return model.Query[models.BookingConnection]().WhereEq("workspace_id", workspace.ID).Scope(models.LiveBookingConnections).First(ctx)
	})
	if connection.Username == nil || *connection.Username != "achieng" || connection.WebhookID == nil || *connection.WebhookID != "42" || connection.Status != "active" {
		t.Fatalf("connection = %+v", connection)
	}
	bookingLink, _ := url.Parse("https://cal.com/achieng/30min")
	referral := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		message := models.Message{
			WorkspaceID: workspace.ID, ContactID: &existing.ID, Channel: models.ChannelWhatsApp, Direction: "inbound",
			Provider: "whatsapp_cloud", Status: models.MessageDelivered, SentAt: client.Now(),
			Metadata: db.NewJSON(models.JSONObject{"whatsapp_source_id": "123456", "whatsapp_source_type": "ad"}),
		}
		if err := model.Create(ctx, &message); err != nil {
			return message, err
		}
		return message, actions.TrackWhatsAppBookingLink(ctx, connection, message, bookingLink)
	})
	hook := "https://crm.example.com/hooks/calcom/" + workspace.ID.String() + "/" + connection.ID.String()
	cal.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		return req.Method == "POST" && strings.HasSuffix(req.URL, "/v2/webhooks") && body["subscriberUrl"] == hook &&
			body["secret"] == connection.WebhookSecret.Value && req.Header.Get("Authorization") == "Bearer cal_live_right" &&
			strings.Contains(fmt.Sprint(body["triggers"]), "BOOKING_RESCHEDULED")
	})
	client.ActingAs(&owner).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("booking.username", "achieng").Missing("booking.api_key")
	})

	client.ActingAs(&owner).Get("/booking-links").AssertOK().
		AssertJSONCount("links", 1).AssertJSONPath("links.0.url", "https://cal.com/achieng/30min")

	start := client.Now().Add(48 * time.Hour).UTC().Truncate(time.Minute)
	deliver := func(trigger string, payload map[string]any, signature string) int {
		body, _ := json.Marshal(map[string]any{"triggerEvent": trigger, "createdAt": client.Now(), "payload": payload})
		if signature == "" {
			mac := hmac.New(sha256.New, []byte(connection.WebhookSecret.Value))
			mac.Write(body)
			signature = hex.EncodeToString(mac.Sum(nil))
		}
		return client.WithHeader("X-Cal-Signature-256", signature).PostBody("/hooks/calcom/"+workspace.ID.String()+"/"+connection.ID.String(), "application/json", body).Status
	}
	booking := func(uid, email, name string, at time.Time) map[string]any {
		return map[string]any{
			"uid": uid, "title": "Discovery call between Achieng and " + name, "additionalNotes": "Wants pricing for 300 staff",
			"startTime": at, "endTime": at.Add(30 * time.Minute), "status": "ACCEPTED",
			"organizer": map[string]any{"name": "Achieng", "email": "achieng@acme.co.ke"},
			"attendees": []map[string]any{{"name": name, "email": email, "timeZone": "Africa/Nairobi"}},
			"metadata":  map[string]any{"videoCallUrl": "https://meet.example.com/abc"},
		}
	}
	meetings := func() []models.Activity {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
			return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("source", "calcom").OrderBy("created_at").Get(ctx)
		})
	}

	if status := deliver("BOOKING_CREATED", booking("bk-1", "baraka@client.co.ke", "Baraka", start), "forged"); status != http.StatusUnauthorized {
		t.Fatalf("a forged signature got %d", status)
	}
	attributed := booking("bk-1", "baraka@client.co.ke", "Baraka", start)
	attributed["metadata"].(map[string]any)["noria_booking"] = bookingLink.Query().Get("metadata[noria_booking]")
	if status := deliver("BOOKING_CREATED", attributed, ""); status != http.StatusOK {
		t.Fatalf("a signed booking got %d", status)
	}
	deliver("BOOKING_CREATED", booking("bk-1", "baraka@client.co.ke", "Baraka", start), "")
	deliver("BOOKING_CREATED", booking("bk-2", "amina@newco.co.ke", "Amina Wanjiru", start.Add(time.Hour)), "")

	booked := meetings()
	if len(booked) != 2 {
		t.Fatalf("got %d booked meetings, want 2 (a retried webhook must not duplicate)", len(booked))
	}
	first := booked[0]
	if first.ContactID == nil || *first.ContactID != existing.ID || first.DealID == nil || *first.DealID != deal.ID ||
		first.DueAt == nil || !first.DueAt.Equal(start) || first.EndsAt == nil || first.Body == nil ||
		!strings.Contains(*first.Body, "https://meet.example.com/abc") || first.AssigneeID == nil || *first.AssigneeID != owner.ID {
		t.Errorf("the booking did not land on Baraka's deal: %+v", first)
	}
	if first.Metadata.V["whatsapp_source_message"] != referral.ID.String() {
		t.Fatalf("expected the booking link to identify the original inquiry, got %+v", first.Metadata.V)
	}
	direct := client.ActingAs(&owner).PostJSON("/reports/preview", map[string]any{"spec": map[string]any{
		"object": "whatsapp_inquiries", "measure": "direct_bookings", "group_by": "whatsapp_source",
	}}).AssertOK().JSON[reportResult]()
	if direct.Total != 1 || len(direct.Rows) != 1 || direct.Rows[0].Label != "123456" {
		t.Fatalf("expected a confirmed direct booking attributed to the ad, got %+v", direct)
	}
	newcomer := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("email", "amina@newco.co.ke").First(ctx)
	})
	if newcomer.FirstName != "Amina" || newcomer.LastName == nil || *newcomer.LastName != "Wanjiru" || booked[1].ContactID == nil || *booked[1].ContactID != newcomer.ID {
		t.Errorf("a new booker should become a contact: %+v", newcomer)
	}
	if notices := inAppNotices(t, client, workspace, owner); len(notices) != 2 || notices[0].Kind != "booking" || !strings.Contains(notices[0].Title, "Baraka booked") {
		t.Errorf("notices = %+v", notices)
	}

	moved := booking("bk-3", "baraka@client.co.ke", "Baraka", start.Add(24*time.Hour))
	moved["rescheduleUid"] = "bk-1"
	deliver("BOOKING_RESCHEDULED", moved, "")
	rescheduled := meetings()
	if len(rescheduled) != 2 || rescheduled[0].ExternalID == nil || *rescheduled[0].ExternalID != "bk-3" || !rescheduled[0].DueAt.Equal(start.Add(24*time.Hour)) {
		t.Errorf("the reschedule should move the same meeting: %+v", rescheduled[0])
	}

	cancelled := booking("bk-2", "amina@newco.co.ke", "Amina Wanjiru", start.Add(time.Hour))
	cancelled["cancellationReason"] = "Found another vendor"
	deliver("BOOKING_CANCELLED", cancelled, "")
	gone := meetings()
	if gone[1].DeletedAt == nil || !strings.Contains(*gone[1].Body, "Found another vendor") {
		t.Errorf("a cancelled booking should be removed with its reason: %+v", gone[1])
	}
	emails.AssertQueuedTimes[mails.NoticeEmail](0)

	client.ActingAs(&owner).From("/account").Delete("/booking-connections").AssertRedirectBack()
	cal.AssertSent(func(req *httpclienttest.Request) bool {
		return req.Method == "DELETE" && strings.HasSuffix(req.URL, "/v2/webhooks/42")
	})
	if status := deliver("BOOKING_CREATED", booking("bk-9", "x@y.co.ke", "X", start), ""); status != http.StatusNotFound {
		t.Errorf("a disconnected hook answered %d", status)
	}
}

func TestCalcomStaysConnectedWhenItCannotReachThisServer(t *testing.T) {
	client := tests.New(t)
	httpclienttest.New(client).
		Respond("api.cal.com/v2/me", httpclienttest.JSON(map[string]any{"data": map[string]any{"username": "achieng"}})).
		Respond("api.cal.com/v2/webhooks", httpclienttest.JSON(map[string]any{"error": map[string]any{"message": "subscriberUrl must be https"}}).WithStatus(400))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).From("/account").Post("/booking-connections", url.Values{"api_key": {"cal_live_right"}}).AssertRedirectBack().AssertValid()

	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.BookingConnection, error) {
		return model.Query[models.BookingConnection]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if connection.Status != "error" || connection.LastError == nil || !strings.Contains(*connection.LastError, "subscriberUrl must be https") {
		t.Errorf("connection = %s, %v", connection.Status, connection.LastError)
	}
}

func TestReachSendDeliversATemplateAndAnSMSToAnAccount(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"REACH_KEY": "reach_test_key", "REACH_URL": "https://reach.example.com", "MAIL_MAILER": "reach",
		"APP_URL": "https://crm.example.com",
	}))
	sent := httpclienttest.New(client).Respond("reach.example.com/v1/messages", httpclienttest.JSON(map[string]any{
		"id": "rm_1", "status": "queued",
	}).WithStatus(202))
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	if err := model.Update(client.Context(), &owner, db.Values{"phone": "+254729448449"}); err != nil {
		t.Fatal(err)
	}

	client.Command(`reach:send --user ` + strings.ToUpper(owner.Email) + ` --template deal-won --sms "Your quote is ready"`).AssertSuccessful().
		AssertErrorOutputContains("The deal-won email went to " + owner.Email).
		AssertErrorOutputContains("The SMS to +254729448449 was accepted by Reach as rm_1")

	sent.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		html := fmt.Sprint(body["html"])
		return body["channel"] == "email" && body["to"] == owner.Email && body["attachments"] == nil &&
			strings.Contains(html, `src="https://crm.example.com/brand/logo-mail.png"`) && strings.Contains(html, "NoriaPOS for 12 branches")
	})
	sent.AssertSent(func(req *httpclienttest.Request) bool {
		var body map[string]any
		_ = json.Unmarshal(req.Body, &body)
		return body["channel"] == "sms" && body["to"] == "+254729448449" && body["text"] == "Your quote is ready"
	})

	client.Command("reach:send --user " + owner.Email + " --template nonsense").AssertFailed().AssertErrorOutputContains("There is no nonsense template")
	client.Command("reach:send --user nobody@example.com --template welcome").AssertFailed().AssertErrorOutputContains("No account uses nobody@example.com")
	client.Command(`reach:send --phone 0729448449 --sms "hi"`).AssertFailed()
}

func TestTemplatesFillMergeFieldsAndEmailClicksAreCounted(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	contact := tests.Contact(t, client, workspace, "Wanjiku", new("wanjiku@kilimo.co.ke"))
	settings := tests.Path(workspace, "/settings/templates")

	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/message-templates"), map[string]any{
		"name": "After a demo", "channel": "email", "subject": "Thanks, {{first_name}}", "body": "Hi {{first_name}}, the deck is at https://example.com/deck?x=1. {{my_name}}", "shared": true,
	}).AssertRedirect(settings)
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/message-templates"), map[string]any{
		"name": "Mine only", "channel": "sms", "body": "Quick one", "shared": false,
	}).AssertRedirect(settings)
	client.ActingAs(&member).WithHeader("Accept", "application/json").Get(settings).AssertOK().AssertJSONPath("templates.0.name", "After a demo").
		AssertJSONCount("templates", 1)
	shared := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.MessageTemplate, error) {
		return model.Query[models.MessageTemplate]().WhereEq("workspace_id", workspace.ID).WhereEq("name", "After a demo").First(ctx)
	})
	client.ActingAs(&member).From(settings).PutJSON(tests.Path(workspace, "/message-templates/"+shared.ID.String()), map[string]any{
		"name": "Hijacked", "channel": "email", "body": "x",
	}).AssertForbidden()

	page := tests.Path(workspace, "/contacts/"+contact.ID.String())
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/messages"), map[string]any{
		"channel": "email", "subject": shared.Subject, "body": shared.Body,
	}).AssertRedirect(page)

	sent := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).First(ctx)
	})
	if sent.Subject == nil || *sent.Subject != "Thanks, Wanjiku" || sent.BodyText == nil || !strings.HasPrefix(*sent.BodyText, "Hi Wanjiku, the deck is at https://example.com/deck?x=1.") || !strings.HasSuffix(*sent.BodyText, owner.Name) {
		t.Fatalf("message = %v / %v", sent.Subject, sent.BodyText)
	}
	var tracked mails.MessageEmail
	emails.AssertQueued(func(m mails.MessageEmail, email mail.QueuedEmail) bool {
		tracked = m
		return email.HasTo("wanjiku@kilimo.co.ke")
	})
	if strings.Contains(tracked.Body, "https://example.com/deck") || !strings.Contains(tracked.Body, "/t/") || !strings.HasSuffix(tracked.Pixel, "/open.gif") {
		t.Fatalf("the sent email must carry tracked links and a pixel: %q %q", tracked.Body, tracked.Pixel)
	}

	link := tracked.Body[strings.Index(tracked.Body, "http"):]
	link = link[:strings.IndexAny(link, " ")]
	link = strings.TrimSuffix(link, ".")
	path := link[strings.Index(link, "/t/"):]
	client.WithoutRedirects().Get(path).AssertRedirect("https://example.com/deck?x=1")
	client.WithoutRedirects().Get(path).AssertRedirect("https://example.com/deck?x=1")
	parts := strings.Split(path, "/")
	client.WithoutRedirects().Get("/t/" + parts[2] + "/" + parts[3] + "/0000000000000000/" + parts[5]).AssertNotFound()
	pixel := tracked.Pixel[strings.Index(tracked.Pixel, "/t/"):]
	client.Get(pixel).AssertOK().AssertHeader("Content-Type", "image/gif")

	counted := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("id", sent.ID).First(ctx)
	})
	if counted.Clicks != 2 || counted.Opens != 1 || counted.ClickedAt == nil || counted.OpenedAt == nil {
		t.Errorf("clicks %d opens %d", counted.Clicks, counted.Opens)
	}
	clickedEvents := 0
	for _, event := range tests.Events(t, client, workspace, contact.ID) {
		if event.Type == "contact.clicked" {
			clickedEvents++
		}
	}
	if clickedEvents != 1 {
		t.Errorf("the first click lands on the contact's history once, got %d", clickedEvents)
	}
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("extras.messages.0.clicks", float64(2)).Equals("extras.score.reasons", "clicked an email link, in touch this week")
	})
}

func TestAMessageSentFromThePhoneIsLoggedOpensTheDealAndClosesTheTask(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contacted := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PipelineStage, error) {
		pipeline := models.Pipeline{WorkspaceID: workspace.ID, Name: "Outreach", Position: 1}
		if err := model.Create(ctx, &pipeline); err != nil {
			return models.PipelineStage{}, err
		}
		stage := models.PipelineStage{WorkspaceID: workspace.ID, PipelineID: pipeline.ID, Name: "Contacted", Probability: 10}
		return stage, model.Create(ctx, &stage)
	})
	business := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		phone := "+254726967315"
		company := models.Company{WorkspaceID: workspace.ID, Name: "White Rhino Hotel", Phone: &phone}
		return company, model.Create(ctx, &company)
	})
	opener := "Hello White Rhino Hotel, your website no longer opens. Would you like help getting it back up?"
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		due := client.Now()
		task := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Send the opener on WhatsApp", Body: &opener,
			DueAt: &due, AssigneeID: &owner.ID, CreatorID: owner.ID, CompanyID: &business.ID, CreatedAt: client.Now(), UpdatedAt: client.Now()}
		return task, model.Create(ctx, &task)
	})
	page := tests.Path(workspace, "/companies/"+business.ID.String())
	phoneSend := tests.Path(workspace, "/records/company/"+business.ID.String()+"/messages/phone")

	client.ActingAs(&owner).From(page).PostJSON(phoneSend, map[string]any{
		"channel": "email", "body": opener,
	}).AssertInvalid("channel")
	client.ActingAs(&owner).From(page).PostJSON(phoneSend, map[string]any{
		"channel": "whatsapp", "body": opener, "task_id": task.ID, "stage_id": contacted.ID,
	}).AssertRedirectBack()

	message := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if message.Provider != "phone" || message.Status != models.MessageSent || message.Direction != "outbound" ||
		message.ToAddresses == nil || *message.ToAddresses != "+254726967315" || message.BodyText == nil || *message.BodyText != opener {
		t.Fatalf("message = %s %s %s to %v", message.Provider, message.Status, message.Direction, message.ToAddresses)
	}
	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if deal.Title != "White Rhino Hotel" || deal.PipelineStageID != contacted.ID || deal.CompanyID == nil || *deal.CompanyID != business.ID ||
		deal.OwnerID != owner.ID || message.DealID == nil || *message.DealID != deal.ID {
		t.Errorf("deal = %q at %v for %v, message deal %v", deal.Title, deal.PipelineStageID, deal.CompanyID, message.DealID)
	}
	if done := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("id", task.ID).First(ctx)
	}); done.CompletedAt == nil {
		t.Error("marking it sent completes the task")
	}

	client.ActingAs(&owner).From(page).PostJSON(phoneSend, map[string]any{
		"channel": "sms", "body": "Just checking you saw my note.", "stage_id": contacted.ID,
	}).AssertRedirectBack()
	counts := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]int64, error) {
		deals, err := db.SelectOne[int64](ctx, "SELECT count(*) FROM deals WHERE workspace_id = ?", workspace.ID)
		if err != nil {
			return nil, err
		}
		linked, err := db.SelectOne[int64](ctx, "SELECT count(*) FROM messages WHERE workspace_id = ? AND deal_id = ?", workspace.ID, deal.ID)
		return []int64{deals, linked}, err
	})
	if counts[0] != 1 || counts[1] != 2 {
		t.Errorf("deals = %d, messages on the deal = %d, want the follow-up on the same open deal", counts[0], counts[1])
	}

	quiet := tests.Company(t, client, workspace, "No Phone Ltd")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/records/company/"+quiet.ID.String()+"/messages/phone"), map[string]any{
		"channel": "whatsapp", "body": opener,
	}).AssertInvalid("to")

	optedOut := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		phone := "+254700000009"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Baraka", Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
	contactPage := tests.Path(workspace, "/contacts/"+optedOut.ID.String())
	client.ActingAs(&owner).From(contactPage).Post(tests.Path(workspace, "/contacts/"+optedOut.ID.String()+"/consents"), url.Values{
		"channel": {"whatsapp"}, "status": {"withdrawn"}, "basis": {"consent"}, "source": {"Asked by phone"},
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(contactPage).PostJSON(tests.Path(workspace, "/records/contact/"+optedOut.ID.String()+"/messages/phone"), map[string]any{
		"channel": "whatsapp", "body": "Habari Baraka",
	}).AssertInvalid("channel")
}

func TestPhoneDraftPrepopulates(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Noria Technologies")
	_, otherWorkspace := tests.OwnerWithWorkspace(t, client, "Other Co")

	business := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		phone := "+254726967315"
		company := models.Company{WorkspaceID: workspace.ID, Name: "White Rhino Hotel", Phone: &phone}
		return company, model.Create(ctx, &company)
	})
	opener := "Hi, I'm {{my_name}} from {{workspace}}. I noticed whiterhinohotel.com is returning a server error right now."
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		due := client.Now()
		task := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Send the opener on WhatsApp", Body: &opener,
			DueAt: &due, AssigneeID: &owner.ID, CreatorID: owner.ID, CompanyID: &business.ID, CreatedAt: client.Now(), UpdatedAt: client.Now()}
		return task, model.Create(ctx, &task)
	})

	draftURL := tests.Path(workspace, "/records/company/"+business.ID.String()+"/messages/phone/draft?channel=whatsapp")
	wantTaskBody := "Hi, I'm " + owner.Name + " from " + workspace.Name + ". I noticed whiterhinohotel.com is returning a server error right now."
	client.ActingAs(&owner).GetJSON(draftURL).AssertOK().
		AssertJSONPath("source", "task").
		AssertJSONPath("task_id", task.ID.String()).
		AssertJSONPath("body", wantTaskBody)

	outreachDraft := "Hi, I'm Joseph from Noria Technologies. Urgent heads up on the domain."
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
		entry := models.OutreachEntry{
			WorkspaceID: workspace.ID, CompanyID: business.ID, OwnerID: owner.ID, TaskID: &task.ID,
			Channel: models.ChannelWhatsApp, Draft: outreachDraft, DueAt: client.Now(),
		}
		return entry, model.Create(ctx, &entry)
	})
	client.ActingAs(&owner).GetJSON(draftURL).AssertOK().
		AssertJSONPath("source", "outreach").
		AssertJSONPath("body", outreachDraft)

	otherCompany := tests.Company(t, client, otherWorkspace, "Other Workspace Co")
	client.ActingAs(&owner).GetJSON(tests.Path(workspace, "/records/company/"+otherCompany.ID.String()+"/messages/phone/draft")).AssertNotFound()
}

func TestSyncMailboxJobIsUniquePerConnection(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	queued := queuetest.New(client)

	first := uuid.NewV7()
	second := uuid.NewV7()

	if _, err := queue.Dispatch(client.Context(), jobs.SyncMailbox{WorkspaceID: workspace.ID, ConnectionID: first}); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Dispatch(client.Context(), jobs.SyncMailbox{WorkspaceID: workspace.ID, ConnectionID: first}); err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Dispatch(client.Context(), jobs.SyncMailbox{WorkspaceID: workspace.ID, ConnectionID: second}); err != nil {
		t.Fatal(err)
	}

	queued.AssertPushedTimes[jobs.SyncMailbox](2)
}
