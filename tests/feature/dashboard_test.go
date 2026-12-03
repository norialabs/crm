package feature_test

import (
	"net/url"
	"testing"

	"go.laravel.com/webtest"

	"app/tests"
)

func TestTheDashboardAddsUpThePipeline(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	tests.Deal(t, client, workspace, owner, "Open one", 10_000, nil)
	won := tests.Deal(t, client, workspace, owner, "Won one", 30_000, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+won.ID.String())

	client.ActingAs(&owner).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"won"}}).
		AssertRedirectBack()

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "")).
		AssertOK().
		AssertInertia("Dashboard").
		AssertProp("pipeline.open_deals", 1).
		AssertProp("pipeline.open_value_minor", 10_000).
		AssertProp("pipeline.weighted_value_minor", 1_000).
		AssertProp("this_month.won_deals", 1).
		AssertProp("this_month.won_value_minor", 30_000).
		AssertProp("commission_owed", 3_000).
		AssertProp("partners.0.won_value_minor", 30_000).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("months", 1).Count("stages", 5)
		})
}

func TestEveryScreenRendersForAFreshWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	tests.Product(t, client, workspace, "PAY", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, &reseller.ID)
	buyer := tests.Organization(t, client, workspace, "Kilimo Traders")
	person := tests.Contact(t, client, workspace, "Achieng", nil)
	quote := draftQuote(t, client, owner, workspace, sold)

	screens := []struct{ rest, component string }{
		{"", "Dashboard"},
		{"/deals", "deals/Index"},
		{"/deals?view=list", "deals/Index"},
		{"/deals/" + sold.ID.String(), "deals/Show"},
		{"/organizations", "organizations/Index"},
		{"/contacts", "contacts/Index"},
		{"/partners", "partners/Index"},
		{"/partners/" + reseller.ID.String(), "partners/Show"},
		{"/commissions", "commissions/Index"},
		{"/products", "products/Index"},
		{"/activities", "activities/Index"},
		{"/settings", "settings/Workspace"},
		{"/settings/pipelines", "settings/Pipelines"},
		{"/settings/access", "settings/Access"},
		{"/settings/fields", "settings/Fields"},
		{"/settings/imports", "settings/Imports"},
		{"/organizations/" + buyer.ID.String(), "organizations/Show"},
		{"/contacts/" + person.ID.String(), "contacts/Show"},
		{"/quotes/" + quote.ID.String(), "quotes/Show"},
		{"/quotes/" + quote.ID.String() + "/print", "quotes/Public"},
		{"/forecast", "forecast/Show"},
		{"/inbox", "messages/Inbox"},
		{"/automations", "automations/Index"},
		{"/duplicates", "records/Duplicates"},
		{"/import/deals", "imports/New"},
		{"/account", "account/Show"},
		{"/settings/trash", "settings/Trash"},
		{"/notifications", "notifications/Index"},
	}

	for _, screen := range screens {
		client.ActingAs(&owner).
			Get(tests.Path(workspace, screen.rest)).
			AssertOK().
			AssertInertia(screen.component).
			AssertProp("tenant.slug", workspace.Slug).
			AssertInertiaMatches(func(props *webtest.JSON) {
				props.Count("seats", 1)
			})
	}
}
