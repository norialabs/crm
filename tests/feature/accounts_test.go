package feature_test

import (
	"context"
	"database/sql"
	"net/url"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestOrganizationsAreListedAndSearched(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Organization(t, client, workspace, "Kilimo Traders")
	tests.Organization(t, client, workspace, "Bahari Logistics")

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?q=kilimo")).
		AssertInertia("organizations/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("organizations.data", 1).
				Equals("organizations.data.0.name", "Kilimo Traders")
		})
}

func TestListsSortPageAndRememberTheirSizeInTheirLinks(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	for _, name := range []string{"Bahari Logistics", "Kilimo Traders", "Amani Foods", "Zuri Hotels", "Mwanga Solar"} {
		tests.Organization(t, client, workspace, name)
	}

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?sort=name&dir=desc&per_page=10")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("organizations.data", 5).
				Equals("organizations.data.0.name", "Zuri Hotels").
				Equals("organizations.data.4.name", "Amani Foods").
				Equals("filters.sort", "name").
				Equals("filters.per_page", float64(10))
		})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?sort=name&per_page=10&page=1")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Equals("organizations.data.0.name", "Amani Foods")
		})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?sort=dropped_table&per_page=7")).
		AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("organizations.data", 5).Equals("organizations.data.0.name", "Amani Foods")
		})
}

func TestSearchMatchesEveryWordAcrossColumns(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	kilimo := tests.Organization(t, client, workspace, "Kilimo Traders")
	email := "grace@kilimo.co.ke"
	grace := tests.Contact(t, client, workspace, "Grace", &email)
	tests.Contact(t, client, workspace, "Grace", nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return model.Query[models.Contact]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("id", grace.ID).
			Update(ctx, map[string]any{"organization_id": kilimo.ID})
	})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/contacts?q=grace+kilimo")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("contacts.data", 1).Equals("contacts.data.0.id", grace.ID.String())
		})
}

func TestAnOrganizationPageShowsItsPeopleAndDeals(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	customer := tests.Organization(t, client, workspace, "Kilimo Traders")

	client.ActingAs(&owner).
		From(tests.Path(workspace, "/contacts")).
		Post(tests.Path(workspace, "/contacts"), url.Values{
			"first_name":      {"Amina"},
			"last_name":       {"Otieno"},
			"organization_id": {customer.ID.String()},
		}).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations/"+customer.ID.String())).
		AssertInertia("organizations/Show").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("contacts", 1).
				Equals("contacts.0.first_name", "Amina").
				Count("deals", 0)
		})
}

func TestOwnersMustBeMembersOfTheWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stranger, _ := tests.OwnerWithWorkspace(t, client, "Globex")

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/organizations"), url.Values{
			"name":     {"Kilimo Traders"},
			"owner_id": {stranger.ID.String()},
		}).
		AssertInvalid("owner_id")

	colleague := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/organizations"), url.Values{
			"name":     {"Kilimo Traders"},
			"owner_id": {colleague.ID.String()},
			"country":  {"ke"},
		}).
		AssertRedirectContains(tests.Path(workspace, "/organizations/")).
		AssertValid()

	created := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		return model.Query[models.Organization]().WhereEq("name", "Kilimo Traders").First(ctx)
	})
	if created.OwnerID == nil || *created.OwnerID != colleague.ID {
		t.Errorf("owner_id = %v, want %v", created.OwnerID, colleague.ID)
	}
	if created.Country == nil || *created.Country != "KE" {
		t.Errorf("country = %v, want KE", created.Country)
	}
}

func TestDeletingIsRefusedWhileOpenDealsDependOnIt(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	customer := tests.Organization(t, client, workspace, "Kilimo Traders")
	sold := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)

	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return sold, model.Update(ctx, &sold, db.Values{"organization_id": customer.ID})
	})

	client.ActingAs(&owner).
		Delete(tests.Path(workspace, "/organizations/"+customer.ID.String())).
		AssertInvalid("organization")
}

func TestDeletedContactsDisappearFromLists(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).
		From(tests.Path(workspace, "/contacts")).
		Post(tests.Path(workspace, "/contacts"), url.Values{
			"first_name": {"Amina"},
			"email":      {"Amina@Example.com"},
		}).
		AssertRedirectBackWithoutErrors()

	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("first_name", "Amina").First(ctx)
	})
	if contact.Email == nil || *contact.Email != "amina@example.com" {
		t.Errorf("email = %v, want amina@example.com", contact.Email)
	}

	client.ActingAs(&owner).
		Delete(tests.Path(workspace, "/contacts/"+contact.ID.String())).
		AssertRedirect(tests.Path(workspace, "/contacts")).
		AssertValid()

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/contacts")).
		AssertInertia("contacts/Index").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("contacts.data", 0)
		})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/contacts/"+contact.ID.String())).
		AssertNotFound()
}

func TestOrganizationsWithNoDealYetCanBeListedOnTheirOwn(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	withDeal := tests.Organization(t, client, workspace, "Bahari Logistics")
	tests.Organization(t, client, workspace, "Kilimo Traders")
	dropped := tests.Organization(t, client, workspace, "Amani Foods")
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 10_000, nil)
	gone := tests.Deal(t, client, workspace, owner, "Old pitch", 5_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		if _, err := db.Exec(ctx, "UPDATE deals SET organization_id = ? WHERE workspace_id = ? AND id = ?", withDeal.ID, workspace.ID, deal.ID); err != nil {
			return nil, err
		}
		return db.Exec(ctx, "UPDATE deals SET organization_id = ?, deleted_at = now() WHERE workspace_id = ? AND id = ?", dropped.ID, workspace.ID, gone.ID)
	})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?no_deal=true")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("organizations.data", 2).
				Equals("organizations.data.0.name", "Amani Foods").
				Equals("organizations.data.1.name", "Kilimo Traders").
				Equals("filters.no_deal", true)
		})
}
