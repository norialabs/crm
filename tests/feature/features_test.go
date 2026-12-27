package feature_test

import (
	"context"
	"testing"

	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestWorkspaceModuleSelectionDependenciesAndGating(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	company := tests.Company(t, client, workspace, "Kilimo Ltd")
	deal := tests.Deal(t, client, workspace, owner, "Solar Quote", 50_000, nil)
	quote := draftQuote(t, client, owner, workspace, deal)
	person := tests.Contact(t, client, workspace, "Amina", nil)

	client.ActingAs(&member).PutJSON("/features", map[string]any{"enabled": []string{"whatsapp"}}).AssertForbidden()

	client.ActingAs(&owner).PutJSON("/features", map[string]any{"enabled": []string{"not_a_module"}}).AssertStatus(422)
	client.ActingAs(&owner).PutJSON("/features", map[string]any{"features": map[string]bool{"not_a_module": true}}).AssertStatus(422)

	// Pick an arbitrary subset; quotes requires deals, so deals is automatically enabled.
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).
		PutJSON("/features", map[string]any{"enabled": []string{"whatsapp", "products", "quotes"}}).
		AssertOK()

	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		ws, err := model.Find[models.Workspace](ctx, workspace.ID)
		if err != nil {
			return 0, err
		}
		features := ws.Features()
		if !features.Has(models.ModuleDeals) || !features.Has(models.ModuleQuotes) {
			t.Fatalf("expected quotes to auto-enable deals, got %+v", features)
		}
		if features.Has(models.ModuleCompanies) || features.Has(models.ModuleEmail) || features.Has(models.ModuleForms) {
			t.Fatalf("unexpected enabled module in %+v", features)
		}
		return 1, nil
	})

	for _, hidden := range []string{
		"/forecast",
		"/reports",
		"/outreach",
		"/companies",
		"/companies/" + company.ID.String(),
		"/tasks",
		"/partners",
		"/commissions",
		"/settings/forms",
		"/settings/records",
		"/records",
		"/settings/knowledge",
		"/settings/agents",
		"/suggestions",
		"/automations",
	} {
		client.ActingAs(&owner).Get(tests.Path(workspace, hidden)).AssertNotFound()
	}

	for _, visible := range []string{
		"/inbox",
		"/contacts",
		"/deals",
		"/settings/pipelines",
		"/products",
		"/quotes/" + quote.ID.String(),
	} {
		client.ActingAs(&owner).Get(tests.Path(workspace, visible)).AssertOK()
	}

	// Disabling deals cascades to quotes and forecast.
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).
		PutJSON("/features", map[string]any{"features": map[string]bool{"deals": false}}).
		AssertOK()

	for _, hidden := range []string{"/deals", "/settings/pipelines", "/quotes/" + quote.ID.String(), "/forecast"} {
		client.ActingAs(&owner).Get(tests.Path(workspace, hidden)).AssertNotFound()
	}

	// Channel sends respect disabled modules.
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/records/contact/"+person.ID.String()+"/messages"), map[string]any{
		"channel": "email",
		"to":      "amina@example.com",
		"subject": "Hello",
		"body":    "Hi there",
	}).AssertStatus(422)

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/records/contact/"+person.ID.String()+"/messages/phone"), map[string]any{
		"channel": "sms",
		"to":      "+254712345678",
		"body":    "Hi there",
	}).AssertStatus(422)

	// Disabling all channels hides all messages from the inbox instead of dropping the filter.
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		msg := models.Message{
			WorkspaceID: workspace.ID,
			Channel:     models.ChannelEmail,
			Direction:   "inbound",
			Provider:    "gmail",
			Status:      models.MessageReceived,
			SentAt:      client.Now(),
			ContactID:   &person.ID,
			Subject:     new("Hidden email"),
		}
		return 1, model.Create(ctx, &msg)
	})
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).
		PutJSON("/features", map[string]any{"features": map[string]bool{"whatsapp": false, "email": false, "sms": false}}).
		AssertOK()
	client.ActingAs(&owner).Get(tests.Path(workspace, "/inbox")).
		AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("messages.data", 0)
		})

	// Turning everything back on restores access with zero data loss.
	all := make([]string, 0, len(models.Modules))
	for _, mod := range models.Modules {
		all = append(all, mod.Key)
	}
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).
		PutJSON("/features", map[string]any{"enabled": all}).
		AssertOK()
	for _, visible := range []string{
		"/companies/" + company.ID.String(),
		"/quotes/" + quote.ID.String(),
		"/automations",
		"/forecast",
		"/reports",
		"/outreach",
		"/tasks",
		"/settings/forms",
		"/settings/records",
		"/settings/knowledge",
		"/settings/agents",
	} {
		client.ActingAs(&owner).Get(tests.Path(workspace, visible)).AssertOK()
	}

	// Creating a workspace with a custom module list stores it immediately.
	client.ActingAs(&owner).PostJSON("/workspaces", map[string]any{
		"name":     "Minimal Clinic",
		"currency": "KES",
		"modules":  []string{"whatsapp", "knowledge", "agents"},
	}).AssertRedirect("/")

	client.ActingAs(&owner).Get("/deals").AssertNotFound()
	client.ActingAs(&owner).Get("/companies").AssertNotFound()
	client.ActingAs(&owner).Get("/inbox").AssertOK()
	client.ActingAs(&owner).Get("/settings/knowledge").AssertOK()
	client.ActingAs(&owner).Get("/settings/agents").AssertOK()
}

func TestWorkspaceModuleGatingAppliesToTheRESTAPI(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Module API access")
	token := apiToken(t, client, workspace, owner, models.AbilityWrite)

	client.ActingAs(&owner).WithHeader("Referer", "/settings/workspace").
		PutJSON("/features", map[string]any{"enabled": []string{}}).AssertOK()

	api := client.WithToken(token)
	for _, path := range []string{"/api/v1/deals", "/api/v1/pipelines", "/api/v1/companies", "/api/v1/records", "/api/v1/products", "/api/v1/quotes"} {
		api.GetJSON(path).AssertNotFound()
	}
	api.PostJSON("/api/v1/deals", map[string]string{"title": "Should not be created"}).AssertNotFound()
	api.GetJSON("/api/v1/contacts").AssertOK()

	client.ActingAs(&owner).WithHeader("Referer", "/settings/workspace").
		PutJSON("/features", map[string]any{"enabled": []string{"quotes"}}).AssertOK()
	api.GetJSON("/api/v1/deals").AssertOK()
	api.GetJSON("/api/v1/quotes").AssertOK()
	api.GetJSON("/api/v1/companies").AssertNotFound()
}
