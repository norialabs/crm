package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"

	"app/actions"
	"app/automations"
	"app/jobs"
	"app/mails"
	"app/models"
	"app/tenancy"
	"app/tests"
)

func phoneContact(t *testing.T, client *laraveltest.Client, workspace models.Workspace) models.Contact {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		email, phone, notes := "neema@client.co.ke", "+254733444555", "Prefers mornings"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Neema", Email: &email, Phone: &phone, Notes: &notes}
		return contact, model.Create(ctx, &contact)
	})
}

func TestARepliedStopBlocksThatChannelOnly(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := phoneContact(t, client, workspace)
	secret := reachSecret(t, client, workspace)

	payload, _ := json.Marshal(map[string]any{
		"id": "evt_s", "type": "message.received", "created_at": client.Now(),
		"data": map[string]any{"id": "stop-1", "channel": "whatsapp", "direction": "inbound", "from": "0733 444 555", "text": "STOP"},
	})
	timestamp := fmt.Sprint(client.Now().Unix())
	client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
		PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

	page := tests.Path(workspace, "/contacts/"+contact.ID.String())
	send := tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/messages")
	client.ActingAs(&owner).From(page).Post(send, url.Values{"channel": {"whatsapp"}, "body": {"Hello"}}).AssertInvalid("channel")
	client.ActingAs(&owner).From(page).Post(send, url.Values{"channel": {"email"}, "subject": {"Hi"}, "body": {"Hello"}}).AssertRedirectBack()
	emails.AssertQueued(func(m mails.MessageEmail, queued mail.QueuedEmail) bool { return queued.HasTo("neema@client.co.ke") })

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/contacts/"+contact.ID.String()+"/consents"), url.Values{
		"channel": {"whatsapp"}, "status": {"granted"}, "basis": {"consent"}, "source": {"Asked on a call"},
	}).AssertRedirectBack()
	allowed := tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		allowed, _, err := actions.Reachable(ctx, workspace.ID, contact.ID, models.ChannelWhatsApp, true)
		return allowed, err
	})
	if !allowed {
		t.Error("a fresh grant should lift the opt-out")
	}
}

func TestOutreachCanRequireRecordedConsent(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := phoneContact(t, client, workspace)
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).Put(tests.Path(workspace, "/privacy"), url.Values{"outreach_needs_consent": {"1"}}).AssertRedirectBack()

	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Nurture", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{{"wait_days": 0, "channel": "email", "subject": "Hello", "body": "Hi"}},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/contacts/"+contact.ID.String())).
		Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"), url.Values{"contact_id": {contact.ID.String()}}).AssertRedirectBack()

	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}

	emails.AssertQueuedTimes[mails.MessageEmail](0)
	enrollment := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if enrollment.Status != "stopped" || !strings.Contains(*enrollment.StoppedReason, "opted out") {
		t.Errorf("enrollment = %s (%v)", enrollment.Status, enrollment.StoppedReason)
	}
}

func TestAContactsDataIsExportedAndErasedOnRequest(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk())
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	contact := phoneContact(t, client, workspace)
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		body := "My ID number is 12345678"
		message := models.Message{WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: "inbound", Provider: "google",
			BodyText: &body, Status: models.MessageReceived, SentAt: client.Now(), ContactID: &contact.ID}
		return message, model.Create(ctx, &message)
	})
	client.ActingAs(&owner).From(page).Put(tests.Path(workspace, "/contacts/"+contact.ID.String()), url.Values{"first_name": {"Neema"}, "last_name": {"Wanjiru"}}).AssertRedirectBack()

	export := client.ActingAs(&member).Get(tests.Path(workspace, "/contacts/"+contact.ID.String()+"/personal-data")).AssertOK()
	if body := string(export.Body); !strings.Contains(body, "My ID number is 12345678") || !strings.Contains(body, "Wanjiru") {
		t.Errorf("export = %s", body)
	}

	erase := tests.Path(workspace, "/contacts/"+contact.ID.String()+"/personal-data")
	client.ActingAs(&member).DeleteJSON(erase, map[string]string{"confirm": "ERASE"}).AssertForbidden()
	client.ActingAs(&owner).DeleteJSON(erase, map[string]string{"confirm": "yes"}).AssertUnprocessable()
	client.ActingAs(&owner).DeleteJSON(erase, map[string]string{"confirm": "ERASE", "note": "Requested by email"}).AssertRedirect(tests.Path(workspace, "/contacts"))

	erased := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("id", contact.ID).First(ctx)
	})
	if erased.FirstName != "Erased contact" || erased.Email != nil || erased.Phone != nil || erased.Notes != nil || erased.DeletedAt == nil {
		t.Errorf("contact = %+v", erased)
	}

	leftovers := tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return db.SelectOne[int64](ctx, `SELECT
            (SELECT count(*) FROM messages WHERE workspace_id = ? AND contact_id = ? AND body_text IS NOT NULL) +
            (SELECT count(*) FROM record_event_changes c JOIN record_events e ON e.workspace_id = c.workspace_id AND e.id = c.record_event_id
                WHERE e.workspace_id = ? AND e.record_id = ? AND (c.after_value LIKE '%Wanjiru%' OR c.before_value LIKE '%Wanjiru%'))`,
			workspace.ID, contact.ID, workspace.ID, contact.ID)
	})
	if leftovers != 0 {
		t.Errorf("%d pieces of personal data survived the erasure", leftovers)
	}

	requests := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.DataRequest, error) {
		return model.Query[models.DataRequest]().WhereEq("workspace_id", workspace.ID).OrderBy("completed_at").Get(ctx)
	})
	if len(requests) != 2 || requests[0].Kind != "access" || requests[1].Kind != "erasure" {
		t.Errorf("requests = %+v", requests)
	}
}

func TestErasureClearsWhatTheAssistantHeldAboutTheContact(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk())
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	contact := phoneContact(t, client, workspace)
	bystander := tests.Contact(t, client, workspace, "Baraka", nil)
	propose := func(tool, summary string, arguments map[string]any, status models.ActionStatus, about *uuid.UUID) models.AgentAction {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
			encoded, _ := json.Marshal(arguments)
			previous := `{"job_title":"Buyer"}`
			action := models.AgentAction{WorkspaceID: workspace.ID, RequesterID: owner.ID, Tool: tool, Summary: summary,
				Arguments: db.JSON[json.RawMessage]{V: encoded}, Status: status, Previous: &previous}
			if about != nil {
				entity := models.EntityContact
				action.Entity, action.RecordID = &entity, about
			}
			return action, model.Create(ctx, &action)
		})
	}
	updated := propose("update_contact", "Update a contact - Neema, email: neema@client.co.ke",
		map[string]any{"contact_id": contact.ID.String(), "job_title": "CFO"}, models.ActionApplied, &contact.ID)
	message := propose("send_message", "Send a message - Neema, body: Habari Neema",
		map[string]any{"entity": "contact", "id": contact.ID.String(), "channel": "sms", "body": "Habari Neema"}, models.ActionProposed, nil)
	byPhone := propose("create_task", "Create a task - Call +254733444555",
		map[string]any{"subject": "Call +254733444555"}, models.ActionProposed, nil)
	unrelated := propose("update_contact", "Update a contact - Baraka",
		map[string]any{"contact_id": bystander.ID.String(), "job_title": "CEO"}, models.ActionApplied, &bystander.ID)
	byOldEmail := propose("update_company", "Update the company", map[string]any{"name": "Acme"}, models.ActionApplied, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
		return byOldEmail, model.Update(ctx, &byOldEmail, db.Values{"applied_value": `{"notes":"Use neema@client.co.ke"}`})
	})
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())
	client.ActingAs(&owner).From(page).PutJSON(page, map[string]string{"first_name": "Neema", "email": "new@client.co.ke", "phone": *contact.Phone}).AssertRedirectBack()
	access := tests.Path(workspace, "/contacts/"+contact.ID.String()+"/personal-data")
	client.ActingAs(&member).Get(access).AssertOK().AssertJSONCount("assistant_changes", 0)

	export := client.ActingAs(&owner).Get(access).AssertOK()
	if body := string(export.Body); !strings.Contains(body, "assistant_changes") || !strings.Contains(body, "send_message") || strings.Contains(body, "Habari Neema") || strings.Contains(body, "Baraka") {
		t.Errorf("the export must carry the assistant's changes about this contact only: %s", body)
	}

	client.ActingAs(&owner).DeleteJSON(tests.Path(workspace, "/contacts/"+contact.ID.String()+"/personal-data"), map[string]string{"confirm": "ERASE"}).
		AssertRedirect(tests.Path(workspace, "/contacts"))

	reload := func(id uuid.UUID) models.AgentAction {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
			return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("id", id).First(ctx)
		})
	}
	for _, erased := range []models.AgentAction{updated, message, byPhone, byOldEmail} {
		after := reload(erased.ID)
		if after.Summary != "Erased" || string(after.Arguments.V) != "{}" || after.Previous != nil || after.Applied != nil {
			t.Errorf("%s still holds the contact's data: %q %s %v", erased.Tool, after.Summary, after.Arguments.V, after.Previous)
		}
		if after.Status == models.ActionProposed {
			t.Errorf("%s can still be confirmed after the erasure", erased.Tool)
		}
	}
	if kept := reload(unrelated.ID); kept.Summary != unrelated.Summary || kept.Previous == nil {
		t.Errorf("another contact's change was erased too: %+v", kept)
	}
}

func TestOldMessagesAreScrubbedAfterTheRetentionPeriod(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := phoneContact(t, client, workspace)
	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET message_retention_days = 90 WHERE id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
	for _, age := range []time.Duration{100 * 24 * time.Hour, 10 * 24 * time.Hour} {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			body := "Body"
			message := models.Message{WorkspaceID: workspace.ID, Channel: models.ChannelSMS, Direction: "inbound", Provider: "reach",
				BodyText: &body, Status: models.MessageReceived, SentAt: client.Now().Add(-age), ContactID: &contact.ID}
			return message, model.Create(ctx, &message)
		})
	}

	if err := actions.PurgeMessages(client.Context()); err != nil {
		t.Fatal(err)
	}

	kept := tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return db.SelectOne[int64](ctx, "SELECT count(*) FROM messages WHERE workspace_id = ? AND body_text IS NOT NULL", workspace.ID)
	})
	if kept != 1 {
		t.Errorf("kept %d message bodies, want 1", kept)
	}
}

func TestAnOptOutSurvivesAMergeAndStaysAppendOnly(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	kept := phoneContact(t, client, workspace)
	twin := phoneContact(t, client, workspace)
	client.ActingAs(&owner).From(tests.Path(workspace, "/contacts/"+twin.ID.String())).Post(tests.Path(workspace, "/contacts/"+twin.ID.String()+"/consents"), url.Values{
		"channel": {"sms"}, "status": {"withdrawn"}, "basis": {"consent"}, "source": {"Asked by phone"},
	}).AssertRedirectBack()

	client.ActingAs(&owner).From(tests.Path(workspace, "/duplicates")).Post(tests.Path(workspace, "/merges"), url.Values{
		"entity": {"contact"}, "survivor_id": {kept.ID.String()}, "duplicate_id": {twin.ID.String()},
	}).AssertRedirectBack()

	allowed := tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		allowed, _, err := actions.Reachable(ctx, workspace.ID, kept.ID, models.ChannelSMS, false)
		return allowed, err
	})
	if allowed {
		t.Error("the merged contact lost the opt-out")
	}

	err := tenancy.Run(client.Context(), workspace.ID, func(ctx context.Context) error {
		_, err := db.Exec(ctx, "UPDATE contact_consents SET status = 'granted' WHERE workspace_id = ?", workspace.ID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Errorf("rewriting consent history: err = %v", err)
	}
}
