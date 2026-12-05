package feature_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

type reportResult struct {
	Rows []struct {
		Label string  `json:"label"`
		Value float64 `json:"value"`
	} `json:"rows"`
	Total     float64 `json:"total"`
	Truncated bool    `json:"truncated"`
	Unit      string  `json:"unit"`
	Spec      struct {
		Chart string `json:"chart"`
	} `json:"spec"`
}

func TestReportsCountAndTotalWhatPeopleCanSee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	won := tests.Deal(t, client, workspace, owner, "Won one", 300_000, nil)
	lost := tests.Deal(t, client, workspace, owner, "Lost one", 100_000, nil)
	tests.Deal(t, client, workspace, owner, "Open one", 200_000, nil)
	tests.Deal(t, client, workspace, member, "Member's", 50_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		_, err := db.Exec(ctx, "UPDATE deals SET status = 'won', closed_at = now() WHERE workspace_id = ? AND id = ?", workspace.ID, won.ID)
		if err != nil {
			return nil, err
		}
		return db.Exec(ctx, "UPDATE deals SET status = 'lost', closed_at = now() WHERE workspace_id = ? AND id = ?", workspace.ID, lost.ID)
	})
	preview := tests.Path(workspace, "/reports/preview")

	byOwner := client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "deals", "measure": "value", "group_by": "owner", "status": "any"}}).
		AssertOK().JSON[reportResult]()
	if byOwner.Unit != "money" || len(byOwner.Rows) != 2 || byOwner.Rows[0].Value != 600_000 || byOwner.Total != 650_000 || byOwner.Spec.Chart != "bar" {
		t.Fatalf("value by owner = %+v", byOwner)
	}
	rate := client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "deals", "measure": "win_rate", "group_by": "none"}}).
		AssertOK().JSON[reportResult]()
	if rate.Unit != "percent" || len(rate.Rows) != 1 || rate.Rows[0].Value != 50 || rate.Spec.Chart != "number" {
		t.Errorf("win rate = %+v", rate)
	}
	client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "contacts", "measure": "value"}}).AssertInvalid("spec")
	client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "invoices"}}).AssertInvalid("spec")
	monthly := client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "deals", "group_by": "month", "period": "this_year"}}).
		AssertOK().JSON[reportResult]()
	if len(monthly.Rows) != 1 || monthly.Rows[0].Value != 4 || monthly.Spec.Chart != "column" {
		t.Errorf("by month = %+v", monthly)
	}

	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET member_visibility = 'own' WHERE id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
	seen := client.ActingAs(&member).PostJSON(preview, map[string]any{"spec": map[string]any{"object": "deals", "measure": "count", "status": "any"}}).
		AssertOK().JSON[reportResult]()
	if len(seen.Rows) != 1 || seen.Rows[0].Value != 1 {
		t.Errorf("a member who sees only their own deals counts only those: %+v", seen)
	}
}

func TestSavedReportsPinToTheDashboardAndShareOnlyWhenAsked(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	spec := map[string]any{"object": "deals", "measure": "value", "group_by": "stage"}

	client.ActingAs(&owner).From(tests.Path(workspace, "/reports")).PostJSON(tests.Path(workspace, "/reports"), map[string]any{"name": "", "spec": spec}).AssertInvalid("name")
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/reports"), map[string]any{"name": "Pipeline by stage", "spec": spec, "pinned": true})
	report := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Report, error) {
		return model.Query[models.Report]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	page := tests.Path(workspace, "/reports/"+report.ID.String())

	client.ActingAs(&owner).Get(tests.Path(workspace, "")).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("reports", 1).Equals("reports.0.name", "Pipeline by stage").Equals("reports.0.result.rows.0.value", float64(900_000))
	})
	client.ActingAs(&member).Get(page).AssertNotFound()
	client.ActingAs(&member).Get(tests.Path(workspace, "/reports")).AssertOK().AssertInertia("reports/Index").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("reports", 0)
	})

	client.ActingAs(&owner).From(page).PutJSON(page, map[string]any{"name": "Pipeline by stage", "spec": spec, "pinned": true, "shared": true}).AssertRedirect(page)
	client.ActingAs(&member).Get(page).AssertOK().AssertInertia("reports/Show").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("editable", false).Equals("result.unit", "money")
	})
	client.ActingAs(&member).Get(tests.Path(workspace, "")).AssertInertiaMatches(func(props *webtest.JSON) { props.Count("reports", 0) })
	client.ActingAs(&member).From(page).PutJSON(page, map[string]any{"name": "Mine now", "spec": spec}).AssertForbidden()
	client.ActingAs(&otherOwner).Get(tests.Path(other, "/reports/"+report.ID.String())).AssertNotFound()

	client.ActingAs(&owner).From(page).Delete(page).AssertRedirect(tests.Path(workspace, "/reports"))
	client.ActingAs(&owner).Get(page).AssertNotFound()
}

func TestReportsAreAskedForInWords(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	fake.replies = []any{fake.text(map[string]any{
		"object": "deals", "measure": "value", "group_by": "owner", "date_field": "created", "period": "this_quarter",
		"status": "open", "chart": "bar", "owner_id": "", "pipeline_id": "",
	})}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/reports/plan"), map[string]any{"question": "Open pipeline by owner this quarter"}).
		AssertOK().AssertJSONPath("spec.group_by", "owner").AssertJSONPath("result.rows.0.value", float64(900_000))
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "member "+owner.Name+": "+owner.ID.String()) {
		t.Errorf("the planner must know the members to narrow by: %s", prompt)
	}

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "run_report", map[string]any{"object": "deals", "measure": "count", "group_by": "status"})),
		fake.reply("You have one open deal."),
	}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "How many deals by status?"}).AssertOK()
	if told := fmt.Sprint(fake.requests[2]["messages"]); !strings.Contains(told, "Open") || !strings.Contains(told, "Number of deals by status") {
		t.Errorf("run_report must hand back the grouped figures: %s", told)
	}
}

func TestReportTotalsCoverEveryGroupAndTimelinesKeepTheLatestPeriods(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	won := tests.Deal(t, client, workspace, owner, "Won one", 300_000, nil)
	lost := tests.Deal(t, client, workspace, member, "Lost one", 100_000, nil)
	tests.Deal(t, client, workspace, owner, "Open one", 200_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		if _, err := db.Exec(ctx, "UPDATE deals SET status = 'won', closed_at = now() WHERE workspace_id = ? AND id = ?", workspace.ID, won.ID); err != nil {
			return nil, err
		}
		if _, err := db.Exec(ctx, "UPDATE deals SET status = 'lost', closed_at = now() WHERE workspace_id = ? AND id = ?", workspace.ID, lost.ID); err != nil {
			return nil, err
		}
		if _, err := db.Exec(ctx, `WITH made AS (INSERT INTO organizations (id, workspace_id, name, created_at, updated_at)
            SELECT uuidv7(), ?, 'Account ' || g, now(), now() FROM generate_series(1, 30) g RETURNING id)
            INSERT INTO contacts (id, workspace_id, first_name, organization_id, created_at, updated_at) SELECT uuidv7(), ?, 'Buyer', id, now(), now() FROM made`,
			workspace.ID, workspace.ID); err != nil {
			return nil, err
		}
		return db.Exec(ctx, `INSERT INTO contacts (id, workspace_id, first_name, created_at, updated_at)
            SELECT uuidv7(), ?, 'Lead', now() - g * interval '1 week', now() FROM generate_series(1, 70) g`, workspace.ID)
	})
	preview := tests.Path(workspace, "/reports/preview")
	run := func(spec map[string]any) reportResult {
		t.Helper()
		return client.ActingAs(&owner).PostJSON(preview, map[string]any{"spec": spec}).AssertOK().JSON[reportResult]()
	}

	byOrganization := run(map[string]any{"object": "contacts", "group_by": "organization"})
	if len(byOrganization.Rows) != 25 || !byOrganization.Truncated || byOrganization.Total != 100 {
		t.Errorf("contacts by organization = %d rows, truncated %v, total %v", len(byOrganization.Rows), byOrganization.Truncated, byOrganization.Total)
	}

	weekly := run(map[string]any{"object": "contacts", "group_by": "week"})
	if len(weekly.Rows) != 60 || !weekly.Truncated || weekly.Total != 100 || weekly.Rows[59].Value != 30 || weekly.Rows[0].Label >= weekly.Rows[59].Label {
		t.Errorf("weekly = %d rows, truncated %v, total %v, last %+v", len(weekly.Rows), weekly.Truncated, weekly.Total, weekly.Rows[len(weekly.Rows)-1])
	}

	rate := run(map[string]any{"object": "deals", "measure": "win_rate", "group_by": "owner"})
	average := run(map[string]any{"object": "deals", "measure": "average_value", "group_by": "owner", "chart": "number"})
	if rate.Total != 50 || rate.Truncated || average.Total != 200_000 {
		t.Errorf("win rate total = %v, average total = %v", rate.Total, average.Total)
	}
}
