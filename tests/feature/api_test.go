package feature_test

import (
	"context"
	"net/url"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/laraveltest"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/calls"
	"app/handlers/access"
	"app/mails"
	"app/models"
	"app/tests"
)

func apiToken(t *testing.T, client *laraveltest.Client, workspace models.Workspace, user models.User, ability models.TokenAbility) string {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (string, error) {
		plain, token := access.IssueToken(workspace.ID, user.ID, "Script", ability)
		return plain, model.Create(ctx, &token)
	})
}

func mustParse(t *testing.T, id string) uuid.UUID {
	t.Helper()

	parsed, err := uuid.Parse(id)
	if err != nil {
		t.Fatal(err)
	}

	return parsed
}

func TestTheAPIListsAndCreatesDealsWithFieldsAndTags(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Deal(t, client, workspace, owner, "Existing", 2_000, nil)
	stage := tests.Stages(t, client, workspace)[1]
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CustomField, error) {
		field := models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityDeal, Key: "region", Label: "Region", Kind: models.FieldText}
		return field, model.Create(ctx, &field)
	})
	api := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityWrite))

	api.GetJSON("/api/v1/me").AssertOK().AssertJSONPath("workspace.slug", workspace.Slug)
	api.GetJSON("/api/v1/deals").AssertOK().AssertJSONCount("data", 1)

	created := api.PostJSON("/api/v1/deals", map[string]any{
		"title":             "Fleet tracking",
		"pipeline_stage_id": stage.ID.String(),
		"value":             "4500",
		"fields":            map[string][]string{"region": {"Coast"}},
		"tags":              []string{"Priority"},
	}).AssertCreated().
		AssertJSONPath("data.title", "Fleet tracking").
		AssertJSONPath("data.value_minor", float64(4500)).
		AssertJSONPath("fields.0.display", "Coast").
		AssertJSONPath("tags.0.name", "Priority")
	id := created.JSON[map[string]any]()["data"].(map[string]any)["id"].(string)

	api.PatchJSON("/api/v1/deals/"+id, map[string]any{"title": "Fleet tracking, phase 1"}).
		AssertOK().
		AssertJSONPath("data.title", "Fleet tracking, phase 1").
		AssertJSONPath("data.value_minor", float64(4500)).
		AssertJSONPath("tags.0.name", "Priority")

	api.PostJSON("/api/v1/deals/"+id+"/outcome", map[string]string{"outcome": "won"}).AssertOK().AssertJSONPath("data.status", "won")
	api.PostJSON("/api/v1/deals", map[string]any{"title": ""}).AssertUnprocessable()

	history := tests.Events(t, client, workspace, mustParse(t, id))
	if history[0].Source != "api" {
		t.Errorf("source = %s, want api", history[0].Source)
	}
}

func TestActivityPatchPreservesExactCallDurationUnlessDurationIsSent(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	call := calls.Call{Source: "provider", ExternalID: "call-duration", Direction: models.CallInbound, Outcome: models.CallConnected, Seconds: 59}
	id, err := calls.Record(client.Context(), workspace.ID, call)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/timeline/" + id.String()
	api := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityWrite))
	api.PatchJSON(path, map[string]any{"subject": "Spoke with the lead"}).AssertOK().
		AssertJSONPath("data.subject", "Spoke with the lead").AssertJSONPath("data.duration_seconds", float64(59))
	api.PatchJSON(path, map[string]any{"call_minutes": 2}).AssertOK().AssertJSONPath("data.duration_seconds", float64(120))
	api.PatchJSON(path, map[string]any{"call_minutes": nil}).AssertOK().AssertJSONPath("data.duration_seconds", nil)
	api.GetJSON(path).AssertOK().AssertJSONPath("data.duration_seconds", nil)
}

func TestReadTokensCannotWriteAndRevokedTokensStopWorking(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	read := apiToken(t, client, workspace, owner, models.AbilityRead)

	client.GetJSON("/api/v1/deals").AssertUnauthorized()
	client.WithToken("noria_wrong").GetJSON("/api/v1/deals").AssertUnauthorized()
	client.WithToken(read).GetJSON("/api/v1/companies").AssertOK()
	client.WithToken(read).PostJSON("/api/v1/companies", map[string]string{"name": "Nope"}).AssertForbidden()

	token := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.APIToken, error) {
		return model.Query[models.APIToken]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/access")).
		Delete(tests.Path(workspace, "/tokens/"+token.ID.String()))

	client.WithToken(read).GetJSON("/api/v1/companies").AssertUnauthorized()
}

func TestTheAPICannotReachAnotherWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	theirs := tests.Deal(t, client, other, otherOwner, "Theirs", 1_000, nil)
	api := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityWrite))

	api.GetJSON("/api/v1/deals/" + theirs.ID.String()).AssertNotFound()
	api.GetJSON("/api/v1/deals").AssertJSONCount("data", 0)
}

func TestTokensAreIssuedFromSettingsAndShownOnce(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	back := tests.Path(workspace, "/settings/access")

	client.ActingAs(&member).From(back).Post(tests.Path(workspace, "/tokens"), url.Values{"name": {"Everything"}, "ability": {"everything"}}).
		AssertInvalid("ability")
	client.ActingAs(&owner).From(back).Post(tests.Path(workspace, "/tokens"), url.Values{"name": {"Zapier"}, "ability": {"write"}}).
		AssertRedirectBack()

	token := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.APIToken, error) {
		return model.Query[models.APIToken]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if token.Name != "Zapier" || len(token.TokenHash) != 64 {
		t.Errorf("token = %+v", token)
	}
}

func dataID(response *webtest.Response) string {
	return response.JSON[map[string]any]()["data"].(map[string]any)["id"].(string)
}

func TestTheAPISellsADealThroughLinesAQuoteAndItsCommission(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	product := tests.Product(t, client, workspace, "PAY", 10_000)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 0, &reseller.ID)
	api := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityWrite))
	path := "/api/v1/deals/" + deal.ID.String()

	line := dataID(api.PostJSON(path+"/products", map[string]any{"product_id": product.ID.String(), "quantity": 3}).
		AssertCreated().AssertJSONPath("data.quantity", float64(3)))
	api.PatchJSON(path+"/products/"+line, map[string]any{"quantity": 2}).AssertOK().AssertJSONPath("data.quantity", float64(2))
	api.GetJSON(path+"/products").AssertOK().AssertJSONCount("data", 1)
	api.GetJSON(path).AssertJSONPath("data.value_minor", float64(20_000))

	quote := api.PostJSON(path+"/quotes", nil).AssertCreated().AssertJSONCount("data.lines", 1)
	quoteID := dataID(quote)
	quotePath := "/api/v1/quotes/" + quoteID
	api.PatchJSON(quotePath, map[string]any{"title": "Payroll for Acme", "tax_percent": "16"}).AssertOK().
		AssertJSONPath("data.title", "Payroll for Acme").AssertJSONPath("data.tax_minor", float64(3_200))
	setup := api.PostJSON(quotePath+"/lines", map[string]any{"name": "Setup", "quantity": 1, "unit_price": "5000"}).AssertCreated().
		AssertJSONCount("data.lines", 2).AssertJSONPath("data.subtotal_minor", float64(25_000))
	setupID := setup.JSON[map[string]any]()["data"].(map[string]any)["lines"].([]any)[1].(map[string]any)["id"].(string)
	api.PatchJSON(quotePath+"/lines/"+setupID, map[string]any{"unit_price": "6000"}).AssertOK().AssertJSONPath("data.subtotal_minor", float64(26_000))
	api.DeleteJSON(quotePath+"/lines/"+setupID, nil).AssertOK().AssertJSONCount("data.lines", 1)
	api.GetJSON("/api/v1/quotes?deal_id="+deal.ID.String()).AssertOK().AssertJSONCount("data", 1)

	sent := api.PostJSON(quotePath+"/sending", map[string]string{"email": "Buyer@Client.co.ke"}).AssertOK().AssertJSONPath("data.status", "sent")
	if link, _ := sent.JSON[map[string]any]()["link"].(string); link == "" {
		t.Error("sending returned no public link")
	}
	emails.AssertQueuedTimes[mails.QuoteEmail](1)
	revised := dataID(api.PostJSON(quotePath+"/revision", nil).AssertCreated())
	api.DeleteJSON("/api/v1/quotes/"+revised, nil).AssertNoContent()

	api.DeleteJSON(path+"/products/"+line, nil).AssertNoContent()
	api.PostJSON(path+"/products", map[string]any{"product_id": product.ID.String(), "quantity": 1}).AssertCreated()
	api.PostJSON(path+"/outcome", map[string]string{"outcome": "won"}).AssertOK()
	commissions := api.GetJSON("/api/v1/commissions?partner_id="+reseller.ID.String()).AssertOK().AssertJSONCount("data", 1)
	commission := commissions.JSON[map[string]any]()["data"].([]any)[0].(map[string]any)["id"].(string)
	api.PatchJSON("/api/v1/commissions/"+commission, map[string]string{"status": "approved"}).AssertOK().AssertJSONPath("data.status", "approved")
	api.PatchJSON("/api/v1/commissions/"+commission, map[string]string{"status": "accrued"}).AssertUnprocessable()

	api.DeleteJSON("/api/v1/products/"+product.ID.String(), nil).AssertNoContent()
	api.GetJSON("/api/v1/products").AssertJSONCount("data", 0)
}

func TestTheAPIEditsTasksSendsMessagesAndRestores(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	api := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityWrite))

	task := dataID(api.PostJSON("/api/v1/timeline", map[string]any{"kind": "task", "subject": "Call", "due_at": "2026-12-10T09:00"}).AssertCreated())
	dueAt := api.PatchJSON("/api/v1/timeline/"+task, map[string]any{"subject": "Call the finance lead"}).AssertOK().
		AssertJSONPath("data.subject", "Call the finance lead").
		JSON[map[string]any]()["data"].(map[string]any)["due_at"].(string)
	parsedDueAt, err := time.Parse(time.RFC3339, dueAt)
	if err != nil || !parsedDueAt.Equal(time.Date(2026, 12, 10, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("want data.due_at to equal 2026-12-10T09:00:00+03:00, got %q (err=%v)", dueAt, err)
	}

	api.PostJSON("/api/v1/contacts/"+contact.ID.String()+"/messages", map[string]any{
		"channel": "email", "subject": "Proposal", "body": "Attached is the proposal.",
	}).AssertCreated().AssertJSONPath("data.subject", "Proposal")
	api.GetJSON("/api/v1/messages?contact_id="+contact.ID.String()).AssertOK().AssertJSONCount("data", 1)
	api.GetJSON("/api/v1/tags").AssertOK()

	api.DeleteJSON("/api/v1/contacts/"+contact.ID.String(), nil).AssertNoContent()
	client.WithToken(apiToken(t, client, workspace, member, models.AbilityWrite)).
		PostJSON("/api/v1/contacts/"+contact.ID.String()+"/restoration", nil).AssertNotFound()
	api.PostJSON("/api/v1/contacts/"+contact.ID.String()+"/restoration", nil).AssertNoContent()
	api.GetJSON("/api/v1/contacts/" + contact.ID.String()).AssertOK()
}
