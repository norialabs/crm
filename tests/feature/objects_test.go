package feature_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func objectType(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace, singular, plural string) models.ObjectType {
	t.Helper()
	page := tests.Path(workspace, "/settings/objects")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/object-types"), map[string]any{"singular": singular, "plural": plural}).AssertRedirect(page)

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.ObjectType, error) {
		return model.Query[models.ObjectType]().WhereEq("workspace_id", workspace.ID).WhereEq("plural", plural).First(ctx)
	})
}

func objectNamed(t *testing.T, client *laraveltest.Client, workspace models.Workspace, name string) models.Object {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Object, error) {
		return model.Query[models.Object]().WhereEq("workspace_id", workspace.ID).WhereEq("name", name).First(ctx)
	})
}

func TestAWorkspaceDefinesItsOwnKindsOfRecords(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	buyer := tests.Organization(t, client, workspace, "Kilimo Traders")
	settings := tests.Path(workspace, "/settings/objects")

	client.ActingAs(&member).From(settings).PostJSON(tests.Path(workspace, "/object-types"), map[string]any{"singular": "Vehicle", "plural": "Vehicles"}).AssertForbidden()
	vehicles := objectType(t, client, owner, workspace, "Vehicle", "Vehicles")
	sites := objectType(t, client, owner, workspace, "Site", "Sites")
	if vehicles.Key != "vehicles" {
		t.Errorf("key = %s", vehicles.Key)
	}

	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/fields"), map[string]any{
		"entity": "object", "label": "Fuel", "kind": "choice", "options": []string{"Petrol", "Diesel"},
	}).AssertInvalid("object_type_id")
	for _, kind := range []models.ObjectType{vehicles, sites} {
		client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/fields"), map[string]any{
			"entity": "object", "object_type_id": kind.ID, "label": "Fuel", "kind": "choice", "options": []string{"Petrol", "Diesel"},
		}).AssertRedirect(settings)
	}
	client.ActingAs(&owner).Get(settings).AssertOK().AssertInertia("settings/Objects").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("types", 2).Count("types.0.fields", 1).Count("types.1.fields", 1)
	})
	client.ActingAs(&owner).Get(tests.Path(workspace, "/deals")).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("object_types", 2)
	})

	list := tests.Path(workspace, "/objects?type=vehicles")
	assertRedirected(t, client.WithoutRedirects().ActingAs(&member).From(list).PostJSON(tests.Path(workspace, "/objects"), map[string]any{
		"object_type_id": vehicles.ID, "name": "KDA 123A", "organization_id": buyer.ID, "notes": "Delivery van",
	}))
	van := objectNamed(t, client, workspace, "KDA 123A")
	if van.OwnerID == nil || *van.OwnerID != member.ID || van.OrganizationID == nil || *van.OrganizationID != buyer.ID {
		t.Fatalf("van = %+v", van)
	}
	client.ActingAs(&member).From(list).PostJSON(tests.Path(workspace, "/objects"), map[string]any{
		"object_type_id": vehicles.ID, "name": "Elsewhere", "organization_id": tests.Organization(t, client, other, "Their org").ID,
	}).AssertInvalid("organization_id")

	page := tests.Path(workspace, "/objects/"+van.ID.String())
	fuel := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CustomField, error) {
		return model.Query[models.CustomField]().WhereEq("workspace_id", workspace.ID).WhereEq("object_type_id", vehicles.ID).First(ctx)
	})
	client.ActingAs(&member).From(page).PutJSON(tests.Path(workspace, "/records/object/"+van.ID.String()+"/fields"), map[string]any{
		"values": map[string][]string{fuel.ID.String(): {"Diesel"}},
	}).AssertRedirect(page)
	client.ActingAs(&member).Get(page).AssertOK().AssertInertia("objects/Show").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("object.name", "KDA 123A").Equals("object.type.singular", "Vehicle").
			Count("extras.fields", 1).Equals("extras.fields.0.display", "Diesel").Count("extras.history", 2)
	})
	client.ActingAs(&member).Get(list).AssertOK().AssertInertia("objects/Index").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("objects.data", 1).Equals("type.plural", "Vehicles")
	})
	client.ActingAs(&member).Get(tests.Path(workspace, "/objects?type=sites")).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("objects.data", 0)
	})
	client.ActingAs(&member).GetJSON(tests.Path(workspace, "/search?q=KDA")).AssertOK().AssertJSONPath("results.0.entity", "object").
		AssertJSONPath("results.0.url", "/objects/"+van.ID.String())

	otherOwner := tests.MemberOf(t, client, other, models.RoleOwner)
	client.ActingAs(&otherOwner).Get(tests.Path(other, "/objects/"+van.ID.String())).AssertNotFound()

	client.ActingAs(&member).From(page).PutJSON(page, map[string]any{"object_type_id": vehicles.ID, "name": "KDA 123B", "owner_id": member.ID}).AssertRedirect(page)
	client.ActingAs(&member).From(page).Delete(page).AssertRedirect(list)
	client.ActingAs(&member).Get(page).AssertNotFound()
	assertRedirected(t, client.WithoutRedirects().ActingAs(&member).From(list).Post(tests.Path(workspace, "/records/object/"+van.ID.String()+"/restoration"), nil))
	if restored := objectNamed(t, client, workspace, "KDA 123B"); restored.DeletedAt != nil {
		t.Error("a deleted record comes back from Undo")
	}
}

func TestTheAssistantAddsCustomRecordsWithTheirFields(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	vehicles := objectType(t, client, owner, workspace, "Vehicle", "Vehicles")
	settings := tests.Path(workspace, "/settings/objects")
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/fields"), map[string]any{
		"entity": "object", "object_type_id": vehicles.ID, "label": "Fuel", "kind": "choice", "options": []string{"Petrol", "Diesel"},
	}).AssertRedirect(settings)
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"applies_changes": true}).AssertRedirectBack()

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "list_records", map[string]any{})),
		fake.reply("", fake.call("call_2", "create_record", map[string]any{"kind": "vehicle", "name": "KDB 456B", "fields": map[string]string{"fuel": "Petrol"}})),
		fake.reply("Added KDB 456B."),
	}
	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Add the petrol van KDB 456B"}).AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()

	if kinds := fmt.Sprint(fake.requests[1]["messages"]); !strings.Contains(kinds, "Vehicles") || !strings.Contains(kinds, "Fuel") {
		t.Errorf("list_records must name the kinds and their fields: %s", kinds)
	}
	if len(reply.Actions) != 1 || reply.Actions[0].Status != "applied" || !strings.HasPrefix(reply.Actions[0].Path, "/objects/") {
		t.Fatalf("actions = %+v", reply.Actions)
	}
	van := objectNamed(t, client, workspace, "KDB 456B")
	client.ActingAs(&owner).Get(tests.Path(workspace, "/objects/"+van.ID.String())).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("extras.fields.0.display", "Petrol")
	})
}
