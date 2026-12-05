package feature_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestATaskNeedsADueDate(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/timeline"), url.Values{
			"kind":    {"task"},
			"subject": {"Send the proposal"},
		}).
		AssertInvalid("due_at")
}

func TestDueTimesAreReadInTheWorkspaceTimezone(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	sold := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)
	page := tests.Path(workspace, "/tasks")

	client.ActingAs(&owner).
		From(page).
		Post(tests.Path(workspace, "/timeline"), url.Values{
			"kind":    {"task"},
			"subject": {"Call the finance lead"},
			"due_at":  {"2026-12-10T09:00"},
			"deal_id": {sold.ID.String()},
		}).
		AssertRedirectBackWithoutErrors()

	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("subject", "Call the finance lead").First(ctx)
	})

	if task.DueAt == nil || task.DueAt.UTC().Format(time.RFC3339) != "2026-12-10T06:00:00Z" {
		t.Errorf("due_at = %v, want 2026-12-10T06:00:00Z", task.DueAt)
	}
	if task.AssigneeID == nil || *task.AssigneeID != owner.ID {
		t.Errorf("assignee_id = %v, want %v", task.AssigneeID, owner.ID)
	}
	if task.CompletedAt != nil {
		t.Errorf("completed_at = %v, want nil", task.CompletedAt)
	}
}

func TestLoggedCallsAreCompleteAndTasksCanBeTickedOff(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	page := tests.Path(workspace, "/tasks")

	client.ActingAs(&owner).
		From(page).
		Post(tests.Path(workspace, "/timeline"), url.Values{"kind": {"call"}, "subject": {"Intro call"}}).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		From(page).
		Post(tests.Path(workspace, "/timeline"), url.Values{
			"kind":    {"task"},
			"subject": {"Follow up"},
			"due_at":  {"2020-01-01T09:00"},
		}).
		AssertRedirectBackWithoutErrors()

	call := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("subject", "Intro call").First(ctx)
	})
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("subject", "Follow up").First(ctx)
	})

	if call.CompletedAt == nil {
		t.Error("a logged call has no completed_at")
	}

	client.ActingAs(&owner).
		Get(page).
		AssertInertia("tasks/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("agenda.overdue", 1)
		})

	client.ActingAs(&owner).
		From(page).
		Post(tests.Path(workspace, "/timeline/"+task.ID.String()+"/completion"), nil).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		Get(page).
		AssertInertia("tasks/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("agenda.overdue", 0).Count("agenda.done", 1)
		})
}

func TestOfflineCapturesSyncOnceAsNotesAndTasks(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other, _ := tests.OwnerWithWorkspace(t, client, "Globex")
	batch := map[string]any{"items": []map[string]any{
		{"id": "01938a6e-0000-7000-8000-000000000001", "kind": "note", "text": "Met Amina at the expo\nWants a demo next week"},
		{"id": "01938a6e-0000-7000-8000-000000000002", "kind": "task", "text": "Send the price list"},
	}}

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/captures"), batch).AssertOK().AssertJSONPath("saved.1", "01938a6e-0000-7000-8000-000000000002")
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/captures"), batch).AssertOK()
	client.ActingAs(&other).WithHeader("X-Workspace", workspace.ID.String()).PostJSON("/captures", batch).AssertStatus(http.StatusConflict)
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/captures"), map[string]any{"items": []map[string]any{{"id": "nope", "kind": "call", "text": ""}}}).AssertUnprocessable()

	captured := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("source", "capture").OrderBy("external_id").Get(ctx)
	})
	if len(captured) != 2 {
		t.Fatalf("captured %d activities, want 2", len(captured))
	}
	if captured[0].Subject != "Met Amina at the expo" || captured[0].Body == nil || *captured[0].Body != "Wants a demo next week" || captured[0].CompletedAt == nil {
		t.Errorf("note = %+v", captured[0])
	}
	if captured[1].Kind != models.ActivityTask || captured[1].DueAt == nil || captured[1].CompletedAt != nil || captured[1].AssigneeID == nil {
		t.Errorf("task = %+v", captured[1])
	}
}

func TestTheWeekShowsEveryTaskDueInItWithoutACap(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		t.Fatal(err)
	}
	client.TravelTo(time.Date(2026, 12, 2, 10, 0, 0, 0, nairobi))

	plan := func(subject string, due time.Time, done bool) {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
			task := models.Activity{
				WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: subject,
				DueAt: &due, AssigneeID: &owner.ID, CreatorID: owner.ID,
			}
			if done {
				task.CompletedAt = &due
			}
			return task, model.Create(ctx, &task)
		})
	}
	thursday := time.Date(2026, 12, 3, 9, 0, 0, 0, nairobi)
	for index := range 105 {
		plan("Call back", thursday.Add(time.Duration(index)*time.Minute), false)
	}
	plan("Sent the proposal", time.Date(2026, 12, 6, 23, 30, 0, 0, nairobi), true)
	plan("Next week", time.Date(2026, 12, 7, 0, 30, 0, 0, nairobi), false)

	client.ActingAs(&owner).Get("/tasks?view=week").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar.start", "2026-11-30").Count("calendar.activities", 106)
	})
	client.ActingAs(&owner).Get("/tasks?view=week&week=2026-12-09").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar.start", "2026-12-07").Count("calendar.activities", 1)
	})
	client.ActingAs(&owner).Get("/tasks").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar", nil)
	})
	client.ActingAs(&owner).Get("/tasks?view=month").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar", nil)
	})
}

func TestTheTaskTableFiltersSortsAndPages(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		t.Fatal(err)
	}
	client.TravelTo(time.Date(2026, 12, 2, 10, 0, 0, 0, nairobi))
	deal := tests.Deal(t, client, workspace, owner, "Branch laptops", 50_000, nil)

	plan := func(subject string, kind models.ActivityKind, due time.Time, done bool, dealID *uuid.UUID) {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
			task := models.Activity{
				WorkspaceID: workspace.ID, Kind: kind, Subject: subject, DealID: dealID,
				DueAt: &due, AssigneeID: &owner.ID, CreatorID: owner.ID,
			}
			if done {
				task.CompletedAt = &due
			}
			return task, model.Create(ctx, &task)
		})
	}
	yesterday := time.Date(2026, 12, 1, 9, 0, 0, 0, nairobi)
	tomorrow := time.Date(2026, 12, 3, 9, 0, 0, 0, nairobi)
	plan("Chase the invoice", models.ActivityTask, yesterday, false, nil)
	plan("Send the proposal", models.ActivityTask, tomorrow, false, &deal.ID)
	plan("Demo call", models.ActivityCall, tomorrow.Add(time.Hour), false, &deal.ID)
	plan("Signed contract", models.ActivityTask, yesterday, true, nil)

	table := func(query string, check func(props *webtest.JSON)) {
		client.ActingAs(&owner).Get("/tasks?view=table&" + query).AssertOK().AssertInertiaMatches(check)
	}
	table("", func(props *webtest.JSON) {
		props.Count("table.data", 3).Equals("table.data.0.subject", "Chase the invoice")
	})
	table("status=overdue", func(props *webtest.JSON) {
		props.Count("table.data", 1).Equals("table.data.0.subject", "Chase the invoice")
	})
	table("status=done", func(props *webtest.JSON) { props.Count("table.data", 1) })
	table("status=all&sort=subject&dir=desc", func(props *webtest.JSON) {
		props.Count("table.data", 4).Equals("table.data.0.subject", "Signed contract")
	})
	table("kind=call", func(props *webtest.JSON) { props.Count("table.data", 1) })
	table("q=laptops+proposal", func(props *webtest.JSON) {
		props.Count("table.data", 1).Equals("table.data.0.subject", "Send the proposal")
	})
	table("per_page=10&sort=assignee&dir=desc", func(props *webtest.JSON) { props.Count("table.data", 3) })
	for _, column := range []string{"subject", "kind", "due", "assignee", "done", "created"} {
		client.ActingAs(&owner).Get("/tasks?view=table&status=all&sort=" + column).AssertOK()
	}
	client.ActingAs(&owner).Get("/tasks?q=invoice").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("agenda.overdue", 1).Count("agenda.upcoming", 0).Equals("table", nil)
	})
}

func TestATaskCanBeRescheduledAndReassigned(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	colleague := tests.MemberOf(t, client, workspace, models.RoleMember)
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		due := time.Now().Add(-time.Hour)
		task := models.Activity{
			WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Chase the invoice",
			DueAt: &due, AssigneeID: &owner.ID, CreatorID: owner.ID,
		}
		return task, model.Create(ctx, &task)
	})

	client.ActingAs(&owner).From("/tasks").Put("/timeline/"+task.ID.String(), url.Values{
		"kind": {"task"}, "subject": {"Chase the invoice again"}, "due_at": {"2027-01-04T09:00"},
		"assignee_id": {colleague.ID.String()},
	}).AssertRedirect("/tasks")

	moved := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("id", task.ID).First(ctx)
	})
	if moved.Subject != "Chase the invoice again" || moved.AssigneeID == nil || *moved.AssigneeID != colleague.ID ||
		moved.DueAt == nil || moved.DueAt.Year() != 2027 {
		t.Errorf("task = %+v", moved)
	}
}

func TestACallIsLoggedWithItsOutcomeOrScheduledForLater(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		t.Fatal(err)
	}
	client.TravelTo(time.Date(2026, 12, 2, 10, 0, 0, 0, nairobi))
	deal := tests.Deal(t, client, workspace, owner, "Branch laptops", 50_000, nil)
	log := func(values url.Values) *webtest.Response {
		values.Set("deal_id", deal.ID.String())
		return client.ActingAs(&owner).From("/deals/"+deal.ID.String()).Post("/timeline", values)
	}
	find := func(subject string) models.Activity {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
			return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("subject", subject).First(ctx)
		})
	}

	log(url.Values{"kind": {"call"}, "subject": {"Pricing questions"}, "call_outcome": {"connected"}, "call_minutes": {"12"}}).AssertRedirectBack()
	logged := find("Pricing questions")
	if logged.CompletedAt == nil || logged.CallOutcome == nil || *logged.CallOutcome != models.CallConnected ||
		logged.CallDirection == nil || *logged.CallDirection != models.CallOutbound || logged.DurationSeconds == nil || *logged.DurationSeconds != 720 {
		t.Fatalf("logged call = %+v", logged)
	}

	log(url.Values{"kind": {"call"}, "subject": {"Returned their call"}, "call_direction": {"inbound"}, "call_outcome": {"left_voicemail"}, "due_at": {"2026-12-01T16:30"}}).AssertRedirectBack()
	earlier := find("Returned their call")
	if earlier.CompletedAt == nil || !earlier.CompletedAt.Equal(time.Date(2026, 12, 1, 16, 30, 0, 0, nairobi)) || *earlier.CallDirection != models.CallInbound {
		t.Fatalf("back-dated call = %+v", earlier)
	}

	log(url.Values{"kind": {"call"}, "subject": {"Call to close"}, "call_outcome": {"connected"}, "call_minutes": {"5"}, "due_at": {"2026-12-03T09:00"}}).AssertRedirectBack()
	later := find("Call to close")
	if later.CompletedAt != nil || later.CallOutcome != nil || later.DurationSeconds != nil || later.DueAt == nil {
		t.Fatalf("scheduled call = %+v", later)
	}
	client.ActingAs(&owner).Get("/tasks").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("agenda.upcoming", 1).Equals("agenda.upcoming.0.subject", "Call to close")
	})

	log(url.Values{"kind": {"call"}, "subject": {"Bad"}, "call_outcome": {"hung_up"}}).AssertInvalid("call_outcome")
	log(url.Values{"kind": {"call"}, "subject": {"Bad"}, "call_minutes": {"5000"}}).AssertInvalid("call_minutes")
	log(url.Values{"kind": {"note"}, "subject": {"Just a note"}, "call_outcome": {"connected"}}).AssertRedirectBack()
	if note := find("Just a note"); note.CallOutcome != nil || note.CallDirection != nil {
		t.Errorf("a note kept call details: %+v", note)
	}
}
