package feature_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"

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
