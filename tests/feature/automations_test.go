package feature_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"

	"app/automations"
	"app/jobs"
	"app/mails"
	"app/models"
	"app/tests"
)

func createAutomation(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace, body map[string]any) models.Automation {
	t.Helper()

	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).
		PostJSON(tests.Path(workspace, "/automations"), body).AssertRedirectBack()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Automation, error) {
		return model.Query[models.Automation]().WhereEq("workspace_id", workspace.ID).OrderByDesc("created_at").First(ctx)
	})
}

func runsOf(t *testing.T, client *laraveltest.Client, workspace models.Workspace) []models.AutomationRun {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AutomationRun, error) {
		return model.Query[models.AutomationRun]().WhereEq("workspace_id", workspace.ID).OrderBy("ran_at").OrderBy("id").Get(ctx)
	})
}

func TestAStageAutomationCreatesATaskAndTagsTheDeal(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stages := tests.Stages(t, client, workspace)
	tag := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "Hot"}
		return tag, model.Create(ctx, &tag)
	})

	createAutomation(t, client, owner, workspace, map[string]any{
		"name": "Proposal follow-up", "trigger": "deal.stage_changed", "active": true,
		"conditions": []map[string]any{{"field": "pipeline_stage_id", "operator": "changed_to", "value": stages[2].ID.String()}},
		"actions": []map[string]any{
			{"kind": "create_task", "subject": "Call {{contact.first_name}} about {{deal.title}}", "due_in_days": 2},
			{"kind": "add_tag", "tag_id": tag.ID.String()},
		},
	})

	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	client.ActingAs(&owner).From(page).Put(page+"/stage", map[string][]string{"pipeline_stage_id": {stages[1].ID.String()}}).AssertRedirectBack()
	client.ActingAs(&owner).From(page).Put(page+"/stage", map[string][]string{"pipeline_stage_id": {stages[2].ID.String()}}).AssertRedirectBack()

	runs := runsOf(t, client, workspace)
	if len(runs) != 2 || runs[0].Status != "skipped" || runs[1].Status != "succeeded" {
		t.Fatalf("runs = %+v", runs)
	}

	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("deal_id", deal.ID).First(ctx)
	})
	if task.Subject != "Call  about Payroll" || task.AssigneeID == nil || *task.AssigneeID != owner.ID {
		t.Errorf("task = %q for %v", task.Subject, task.AssigneeID)
	}

	tagged := tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		return db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM taggings WHERE workspace_id = ? AND deal_id = ? AND tag_id = ?)", workspace.ID, deal.ID, tag.ID)
	})
	if !tagged {
		t.Error("the deal should be tagged")
	}

	history := tests.Events(t, client, workspace, deal.ID)
	last := history[len(history)-1]
	if last.Type != "deal.tags_changed" || last.Source != "automation" {
		t.Errorf("last event = %s from %s", last.Type, last.Source)
	}
}

func TestADealWonAutomationCreatesALinkedCustomRecord(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	kind := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.ObjectType, error) {
		kind := models.ObjectType{WorkspaceID: workspace.ID, Key: "contracts", Singular: "Contract", Plural: "Contracts"}
		return kind, model.Create(ctx, &kind)
	})

	createAutomation(t, client, owner, workspace, map[string]any{
		"name": "Won deal to contract", "trigger": "deal.won", "active": true,
		"actions": []map[string]any{
			{"kind": "create_object", "object_type_id": kind.ID.String(), "subject": "Contract - {{deal.title}}", "body": "Created on win"},
		},
	})

	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	client.ActingAs(&owner).From(page).Post(page+"/outcome", map[string][]string{"outcome": {"won"}}).AssertRedirectBack()

	created := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Object, error) {
		return model.Query[models.Object]().WhereEq("workspace_id", workspace.ID).WhereEq("object_type_id", kind.ID).First(ctx)
	})
	if created.Name != "Contract - Payroll" || created.DealID == nil || *created.DealID != deal.ID || created.OwnerID == nil || *created.OwnerID != owner.ID {
		t.Fatalf("created object = %+v", created)
	}
	if created.Notes == nil || *created.Notes != "Created on win" {
		t.Fatalf("created notes = %v", created.Notes)
	}

	history := tests.Events(t, client, workspace, created.ID)
	if len(history) == 0 || history[0].Type != "object.created" || history[0].Source != "automation" {
		t.Errorf("object history = %+v", history)
	}

	client.ActingAs(&owner).From(page).Delete(page + "/outcome").AssertRedirectBack()
	client.ActingAs(&owner).From(page).Post(page+"/outcome", map[string][]string{"outcome": {"won"}}).AssertRedirectBack()
	total := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Object]().WhereEq("workspace_id", workspace.ID).WhereEq("object_type_id", kind.ID).Count(ctx)
	})
	if total != 1 {
		t.Errorf("records after winning twice = %d, want 1", total)
	}
}

func TestOnlyManagersBuildAutomations(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&member).PostJSON(tests.Path(workspace, "/automations"), map[string]any{
		"name": "Nope", "trigger": "deal.won", "active": true, "actions": []map[string]any{{"kind": "notify_owner"}},
	}).AssertForbidden()
}

func TestStalledDealsTriggerOnceAndNotifyTheOwner(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stage := tests.Stages(t, client, workspace)[0]
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PipelineStage, error) {
		return stage, model.Update(ctx, &stage, db.Values{"rot_days": int16(3)})
	})
	createAutomation(t, client, owner, workspace, map[string]any{
		"name": "Stale alert", "trigger": "deal.rotting", "active": true,
		"actions": []map[string]any{{"kind": "notify_owner", "subject": "{{deal.title}} has gone quiet", "body": "Nothing moved in days."}},
	})
	tests.Deal(t, client, workspace, owner, "Quiet deal", 5_000, nil)

	client.Travel(4 * 24 * time.Hour)
	if err := automations.DetectStalled(client.Context()); err != nil {
		t.Fatal(err)
	}
	if err := automations.DetectStalled(client.Context()); err != nil {
		t.Fatal(err)
	}

	emails.AssertQueued(func(m mails.AutomationEmail, email mail.QueuedEmail) bool {
		return m.Subject == "Quiet deal has gone quiet" && email.HasTo(owner.Email)
	})
	emails.AssertQueuedTimes[mails.AutomationEmail](1)
}

func TestASequenceSendsItsStepsAndStopsWhenTheyReply(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		email, phone := "amani@client.co.ke", "+254711000222"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Amani", Email: &email, Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
	secret := reachSecret(t, client, workspace)

	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Onboarding", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{
			{"wait_days": 0, "channel": "email", "subject": "Welcome {{contact.first_name}}", "body": "Glad to have you."},
			{"wait_days": 2, "channel": "email", "subject": "Checking in", "body": "How is it going?"},
		},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	contactPage := tests.Path(workspace, "/contacts/"+contact.ID.String())
	client.ActingAs(&owner).From(contactPage).Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"),
		map[string][]string{"contact_id": {contact.ID.String()}}).AssertRedirectBack()
	client.ActingAs(&owner).From(contactPage).Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"),
		map[string][]string{"contact_id": {contact.ID.String()}}).AssertInvalid("contact_id")

	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	emails.AssertSent(func(m mails.MessageEmail, email *mail.Email) bool {
		return m.Subject == "Welcome Amani" && email.HasTo("amani@client.co.ke")
	})

	payload, _ := json.Marshal(map[string]any{
		"id": "evt_r", "type": "message.received", "created_at": client.Now(),
		"data": map[string]any{"id": "reply-1", "channel": "whatsapp", "direction": "inbound", "from": "0711 000 222", "text": "Thanks!"},
	})
	timestamp := fmt.Sprint(client.Now().Unix())
	client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
		PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

	enrollment := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if enrollment.Status != "stopped" || enrollment.StoppedReason == nil || *enrollment.StoppedReason != "They replied." {
		t.Errorf("enrollment = %s (%v)", enrollment.Status, enrollment.StoppedReason)
	}

	client.Travel(3 * 24 * time.Hour)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	emails.AssertSentTimes[mails.MessageEmail](1)
}

func TestARemovedMemberNoLongerSendsOrActsThroughSequencesAndAutomations(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	leaver := tests.MemberOf(t, client, workspace, models.RoleMember)
	lapsed := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	stages := tests.Stages(t, client, workspace)
	tag := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "Hot"}
		return tag, model.Create(ctx, &tag)
	})
	createAutomation(t, client, lapsed, workspace, map[string]any{
		"name": "Tag movers", "trigger": "deal.stage_changed", "active": true,
		"actions": []map[string]any{{"kind": "add_tag", "tag_id": tag.ID.String()}},
	})

	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Onboarding", "active": true,
		"steps": []map[string]any{{"wait_days": 1, "channel": "email", "subject": "Welcome", "body": "Glad to have you."}},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	enroll := func(by models.User, name string) uuid.UUID {
		contact := tests.Contact(t, client, workspace, name, new(strings.ToLower(name)+"@client.co.ke"))
		client.ActingAs(&by).From(tests.Path(workspace, "/contacts")).Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"),
			map[string][]string{"contact_id": {contact.ID.String()}}).AssertRedirectBack()
		return contact.ID
	}
	enrollment := func(contactID uuid.UUID) models.SequenceEnrollment {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
			return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contactID).First(ctx)
		})
	}
	leaverContact, lapsedContact := enroll(leaver, "Amani"), enroll(lapsed, "Baraka")

	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", leaver.ID).First(ctx)
	})
	client.WithoutRedirects().ActingAs(&owner).Delete(tests.Path(workspace, "/members/"+seat.ID.String())).AssertRedirectContains("/")
	if stopped := enrollment(leaverContact); stopped.Status != "stopped" || stopped.NextRunAt != nil {
		t.Errorf("removing a member stops what they enrolled: %s", stopped.Status)
	}

	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, "UPDATE memberships SET deleted_at = now() WHERE workspace_id = ? AND user_id = ?", workspace.ID, lapsed.ID)
	})
	client.Travel(2 * 24 * time.Hour)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if stopped := enrollment(lapsedContact); stopped.Status != "stopped" || stopped.StoppedReason == nil || !strings.Contains(*stopped.StoppedReason, "left the workspace") {
		t.Errorf("a step sent for someone no longer a member stops: %s (%v)", stopped.Status, stopped.StoppedReason)
	}
	emails.AssertSentTimes[mails.MessageEmail](0)

	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	client.ActingAs(&owner).From(page).Put(page+"/stage", map[string][]string{"pipeline_stage_id": {stages[1].ID.String()}}).AssertRedirectBack()
	if runs := runsOf(t, client, workspace); len(runs) != 1 || runs[0].Status != "failed" {
		t.Errorf("an automation cannot act as a creator who left: %+v", runs)
	}
	tagged := tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		return db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM taggings WHERE workspace_id = ? AND deal_id = ?)", workspace.ID, deal.ID)
	})
	if tagged {
		t.Error("the deal should not be tagged")
	}
}

func TestASequenceStepThatFailsToSendNeverAdvances(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"REACH_KEY": "reach_test_key", "REACH_URL": "https://reach.example.com"}))
	httpclienttest.New(client).Respond("reach.example.com/v1/messages", httpclienttest.JSON(map[string]any{
		"error": map[string]any{"message": "number unreachable"},
	}).WithStatus(422))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		phone := "+254711000222"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Amani", Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Onboarding", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{
			{"wait_days": 0, "channel": "whatsapp", "body": "Welcome aboard."},
			{"wait_days": 0, "channel": "task", "subject": "Call them", "body": "See how it went"},
		},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/contacts/"+contact.ID.String())).Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"),
		map[string][]string{"contact_id": {contact.ID.String()}}).AssertRedirectBack()

	for range 2 {
		if err := automations.AdvanceSequences(client.Context()); err != nil {
			t.Fatal(err)
		}
	}

	enrollment := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if enrollment.Status != "stopped" || enrollment.StepPosition != 0 || enrollment.StoppedReason == nil || !strings.Contains(*enrollment.StoppedReason, "could not be sent") {
		t.Errorf("enrollment = %s at %d (%v), want stopped at the step that failed", enrollment.Status, enrollment.StepPosition, enrollment.StoppedReason)
	}
	tasks := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).Count(ctx)
	})
	if tasks != 0 {
		t.Errorf("the step after a failed send ran anyway: %d tasks", tasks)
	}
}

func TestDelayedAutomationActionsRunRelativeToTrigger(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stages := tests.Stages(t, client, workspace)
	tagNow := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "Now"}
		return tag, model.Create(ctx, &tag)
	})
	tagTen := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "Ten"}
		return tag, model.Create(ctx, &tag)
	})
	tagTwenty := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "Twenty"}
		return tag, model.Create(ctx, &tag)
	})

	createAutomation(t, client, owner, workspace, map[string]any{
		"name": "Staggered tags", "trigger": "deal.stage_changed", "active": true,
		"actions": []map[string]any{
			{"kind": "add_tag", "tag_id": tagTen.ID.String(), "delay_minutes": 10},
			{"kind": "add_tag", "tag_id": tagNow.ID.String(), "delay_minutes": 0},
			{"kind": "add_tag", "tag_id": tagTwenty.ID.String(), "delay_minutes": 20},
		},
	})

	deal := tests.Deal(t, client, workspace, owner, "Fleet", 10_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	client.ActingAs(&owner).From(page).Put(page+"/stage", map[string][]string{"pipeline_stage_id": {stages[1].ID.String()}}).AssertRedirectBack()

	hasTag := func(tagID uuid.UUID) bool {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
			return db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM taggings WHERE workspace_id = ? AND deal_id = ? AND tag_id = ?)", workspace.ID, deal.ID, tagID)
		})
	}

	if !hasTag(tagNow.ID) || hasTag(tagTen.ID) || hasTag(tagTwenty.ID) {
		t.Fatalf("immediate action should run first without waiting behind delayed actions: now=%v ten=%v twenty=%v", hasTag(tagNow.ID), hasTag(tagTen.ID), hasTag(tagTwenty.ID))
	}
	if runs := runsOf(t, client, workspace); len(runs) != 1 || runs[0].Status != "succeeded" {
		t.Fatalf("automation run should be recorded immediately: %+v", runs)
	}

	client.Travel(11 * time.Minute)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if !hasTag(tagTen.ID) || hasTag(tagTwenty.ID) {
		t.Fatalf("only 10m action should have run at +11m: ten=%v twenty=%v", hasTag(tagTen.ID), hasTag(tagTwenty.ID))
	}

	client.Travel(10 * time.Minute)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if !hasTag(tagTwenty.ID) {
		t.Fatal("20m action should run at +21m relative to trigger, not cumulatively at +30m")
	}
}
