package feature_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestATaskNeedsADueDate(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/activities"), url.Values{
			"kind":    {"task"},
			"subject": {"Send the proposal"},
		}).
		AssertInvalid("due_at")
}

func TestDueTimesAreReadInTheWorkspaceTimezone(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	sold := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)
	page := tests.Path(workspace, "/activities")

	client.ActingAs(&owner).
		From(page).
		Post(page, url.Values{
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
	page := tests.Path(workspace, "/activities")

	client.ActingAs(&owner).
		From(page).
		Post(page, url.Values{"kind": {"call"}, "subject": {"Intro call"}}).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		From(page).
		Post(page, url.Values{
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
		AssertInertia("activities/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("agenda.overdue", 1)
		})

	client.ActingAs(&owner).
		From(page).
		Post(tests.Path(workspace, "/activities/"+task.ID.String()+"/completion"), nil).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		Get(page).
		AssertInertia("activities/Index").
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

	client.ActingAs(&owner).Get("/activities?view=week").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar.start", "2026-11-30").Count("calendar.activities", 106)
	})
	client.ActingAs(&owner).Get("/activities?view=week&week=2026-12-09").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar.start", "2026-12-07").Count("calendar.activities", 1)
	})
	client.ActingAs(&owner).Get("/activities").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar", nil)
	})
	client.ActingAs(&owner).Get("/activities?view=month").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("calendar", nil)
	})
}
