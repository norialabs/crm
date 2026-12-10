package feature_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
	"app/transfer"
)

func upload(t *testing.T, client *laraveltest.Client, user models.User, workspace models.Workspace, kind, name string, body []byte) string {
	t.Helper()

	response := client.WithoutRedirects().ActingAs(&user).
		Upload(tests.Path(workspace, "/import/"+kind), nil, webtest.File{Field: "file", Name: name, Content: body})
	assertRedirected(t, response)

	location := response.Header.Get("Location")
	if location == "" {
		t.Fatal("the upload did not lead to a review page")
	}

	return location
}

func assertRedirected(t *testing.T, response *webtest.Response) {
	t.Helper()

	if response.Status < 300 || response.Status >= 400 {
		t.Fatalf("want a redirect, got %d: %s", response.Status, response.Body)
	}
}

type cells = map[string]string

func rows(records ...cells) []cells {
	return records
}

func first[M any](t *testing.T, client *laraveltest.Client, workspace models.Workspace, scope func(*model.Builder[M]) *model.Builder[M]) M {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (M, error) {
		return scope(model.Query[M]().WhereEq("workspace_id", workspace.ID)).First(ctx)
	})
}

func count[M any](t *testing.T, client *laraveltest.Client, workspace models.Workspace, scope func(*model.Builder[M]) *model.Builder[M]) int {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return scope(model.Query[M]().WhereEq("workspace_id", workspace.ID)).Count(ctx)
	})
}

func all[M any](query *model.Builder[M]) *model.Builder[M] {
	return query
}

func TestAnUploadedCSVOpensAReviewWithItsColumnsMatched(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	review := upload(t, client, owner, workspace, "companies", "accounts.csv",
		[]byte("Company,E-mail,Town,Favourite colour\nTumaini Academy,office@tumaini.ac.ke,Nairobi,Blue\n"))

	client.ActingAs(&owner).Get(review).
		AssertOK().
		AssertInertia("imports/Review").
		AssertProp("file_name", "accounts.csv").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("rows", 1).Etc() }).
		AssertProp("rows.0.0", "Tumaini Academy").
		AssertProp("mapping.name", 0).
		AssertProp("mapping.email", 1).
		AssertProp("mapping.city", 2).
		AssertProp("mapping.website", nil)
}

func TestCSVFilesReadWithAnyCommonDelimiterAndABOM(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	review := upload(t, client, owner, workspace, "companies", "accounts.csv",
		[]byte("\xEF\xBB\xBFName;City\nAcme;Nairobi\n\n;\nGlobex;Mombasa\n"))

	client.ActingAs(&owner).Get(review).
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("headers", 2).Count("rows", 2).Etc() }).
		AssertProp("headers.0", "Name").
		AssertProp("headers.1", "City").
		AssertProp("rows.0.1", "Nairobi").
		AssertProp("rows.1.0", "Globex").
		AssertProp("mapping.name", 0).
		AssertProp("mapping.city", 1)
}

func TestJSONRecordsReadInFirstSeenKeyOrder(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	review := upload(t, client, owner, workspace, "companies", "accounts.json",
		[]byte(`[{"name":"Acme","seats":12},{"name":"Globex","active":true}]`))

	client.ActingAs(&owner).Get(review).
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("headers", 3).Count("rows", 2).Etc() }).
		AssertProp("headers.1", "seats").
		AssertProp("headers.2", "active").
		AssertProp("rows.0.1", "12").
		AssertProp("rows.0.2", "").
		AssertProp("rows.1.1", "").
		AssertProp("rows.1.2", "yes")
}

func TestDatesReadDayFirstUnlessTheYearLeads(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	review := upload(t, client, owner, workspace, "deals", "d.csv", []byte("Title\nw\nx\ny\nz\n"))

	client.ActingAs(&owner).
		PostJSON(review+"/check", map[string]any{"rows": rows(
			cells{"title": "Leap", "stage": "Proposal", "expected_close_on": "31/02/2026"},
			cells{"title": "Vague", "stage": "Proposal", "expected_close_on": "next week"},
		)}).
		AssertJSONPath("rows.0.issues.expected_close_on", "Use a date like 2026-03-01 or 01/03/2026.").
		AssertJSONPath("rows.1.issues.expected_close_on", "Use a date like 2026-03-01 or 01/03/2026.")

	written := []string{"2026-03-01", "01/03/2026", "1.3.26", "2026-03-01 14:30"}
	imported := []cells{}
	for _, raw := range written {
		imported = append(imported, cells{"title": "Close " + raw, "stage": "Proposal", "expected_close_on": raw})
	}
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).PostJSON(review, map[string]any{"rows": imported}))

	for _, raw := range written {
		deal := first(t, client, workspace, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return q.WhereEq("title", "Close "+raw)
		})
		if deal.ExpectedCloseOn == nil || deal.ExpectedCloseOn.String() != "2026-03-01" {
			t.Errorf("%q read as %v, want 2026-03-01", raw, deal.ExpectedCloseOn)
		}
	}
}

func TestFilesThatCannotBeReadAreRefusedAtUpload(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.WithoutRedirects().ActingAs(&owner).
		Upload(tests.Path(workspace, "/import/companies"), nil, webtest.File{Field: "file", Name: "empty.csv", Content: []byte("Name\n")}).
		AssertInvalid("file")

	client.WithoutRedirects().ActingAs(&owner).
		Upload(tests.Path(workspace, "/import/companies"), nil, webtest.File{Field: "file", Name: "accounts.pdf", Content: []byte("%PDF-1.4")}).
		AssertInvalid("file")

	client.ActingAs(&owner).Get(tests.Path(workspace, "/import/commissions")).AssertNotFound()
}

func TestTheCheckFlagsBadCellsAndSaysWhatEachRowWillDo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Company(t, client, workspace, "Tumaini Academy")
	review := upload(t, client, owner, workspace, "companies", "a.csv", []byte("Name\nx\ny\nz\nw\n"))

	client.ActingAs(&owner).
		PostJSON(review+"/check", map[string]any{
			"mode": "update",
			"rows": rows(
				cells{"name": "Tumaini Academy", "city": "Nakuru"},
				cells{"name": "Globex", "email": "not-an-email", "owner": "nobody@example.com"},
				cells{"name": "Initech", "country": "KE", "owner": owner.Email},
				cells{"name": "Ignored", "_skip": "1"},
			),
		}).
		AssertOK().
		AssertJSON(map[string]any{
			"counts": map[string]any{"new": 1, "update": 1, "skip": 1, "issue": 1},
			"rows": []any{
				map[string]any{"outcome": "update"},
				map[string]any{"outcome": "issue", "issues": map[string]any{
					"email": "Not a valid email address.",
					"owner": "No member called nobody@example.com.",
				}},
				map[string]any{"outcome": "new", "issues": map[string]any{}},
				map[string]any{"outcome": "skip"},
			},
		})
}

func TestImportingCreatesNewRecordsAndUpdatesOrSkipsMatches(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	existing := tests.Company(t, client, workspace, "Tumaini Academy")
	review := upload(t, client, owner, workspace, "companies", "a.csv", []byte("Name\nx\ny\n"))

	client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"mode": "skip", "rows": rows(
			cells{"name": "tumaini academy", "city": "Nakuru", "website": "tumaini.ac.ke"},
			cells{"name": "Globex", "phone": "+254 (712) 345-678", "owner": owner.Name},
		)}).
		AssertRedirect(tests.Path(workspace, "/companies"))

	skipped := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("id", existing.ID)
	})
	globex := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("name", "Globex")
	})
	imported := first(t, client, workspace, all[models.Import])

	if skipped.City != nil {
		t.Errorf("the skipped company's city = %q, want none", *skipped.City)
	}
	if globex.Phone == nil || *globex.Phone != "+254 712 345678" {
		t.Errorf("phone = %v, want +254 712 345678", globex.Phone)
	}
	if globex.OwnerID == nil || *globex.OwnerID != owner.ID {
		t.Errorf("owner = %v, want %v", globex.OwnerID, owner.ID)
	}
	if globex.ImportID == nil || *globex.ImportID != imported.ID {
		t.Errorf("import = %v, want %v", globex.ImportID, imported.ID)
	}
	if imported.CreatedCount != 1 || imported.UpdatedCount != 0 || imported.SkippedCount != 1 {
		t.Errorf("counts = (%d, %d, %d), want (1, 0, 1)", imported.CreatedCount, imported.UpdatedCount, imported.SkippedCount)
	}

	review = upload(t, client, owner, workspace, "companies", "b.csv", []byte("Name\nx\n"))
	response := client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"mode": "update", "rows": rows(
			cells{"name": "TUMAINI ACADEMY", "city": "Nakuru", "website": "tumaini.ac.ke"},
		)})
	assertRedirected(t, response)

	updated := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("id", existing.ID)
	})
	if updated.Name != "Tumaini Academy" {
		t.Errorf("name = %q, want Tumaini Academy", updated.Name)
	}
	if updated.City == nil || *updated.City != "Nakuru" {
		t.Errorf("city = %v, want Nakuru", updated.City)
	}
	if updated.Website == nil || *updated.Website != "https://tumaini.ac.ke" {
		t.Errorf("website = %v, want https://tumaini.ac.ke", updated.Website)
	}
	if updated.ImportID != nil {
		t.Errorf("import = %v, want none", *updated.ImportID)
	}
}

func TestAnImportWithFlaggedRowsSavesNothing(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	review := upload(t, client, owner, workspace, "companies", "a.csv", []byte("Name\nx\ny\n"))

	client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(cells{"name": "Globex"}, cells{"name": ""})}).
		AssertInvalid("rows")

	if companies := count(t, client, workspace, all[models.Company]); companies != 0 {
		t.Errorf("companies = %d, want 0", companies)
	}
	if imports := count(t, client, workspace, all[models.Import]); imports != 0 {
		t.Errorf("imports = %d, want 0", imports)
	}
}

func TestTheSameRecordTwiceInOneFileIsFlagged(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	review := upload(t, client, owner, workspace, "products", "p.csv", []byte("Code\nx\ny\n"))

	client.ActingAs(&owner).
		PostJSON(review+"/check", map[string]any{"rows": rows(
			cells{"name": "Tills", "code": "till"},
			cells{"name": "Tills again", "code": "TILL"},
		)}).
		AssertJSONPath("rows.1.issues.code", "Same as row 1. Keep one of them.")
}

func TestContactsAndDealsLinkToExistingRecordsByName(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	school := tests.Company(t, client, workspace, "Tumaini Academy")
	reseller := tests.Partner(t, client, workspace, "Lakeside Tech", 1_000)

	review := upload(t, client, owner, workspace, "contacts", "c.csv", []byte("First\nx\ny\n"))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(
			cells{"first_name": "Amina", "last_name": "Wekesa", "email": "Amina@Tumaini.ac.ke", "company": "tumaini academy"},
			cells{"first_name": "Otieno", "partner": "Lakeside Tech"},
		)}))

	amina := first(t, client, workspace, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
		return q.WhereEq("first_name", "Amina")
	})
	if amina.Email == nil || *amina.Email != "amina@tumaini.ac.ke" {
		t.Errorf("email = %v, want amina@tumaini.ac.ke", amina.Email)
	}
	if amina.CompanyID == nil || *amina.CompanyID != school.ID {
		t.Errorf("company = %v, want %v", amina.CompanyID, school.ID)
	}

	review = upload(t, client, owner, workspace, "deals", "d.csv", []byte("Title\nx\ny\n"))
	client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(
			cells{"title": "Second campus", "stage": "Proposal", "value": "Ksh 120,000", "company": "Tumaini Academy",
				"contact": "amina@tumaini.ac.ke", "expected_close_on": "30/06/2026"},
			cells{"title": "Old licence", "status": "Won", "closed_on": "2026-01-15", "value": "50000", "partner": "Lakeside Tech"},
		)}).
		AssertRedirect(tests.Path(workspace, "/deals?view=list"))

	open := first(t, client, workspace, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
		return q.WhereEq("title", "Second campus")
	})
	won := first(t, client, workspace, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
		return q.WhereEq("title", "Old licence")
	})
	commissions := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Commission, error) {
		return model.Query[models.Commission]().
			WhereEq("workspace_id", workspace.ID).WhereEq("partner_id", reseller.ID).Get(ctx)
	})

	if open.ValueMinor != 120_000 {
		t.Errorf("value = %d, want 120000", open.ValueMinor)
	}
	if open.ContactID == nil || *open.ContactID != amina.ID {
		t.Errorf("contact = %v, want %v", open.ContactID, amina.ID)
	}
	if open.OwnerID != owner.ID {
		t.Errorf("owner = %v, want %v", open.OwnerID, owner.ID)
	}
	if open.ExpectedCloseOn == nil || open.ExpectedCloseOn.String() != "2026-06-30" {
		t.Errorf("expected close = %v, want 2026-06-30", open.ExpectedCloseOn)
	}
	if won.Status != models.DealWon {
		t.Errorf("status = %q, want won", won.Status)
	}
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		t.Fatal(err)
	}
	if won.ClosedAt == nil || won.ClosedAt.In(nairobi).Format(time.DateOnly) != "2026-01-15" {
		t.Errorf("closed at = %v, want 2026-01-15 in Nairobi", won.ClosedAt)
	}
	if len(commissions) == 0 {
		t.Fatal("no commission accrued for the partner's won deal")
	}
	if commissions[0].AmountMinor != 5_000 {
		t.Errorf("commission = %d, want 5000", commissions[0].AmountMinor)
	}
}

func TestTasksNeedADueDateAndGetAnAssignee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	review := upload(t, client, owner, workspace, "timeline", "t.csv", []byte("Type\nx\ny\n"))

	client.ActingAs(&owner).
		PostJSON(review+"/check", map[string]any{"rows": rows(cells{"kind": "Task", "subject": "Call back"})}).
		AssertJSONPath("rows.0.issues.due_at", "Tasks need a due date.")

	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(
			cells{"kind": "task", "subject": "Call back", "due_at": "2026-06-02 10:00"},
			cells{"kind": "Note", "subject": "Met at the expo"},
		)}))

	task := first(t, client, workspace, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
		return q.WhereEq("subject", "Call back")
	})
	note := first(t, client, workspace, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
		return q.WhereEq("subject", "Met at the expo")
	})

	if task.AssigneeID == nil || *task.AssigneeID != owner.ID {
		t.Errorf("assignee = %v, want %v", task.AssigneeID, owner.ID)
	}
	if task.CompletedAt != nil {
		t.Errorf("the task is completed at %v, want open", *task.CompletedAt)
	}
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	if err != nil {
		t.Fatal(err)
	}
	if task.DueAt == nil || task.DueAt.In(nairobi).Format("2006-01-02 15:04") != "2026-06-02 10:00" {
		t.Errorf("due at = %v, want 2026-06-02 10:00 in Nairobi", task.DueAt)
	}
	if note.CompletedAt == nil {
		t.Error("the note is open, want completed")
	}
}

func TestExcelAndJSONFilesImportLikeCSV(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.EnablePartners(t, client, workspace)

	workbook, err := transfer.Write(transfer.FormatXLSX, transfer.Table{
		Headers: []string{"Product", "SKU", "List price", "Billing"},
		Rows:    [][]any{{"SchoolTrack", "school", 1250.5, "Yearly"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	review := upload(t, client, owner, workspace, "products", "catalog.xlsx", workbook)
	client.ActingAs(&owner).Get(review).
		AssertInertia("imports/Review").
		AssertProp("rows.0.2", "1250.5").
		AssertProp("mapping.price", 2).
		AssertProp("mapping.billing_period", 3)

	review = upload(t, client, owner, workspace, "partners", "partners.json",
		[]byte(`{"partners": [{"name": "Lakeside Tech", "commission rate": 12.5, "status": "active"}]}`))
	client.ActingAs(&owner).Get(review).
		AssertInertia("imports/Review").
		AssertProp("rows.0.1", "12.5").
		AssertProp("mapping.commission", 1).
		AssertProp("mapping.status", 2)
}

func TestADraftBelongsToItsWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stranger, elsewhere := tests.OwnerWithWorkspace(t, client, "Globex")
	review := upload(t, client, owner, workspace, "companies", "a.csv", []byte("Name\nx\n"))
	draft := review[strings.LastIndexByte(review, '/')+1:]

	client.ActingAs(&stranger).Get(tests.Path(elsewhere, "/import/companies/"+draft)).AssertNotFound()
	client.ActingAs(&owner).Get(tests.Path(workspace, "/import/contacts/"+draft)).AssertNotFound()
}

func TestUndoRemovesWhatAnImportCreatedButKeepsRecordsNowInUse(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	existing := tests.Company(t, client, workspace, "Tumaini Academy")

	review := upload(t, client, owner, workspace, "companies", "a.csv", []byte("Name\nx\ny\nz\n"))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(
			cells{"name": "Globex"},
			cells{"name": "Initech"},
			cells{"name": "Tumaini Academy", "city": "Nakuru"},
		)}))

	review = upload(t, client, owner, workspace, "products", "p.csv", []byte("Code\nx\n"))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(cells{"name": "Tills", "code": "TILL", "price": "2500"})}))

	initech := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("name", "Initech")
	})
	companiesImport := first(t, client, workspace, func(q *model.Builder[models.Import]) *model.Builder[models.Import] {
		return q.WhereEq("file_name", "a.csv")
	})
	productsImport := first(t, client, workspace, func(q *model.Builder[models.Import]) *model.Builder[models.Import] {
		return q.WhereEq("file_name", "p.csv")
	})
	inUse := tests.Deal(t, client, workspace, owner, "Initech rollout", 1_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, model.Update(ctx, &inUse, db.Values{"company_id": initech.ID})
	})

	client.ActingAs(&owner).Get(tests.Path(workspace, "/settings/imports")).
		AssertInertia("settings/Imports").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("imports", 2).Etc() }).
		AssertProp("imports.1.can_undo", true)

	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		Delete(tests.Path(workspace, fmt.Sprintf("/imports/%s", companiesImport.ID))))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		Delete(tests.Path(workspace, fmt.Sprintf("/imports/%s", productsImport.ID))))

	live := count(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.Scope(models.LiveCompanies)
	})
	kept := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("id", initech.ID)
	})
	untouched := first(t, client, workspace, func(q *model.Builder[models.Company]) *model.Builder[models.Company] {
		return q.WhereEq("id", existing.ID)
	})
	tills := first(t, client, workspace, func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
		return q.WhereEq("code", "TILL")
	})
	undone := first(t, client, workspace, func(q *model.Builder[models.Import]) *model.Builder[models.Import] {
		return q.WhereEq("id", companiesImport.ID)
	})

	if live != 2 {
		t.Errorf("live companies = %d, want 2", live)
	}
	if kept.DeletedAt != nil {
		t.Error("the company in use was removed")
	}
	if untouched.City == nil || *untouched.City != "Nakuru" {
		t.Errorf("city = %v, want Nakuru", untouched.City)
	}
	if untouched.DeletedAt != nil {
		t.Error("the updated company was removed")
	}
	if tills.ArchivedAt == nil {
		t.Error("the imported product is still active")
	}
	if undone.UndoneAt == nil {
		t.Error("the import is not marked undone")
	}
}

func TestOnlyTheImporterOrAManagerCanUndo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	colleague := tests.MemberOf(t, client, workspace, models.RoleMember)

	review := upload(t, client, seller, workspace, "companies", "a.csv", []byte("Name\nx\n"))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&seller).
		PostJSON(review, map[string]any{"rows": rows(cells{"name": "Globex"})}))
	imported := first(t, client, workspace, all[models.Import])
	undo := tests.Path(workspace, fmt.Sprintf("/imports/%s", imported.ID))

	client.WithoutRedirects().ActingAs(&colleague).Delete(undo).AssertForbidden()
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).Delete(undo))
}

func TestAnUndoneWonDealVoidsItsUnpaidCommission(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Partner(t, client, workspace, "Lakeside Tech", 1_000)
	review := upload(t, client, owner, workspace, "deals", "d.csv", []byte("Title\nx\n"))
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		PostJSON(review, map[string]any{"rows": rows(
			cells{"title": "Licence", "status": "won", "value": "1000", "partner": "Lakeside Tech"},
		)}))
	imported := first(t, client, workspace, all[models.Import])

	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).
		Delete(tests.Path(workspace, fmt.Sprintf("/imports/%s", imported.ID))))

	deals := count(t, client, workspace, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
		return q.Scope(models.LiveDeals)
	})
	commission := first(t, client, workspace, all[models.Commission])
	if deals != 0 {
		t.Errorf("live deals = %d, want 0", deals)
	}
	if commission.Status != models.CommissionVoid {
		t.Errorf("commission status = %q, want void", commission.Status)
	}
}

func TestListsExportAsCSVExcelOrJSONWithTheirFilters(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.EnablePartners(t, client, workspace)
	tests.Company(t, client, workspace, "Tumaini Academy")
	tests.Company(t, client, workspace, "Globex")

	csv := client.ActingAs(&owner).Get(tests.Path(workspace, "/companies/export?format=csv&q=tumaini")).
		AssertOK().
		AssertHeaderContains("Content-Disposition", "acme-companies-")
	if !strings.HasPrefix(csv.Body, "ID,Name,Website,Email,Phone,City,Country,Owner,Notes,Created") {
		t.Errorf("the CSV starts %q", csv.Body)
	}
	if !strings.Contains(csv.Body, "Tumaini Academy") || strings.Contains(csv.Body, "Globex") {
		t.Errorf("the filtered CSV is %q", csv.Body)
	}

	json := client.ActingAs(&owner).Get(tests.Path(workspace, "/companies/export?format=json")).AssertOK()
	records := json.JSON[[]map[string]any]()
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if records[0]["Name"] != "Globex" {
		t.Errorf("first record = %v, want Globex", records[0]["Name"])
	}

	xlsx := client.ActingAs(&owner).Get(tests.Path(workspace, "/deals/export?format=xlsx")).
		AssertOK().
		AssertHeaderContains("Content-Disposition", "acme-deals-")
	if !strings.HasPrefix(xlsx.Body, "PK") {
		t.Error("the Excel export is not a zip file")
	}

	for _, list := range []string{"contacts", "partners", "products", "tasks", "commissions"} {
		client.ActingAs(&owner).Get(tests.Path(workspace, "/"+list+"/export?format=csv")).AssertOK()
	}
}

func TestAnExportImportsBackAsMatches(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Product(t, client, workspace, "TILL", 250_000)
	tests.Product(t, client, workspace, "POS", 100_000)

	exported := client.ActingAs(&owner).Get(tests.Path(workspace, "/products/export?format=csv")).Body
	review := upload(t, client, owner, workspace, "products", "products.csv", []byte(exported))

	client.ActingAs(&owner).Get(review).
		AssertInertia("imports/Review").
		AssertProp("mapping.name", 1).
		AssertProp("mapping.code", 2).
		AssertProp("mapping.price", 4).
		AssertProp("mapping.billing_period", 6)
}

func TestTemplatesDownloadWithEveryField(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	template := client.ActingAs(&owner).Get(tests.Path(workspace, "/import/deals/template?format=csv")).
		AssertOK().
		AssertDownload("acme-deals-template.csv")
	if !strings.HasPrefix(template.Body, "Title,Pipeline,Stage,Value,Expected close,Status") {
		t.Errorf("the template starts %q", template.Body)
	}

	client.ActingAs(&owner).Get(tests.Path(workspace, "/import/deals/template?format=xlsx")).AssertOK()

	if partners := count(t, client, workspace, all[models.Partner]); partners != 0 {
		t.Errorf("partners = %d, want 0", partners)
	}
}

func TestImportingProductsIsForManagersLikeEditingThem(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&seller).Get(tests.Path(workspace, "/import/products")).AssertForbidden()
	client.WithoutRedirects().ActingAs(&seller).
		Upload(tests.Path(workspace, "/import/products"), nil, webtest.File{Field: "file", Name: "p.csv", Content: []byte("Name,Code\nTills,TILL\n")}).
		AssertForbidden()
	client.ActingAs(&seller).Get(tests.Path(workspace, "/import/deals")).AssertOK()
}

func TestAFileAtTheRowLimitChecksAndImportsInOneRequest(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	var file strings.Builder
	file.WriteString("Name,City\n")
	records := make([]cells, transfer.MaxRows)
	for index := range transfer.MaxRows {
		fmt.Fprintf(&file, "Company %d,Nairobi\n", index)
		records[index] = cells{"name": fmt.Sprintf("Company %d", index), "city": "Nairobi"}
	}
	review := upload(t, client, owner, workspace, "companies", "big.csv", []byte(file.String()))

	client.ActingAs(&owner).
		PostJSON(review+"/check", map[string]any{"rows": records}).
		AssertOK().
		AssertJSONPath("counts.new", transfer.MaxRows)

	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).PostJSON(review, map[string]any{"rows": records}))

	if imported := count(t, client, workspace, all[models.Company]); imported != transfer.MaxRows {
		t.Errorf("companies = %d, want %d", imported, transfer.MaxRows)
	}
}

func TestImportingCompaniesAttachesTags(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	csvData := "Name,City,Tags\nColnet Ltd,Nairobi,\"BillGrid Waste, Waste collection\"\nRunda Water,Nairobi,\"BillGrid Water, Water supply\"\n"
	review := upload(t, client, owner, workspace, "companies", "billgrid.csv", []byte(csvData))
	rows := []cells{
		{"name": "Colnet Ltd", "city": "Nairobi", "tags": "BillGrid Waste, Waste collection"},
		{"name": "Runda Water", "city": "Nairobi", "tags": "BillGrid Water, Water supply"},
	}
	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).PostJSON(review, map[string]any{"rows": rows}))

	if tags := count(t, client, workspace, all[models.Tag]); tags != 4 {
		t.Fatalf("tags = %d, want 4", tags)
	}
	if taggings := count(t, client, workspace, all[models.Tagging]); taggings != 4 {
		t.Fatalf("taggings = %d, want 4", taggings)
	}
}
