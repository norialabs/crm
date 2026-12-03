package feature_test

import (
	"context"
	"net/url"
	"testing"
	"uuid"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/handlers/access"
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

func TestReadTokensCannotWriteAndRevokedTokensStopWorking(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	read := apiToken(t, client, workspace, owner, models.AbilityRead)

	client.GetJSON("/api/v1/deals").AssertUnauthorized()
	client.WithToken("noria_wrong").GetJSON("/api/v1/deals").AssertUnauthorized()
	client.WithToken(read).GetJSON("/api/v1/organizations").AssertOK()
	client.WithToken(read).PostJSON("/api/v1/organizations", map[string]string{"name": "Nope"}).AssertForbidden()

	token := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.APIToken, error) {
		return model.Query[models.APIToken]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/access")).
		Delete(tests.Path(workspace, "/tokens/"+token.ID.String()))

	client.WithToken(read).GetJSON("/api/v1/organizations").AssertUnauthorized()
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

	client.ActingAs(&member).From(back).Post(tests.Path(workspace, "/tokens"), url.Values{"name": {"SCIM"}, "ability": {"scim"}}).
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
