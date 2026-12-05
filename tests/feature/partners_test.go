package feature_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/models"
	"app/tenancy"
	"app/tests"
)

func TestAPartnerRateIsEnteredAsAPercentage(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.EnablePartners(t, client, workspace)

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/partners"), url.Values{
			"name":               {"Reseller Ltd"},
			"status":             {"active"},
			"commission_percent": {"12.5"},
		}).
		AssertRedirectContains(tests.Path(workspace, "/partners/")).
		AssertValid()

	created := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Partner, error) {
		return model.Query[models.Partner]().WhereEq("name", "Reseller Ltd").First(ctx)
	})
	if created.CommissionBps != 1_250 {
		t.Errorf("commission_bps = %d, want 1250", created.CommissionBps)
	}

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/partners"), url.Values{
			"name":               {"Greedy"},
			"status":             {"active"},
			"commission_percent": {"101"},
		}).
		AssertInvalid("commission_percent")
}

func TestThePartnerPageShowsWhatTheyBroughtIn(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	tests.Deal(t, client, workspace, owner, "Through the reseller", 40_000, &reseller.ID)
	tests.Deal(t, client, workspace, owner, "Direct", 99_000, nil)

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/partners/"+reseller.ID.String())).
		AssertOK().
		AssertInertia("partners/Show").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("deals", 1).
				Equals("figures.open_value_minor", 40_000).
				Equals("figures.open_deals", 1)
		})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/partners")).
		AssertInertia("partners/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("partners.data", 1).
				Equals("partners.data.0.figures.open_value_minor", 40_000)
		})
}

func TestAProductIsAuthorizedOncePerPartner(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	item := tests.Product(t, client, workspace, "PAY", 1_000)
	page := tests.Path(workspace, "/partners/"+reseller.ID.String())
	path := page + "/products"

	client.ActingAs(&owner).
		From(page).
		Post(path, url.Values{"product_id": {item.ID.String()}, "commission_percent": {"20"}}).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		From(page).
		Post(path, url.Values{"product_id": {item.ID.String()}}).
		AssertInvalid("product_id")

	authorized := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.PartnerProduct, error) {
		return model.Query[models.PartnerProduct]().Get(ctx)
	})
	if len(authorized) != 1 {
		t.Fatalf("authorized %d products, want 1", len(authorized))
	}
	if authorized[0].CommissionBps == nil || *authorized[0].CommissionBps != 2_000 {
		t.Errorf("commission_bps = %v, want 2000", authorized[0].CommissionBps)
	}
}

func TestARemovedProductIsKeptAndCanBeAuthorizedAgain(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	item := tests.Product(t, client, workspace, "PAY", 1_000)
	page := tests.Path(workspace, "/partners/"+reseller.ID.String())
	path := page + "/products"

	client.ActingAs(&owner).
		From(page).
		Post(path, url.Values{"product_id": {item.ID.String()}, "commission_percent": {"20"}}).
		AssertRedirectBackWithoutErrors()

	first := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PartnerProduct, error) {
		return model.Query[models.PartnerProduct]().First(ctx)
	})

	client.ActingAs(&owner).
		From(page).
		Delete(path + "/" + first.ID.String()).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		Get(page).
		AssertInertia("partners/Show").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("authorized", 0)
		})

	client.ActingAs(&owner).
		From(page).
		Post(path, url.Values{"product_id": {item.ID.String()}}).
		AssertRedirectBackWithoutErrors()

	authorized := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.PartnerProduct, error) {
		return model.Query[models.PartnerProduct]().OrderBy("id").Get(ctx)
	})
	if len(authorized) != 2 {
		t.Fatalf("found %d authorizations, want 2", len(authorized))
	}
	if authorized[0].DeletedAt == nil {
		t.Error("the removed authorization lost its deleted_at")
	}
	if authorized[1].DeletedAt != nil {
		t.Errorf("deleted_at = %v, want nil", authorized[1].DeletedAt)
	}
	if authorized[1].CommissionBps != nil {
		t.Errorf("commission_bps = %v, want nil", *authorized[1].CommissionBps)
	}
}

func TestCommissionsMoveFromAccruedToApprovedToPaid(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Licences", 50_000, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())

	client.ActingAs(&owner).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"won"}}).
		AssertRedirectBackWithoutErrors()

	commission := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Query[models.Commission]().WhereEq("deal_id", sold.ID).First(ctx)
	})
	path := tests.Path(workspace, "/commissions/"+commission.ID.String())
	commissions := tests.Path(workspace, "/commissions")

	client.ActingAs(&owner).
		From(commissions).
		Put(path, url.Values{"status": {"approved"}}).
		AssertRedirectBackWithoutErrors()
	client.ActingAs(&owner).
		From(commissions).
		Put(path, url.Values{"status": {"paid"}, "reference": {"MPESA-QX12"}}).
		AssertRedirectBackWithoutErrors()
	client.ActingAs(&owner).
		From(commissions).
		Put(path, url.Values{"status": {"void"}}).
		AssertInvalid("status")

	paid := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Query[models.Commission]().WhereEq("id", commission.ID).First(ctx)
	})
	if paid.Status != models.CommissionPaid {
		t.Errorf("status = %s, want paid", paid.Status)
	}
	if paid.Reference == nil || *paid.Reference != "MPESA-QX12" {
		t.Errorf("reference = %v, want MPESA-QX12", paid.Reference)
	}
	if paid.ApprovedAt == nil || paid.PaidAt == nil {
		t.Errorf("approved_at = %v, paid_at = %v, want both set", paid.ApprovedAt, paid.PaidAt)
	}
}

func TestMembersCannotSettleCommissions(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Licences", 50_000, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())

	client.ActingAs(&seller).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"won"}}).
		AssertRedirectBackWithoutErrors()

	commission := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Query[models.Commission]().WhereEq("deal_id", sold.ID).First(ctx)
	})

	client.ActingAs(&seller).
		Put(tests.Path(workspace, "/commissions/"+commission.ID.String()), url.Values{"status": {"paid"}}).
		AssertForbidden()
}

func TestAWrittenCommissionAmountCannotBeChanged(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Licences", 50_000, &reseller.ID)

	err := tenancy.Run(client.Context(), workspace.ID, func(ctx context.Context) error {
		commission, err := actions.AccrueCommission(ctx, sold)
		if err != nil {
			return err
		}
		if commission == nil {
			t.Fatal("no commission accrued")
		}

		return model.Update(ctx, commission, db.Values{"amount_minor": 1})
	})

	if err == nil {
		t.Fatal("the trigger let the amount change")
	}
	if !strings.Contains(err.Error(), "commission amounts are immutable") {
		t.Errorf("error = %v, want the immutability trigger's message", err)
	}
}

func TestAPartnerWithOpenDealsCannotBeDeleted(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	tests.Deal(t, client, workspace, owner, "Licences", 50_000, &reseller.ID)

	client.ActingAs(&owner).
		Delete(tests.Path(workspace, "/partners/"+reseller.ID.String())).
		AssertInvalid("partner")
}

func TestPartnersStayOutOfAWorkspaceUntilItTurnsThemOn(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]
	token := apiToken(t, client, workspace, owner, models.AbilityWrite)

	client.ActingAs(&owner).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.partners", false)
	})
	for _, path := range []string{"/partners", "/commissions"} {
		client.ActingAs(&owner).Get(path).AssertNotFound()
	}
	client.WithToken(token).GetJSON("/api/v1/partners").AssertNotFound()
	client.WithToken(token).GetJSON("/api/v1/commissions").AssertNotFound()
	client.Get("/p/" + workspace.Slug + "/login").AssertNotFound()

	client.ActingAs(&member).From("/settings/workspace").PutJSON("/features", map[string]bool{"partners": true}).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/features", map[string]bool{"partners": true}).AssertRedirect("/settings/workspace")
	client.ActingAs(&owner).Get("/partners").AssertOK()
	client.WithToken(token).GetJSON("/api/v1/partners").AssertOK()
	client.Get("/p/" + workspace.Slug + "/login").AssertOK()

	partner := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 100_000, &partner.ID)

	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/features", map[string]bool{"partners": false}).AssertRedirect("/settings/workspace")
	client.AssertDatabaseHas("workspaces", db.Values{"id": workspace.ID, "partners_enabled": false})

	client.ActingAs(&owner).From("/deals").PostJSON("/deals", map[string]any{
		"title": "Sourced by a partner", "pipeline_stage_id": stage.ID, "partner_id": partner.ID,
	}).AssertInvalid("partner_id")

	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).PutJSON(page, map[string]any{
		"title": "Fleet tracking, renamed", "owner_id": owner.ID, "partner_id": nil,
	}).AssertRedirect(page)
	kept := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Find[models.Deal](ctx, deal.ID)
	})
	if kept.Title != "Fleet tracking, renamed" || kept.PartnerID == nil || *kept.PartnerID != partner.ID {
		t.Fatalf("after the edit the deal is %q with partner %v", kept.Title, kept.PartnerID)
	}

	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirect(page)
	commissions := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Commission]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if commissions != 0 {
		t.Fatalf("%d commissions accrued while partners were off", commissions)
	}

	client.ActingAs(&owner).GetJSON("/search?q=Savannah").AssertOK().AssertJSONCount("results", 0)
	client.ActingAs(&owner).Get("/").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("partners", 0).Equals("commission_owed", float64(0))
	})
}

func TestATurnedOffPartnerFeatureShowsNothingOfItsHistory(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	partner := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 100_000, nil)
	other := tests.Deal(t, client, workspace, owner, "Printers", 20_000, nil)
	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).PutJSON(page, map[string]any{"title": "Fleet tracking", "owner_id": owner.ID, "partner_id": partner.ID}).
		AssertRedirect(page)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		commission := models.Commission{
			WorkspaceID: workspace.ID, PartnerID: partner.ID, DealID: deal.ID, BaseMinor: 100_000, RateBps: 1_000, AmountMinor: 10_000, Currency: "KES",
		}
		return commission, model.Create(ctx, &commission)
	})
	quote := draftQuote(t, client, owner, workspace, deal)
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("deal.partner_id", partner.ID.String()).Count("commissions", 1).Count("lookups.partners", 1)
	})
	contact := tests.Contact(t, client, workspace, "Amani", new("amani@client.co.ke"))
	for _, contactID := range []*uuid.UUID{nil, &contact.ID} {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			message := models.Message{WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: "inbound", Provider: "google",
				Status: models.MessageReceived, SentAt: client.Now(), ContactID: contactID, PartnerID: &partner.ID, Snippet: new("Historic message")}
			return message, model.Create(ctx, &message)
		})
	}
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		if _, err := db.Exec(ctx, "UPDATE contacts SET partner_id = ? WHERE workspace_id = ? AND id = ?", partner.ID, workspace.ID, contact.ID); err != nil {
			return models.Activity{}, err
		}
		due := client.Now()
		task := models.Activity{
			WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Call the reseller", DueAt: &due,
			AssigneeID: &owner.ID, CreatorID: owner.ID, PartnerID: &partner.ID, CreatedAt: client.Now(), UpdatedAt: client.Now(),
		}
		return task, model.Create(ctx, &task)
	})

	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/features", map[string]bool{"partners": false}).AssertRedirect("/settings/workspace")
	token := client.WithToken(apiToken(t, client, workspace, owner, models.AbilityRead))

	client.ActingAs(&owner).Get(page).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("deal.partner_id", nil).Missing("deal.partner").Count("commissions", 0).Count("lookups.partners", 0)
	})
	token.GetJSON("/api/v1/deals/"+deal.ID.String()).AssertOK().AssertJSONPath("data.partner_id", nil)
	token.GetJSON("/api/v1/deals?partner_id="+partner.ID.String()).AssertOK().AssertJSONCount("data", 2)
	token.GetJSON("/api/v1/messages?partner_id="+partner.ID.String()).AssertOK().AssertJSONCount("data", 1).
		AssertJSONPath("data.0.contact_id", contact.ID.String()).AssertJSONPath("data.0.partner_id", nil)
	client.ActingAs(&owner).Get("/deals?view=list&partner=" + partner.ID.String()).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("deals.data", 2).Equals("filters.partner", nil)
	})
	responses := map[string]string{
		"deal page":       client.ActingAs(&owner).Get(page).AssertOK().Body,
		"other deal page": client.ActingAs(&owner).Get("/deals/" + other.ID.String()).AssertOK().Body,
		"board":           client.ActingAs(&owner).Get("/deals").AssertOK().Body,
		"list":            client.ActingAs(&owner).Get("/deals?view=list").AssertOK().Body,
		"export":          client.ActingAs(&owner).Get("/deals/export").AssertOK().Body,
		"quote page":      client.ActingAs(&owner).Get("/quotes/" + quote.ID.String()).AssertOK().Body,
		"api deal":        token.GetJSON("/api/v1/deals/" + deal.ID.String()).AssertOK().Body,
		"api deals":       token.GetJSON("/api/v1/deals").AssertOK().Body,
		"contacts":        client.ActingAs(&owner).Get("/contacts").AssertOK().Body,
		"contact page":    client.ActingAs(&owner).Get("/contacts/" + contact.ID.String()).AssertOK().Body,
		"contact export":  client.ActingAs(&owner).Get("/contacts/export").AssertOK().Body,
		"personal data":   client.ActingAs(&owner).Get("/contacts/" + contact.ID.String() + "/personal-data").AssertOK().Body,
		"inbox":           client.ActingAs(&owner).Get("/inbox").AssertOK().Body,
		"activity export": client.ActingAs(&owner).Get("/tasks/export").AssertOK().Body,
		"dashboard":       client.ActingAs(&owner).Get("/").AssertOK().Body,
		"api contacts":    token.GetJSON("/api/v1/contacts").AssertOK().Body,
		"api contact":     token.GetJSON("/api/v1/contacts/" + contact.ID.String()).AssertOK().Body,
		"api activities":  token.GetJSON("/api/v1/timeline").AssertOK().Body,
		"api activity":    token.GetJSON("/api/v1/timeline/" + task.ID.String()).AssertOK().Body,
	}
	for name, body := range responses {
		if strings.Contains(body, partner.ID.String()) || strings.Contains(body, "Savannah") {
			t.Errorf("the %s still shows the partner", name)
		}
	}
}
