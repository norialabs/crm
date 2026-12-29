package feature_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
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
	buyer := tests.Company(t, client, workspace, "Kilimo Traders")
	person := tests.Contact(t, client, workspace, "Achieng", nil)
	quote := draftQuote(t, client, owner, workspace, sold)

	screens := []struct{ rest, component string }{
		{"", "Dashboard"},
		{"/deals", "deals/Index"},
		{"/deals?view=list", "deals/Index"},
		{"/deals/" + sold.ID.String(), "deals/Show"},
		{"/companies", "companies/Index"},
		{"/contacts", "contacts/Index"},
		{"/partners", "partners/Index"},
		{"/partners/" + reseller.ID.String(), "partners/Show"},
		{"/commissions", "commissions/Index"},
		{"/products", "products/Index"},
		{"/tasks", "tasks/Index"},
		{"/settings/workspace", "settings/Workspace"},
		{"/settings/billing", "settings/Billing"},
		{"/settings/pipelines", "settings/Pipelines"},
		{"/settings/access", "settings/Access"},
		{"/settings/fields", "settings/Fields"},
		{"/settings/imports", "settings/Imports"},
		{"/companies/" + buyer.ID.String(), "companies/Show"},
		{"/contacts/" + person.ID.String(), "contacts/Show"},
		{"/quotes/" + quote.ID.String(), "quotes/Show"},
		{"/quotes/" + quote.ID.String() + "/print", "quotes/Public"},
		{"/forecast", "forecast/Show"},
		{"/inbox", "messages/Inbox"},
		{"/automations", "automations/Index"},
		{"/duplicates", "records/Duplicates"},
		{"/import/deals", "imports/New"},
		{"/account", "account/Show"},
		{"/settings/deleted", "settings/Deleted"},
		{"/notifications", "notifications/Index"},
		{"/suggestions", "suggestions/Index"},
		{"/settings/agents", "agents/Index"},
		{"/settings/records", "settings/Records"},
		{"/reports", "reports/Index"},
		{"/settings/forms", "settings/Forms"},
		{"/settings/templates", "settings/Templates"},
		{"/settings/knowledge", "settings/Knowledge"},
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

func TestTheDashboardShowsTheMonthsForecastDealsAtRiskAndWhoAwaitsAReply(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	month := date.Today(client.Context())

	committed := tests.Deal(t, client, workspace, owner, "Committed", 10_000, nil)
	shaky := tests.Deal(t, client, workspace, owner, "Shaky", 8_000, nil)
	healthy := tests.Deal(t, client, workspace, owner, "Healthy", 3_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		for deal, change := range map[*models.Deal]db.Values{
			&committed: {"expected_close_on": month},
			&shaky:     {"health_score": int16(35), "health_reasons": "No reply in 3 weeks"},
			&healthy:   {"health_score": int16(85)},
		} {
			if err := model.Update(ctx, deal, change); err != nil {
				return 0, err
			}
		}
		return 0, nil
	})
	won := tests.Deal(t, client, workspace, owner, "Won", 7_000, nil)
	page := "/deals/" + won.ID.String()
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()
	client.ActingAs(&owner).From("/forecast").Put("/deals/"+committed.ID.String()+"/forecast", url.Values{"category": {"commit"}}).AssertRedirectBack()
	client.ActingAs(&owner).From("/forecast").Put("/quotas", url.Values{"user_id": {owner.ID.String()}, "month": {month.Format("2006-01")}, "amount": {"50000"}}).
		AssertRedirectBack()

	waiting := tests.Contact(t, client, workspace, "Achieng", nil)
	answered := tests.Contact(t, client, workspace, "Baraka", nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return waiting, model.Update(ctx, &waiting, db.Values{"owner_id": owner.ID})
	})
	message := func(contact models.Contact, direction string, intent *string, at time.Time) {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			subject := "About the proposal"
			row := models.Message{
				WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: direction, Provider: "test", Subject: &subject,
				Status: models.MessageDelivered, SentAt: at, ContactID: &contact.ID, AIIntent: intent,
			}
			return row, model.Create(ctx, &row)
		})
	}
	buying := "buying"
	message(waiting, "inbound", &buying, client.Now().Add(-2*time.Hour))
	message(answered, "inbound", nil, client.Now().Add(-3*time.Hour))
	message(answered, "outbound", nil, client.Now().Add(-time.Hour))

	client.ActingAs(&owner).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("forecast.quota_minor", float64(50_000)).
			Equals("forecast.won_minor", float64(7_000)).
			Equals("forecast.commit_minor", float64(10_000)).
			Count("at_risk", 1).
			Equals("at_risk.0.title", "Shaky").
			Equals("at_risk.0.reasons", "No reply in 3 weeks").
			Equals("inbox.awaiting", float64(1)).
			Equals("inbox.buying", float64(1)).
			Equals("inbox.oldest.0.contact", "Achieng")
	})

	setVisibility(t, client, workspace, models.VisibleToOwner)
	client.ActingAs(&member).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("at_risk", 0).Equals("inbox.awaiting", float64(0))
	})
}
