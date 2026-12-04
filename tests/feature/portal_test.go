package feature_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/mails"
	"app/models"
	"app/tests"
)

func portalSignIn(t *testing.T, client *laraveltest.Client, emails *mailtest.Fake, workspace models.Workspace, email string) *laraveltest.Client {
	t.Helper()
	browser := client.NewBrowser()
	base := "/p/" + workspace.Slug

	browser.Post(base+"/login", url.Values{"email": {email}}).AssertRedirect(base + "/login/code")

	var code string
	emails.AssertQueued(func(m mails.PortalCodeEmail, queued mail.QueuedEmail) bool {
		if queued.HasTo(email) {
			code = m.Code
		}
		return queued.HasTo(email)
	})

	browser.From(base+"/login/code").Post(base+"/login/code", url.Values{"code": {"000000"}}).AssertInvalid("code")
	browser.From(base+"/login/code").Post(base+"/login/code", url.Values{"code": {code}}).AssertRedirect(base)

	return browser
}

func TestPartnersSignInWithACodeAndSeeOnlyTheirOwnBusiness(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.EnablePartners(t, client, workspace)
	savannah := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	lakeside := tests.Partner(t, client, workspace, "Lakeside Tech", 1_000)
	tests.Deal(t, client, workspace, owner, "Savannah's deal", 50_000, &savannah.ID)
	tests.Deal(t, client, workspace, owner, "Lakeside's deal", 70_000, &lakeside.ID)
	won := tests.Deal(t, client, workspace, owner, "Savannah's win", 100_000, &savannah.ID)
	page := tests.Path(workspace, "/deals/"+won.ID.String())
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()

	partnerPage := tests.Path(workspace, "/partners/"+savannah.ID.String())
	client.ActingAs(&owner).From(partnerPage).Post(tests.Path(workspace, "/partners/"+savannah.ID.String()+"/portal-users"), url.Values{
		"email": {"wanjiku@savannah.co.ke"}, "name": {"Wanjiku Mwangi"},
	}).AssertRedirectBack()
	emails.AssertQueued(func(m mails.PortalInvitationEmail, queued mail.QueuedEmail) bool {
		return queued.HasTo("wanjiku@savannah.co.ke") && strings.HasSuffix(m.URL, "/p/"+workspace.Slug+"/login")
	})

	stranger := client.NewBrowser()
	stranger.Get("/p/" + workspace.Slug).AssertRedirect("/p/" + workspace.Slug + "/login")
	stranger.Post("/p/"+workspace.Slug+"/login", url.Values{"email": {"nobody@example.com"}}).AssertRedirect("/p/" + workspace.Slug + "/login/code")
	emails.AssertQueuedTimes[mails.PortalCodeEmail](0)

	partner := portalSignIn(t, client, emails, workspace, "wanjiku@savannah.co.ke")
	partner.Get("/p/" + workspace.Slug).AssertOK().AssertInertia("portal/Home").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("deals", 2).Count("commissions", 1).Equals("totals.accrued", float64(10_000))
	})

	statement := partner.Get("/p/" + workspace.Slug + "/statement").AssertOK()
	if body := statement.Body; !strings.Contains(string(body), "Savannah's win") || strings.Contains(string(body), "Lakeside") {
		t.Errorf("statement = %s", body)
	}

	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	partner.Get("/p/" + other.Slug).AssertNotFound()
	tests.EnablePartners(t, client, other)
	partner.Get("/p/" + other.Slug).AssertRedirect("/p/" + other.Slug + "/login")

	partner.Post("/p/"+workspace.Slug+"/logout", nil).AssertRedirect("/p/" + workspace.Slug + "/login")
	partner.Get("/p/" + workspace.Slug).AssertRedirect("/p/" + workspace.Slug + "/login")
	partner.Get("/p/" + workspace.Slug + "/statement").AssertRedirect("/p/" + workspace.Slug + "/login")
}

func TestARegisteredDealIsReviewedAndBecomesADeal(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	savannah := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	partnerPage := tests.Path(workspace, "/partners/"+savannah.ID.String())
	client.ActingAs(&owner).From(partnerPage).Post(tests.Path(workspace, "/partners/"+savannah.ID.String()+"/portal-users"), url.Values{
		"email": {"wanjiku@savannah.co.ke"}, "name": {"Wanjiku Mwangi"},
	})

	partner := portalSignIn(t, client, emails, workspace, "wanjiku@savannah.co.ke")
	home := "/p/" + workspace.Slug
	partner.From(home).Post(home+"/registrations", url.Values{
		"company_name": {"Tumaini Academy"}, "contact_name": {"Grace Atieno"}, "contact_email": {"grace@tumaini.ac.ke"}, "estimated_value": {"300000"},
	}).AssertRedirectBack()
	partner.From(home).Post(home+"/registrations", url.Values{"company_name": {"tumaini academy"}, "contact_name": {"Again"}}).AssertInvalid("company_name")

	registration := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.DealRegistration, error) {
		return model.Query[models.DealRegistration]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if registration.Status != models.RegistrationPending || registration.EstimatedValueMinor != 300_000 {
		t.Fatalf("registration = %+v", registration)
	}

	client.ActingAs(&owner).Get(partnerPage).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("registrations", 1).Count("portal_users", 1)
	})

	client.ActingAs(&owner).From(partnerPage).Put(tests.Path(workspace, "/registrations/"+registration.ID.String()), url.Values{"decision": {"approve"}}).AssertRedirectBack()
	client.ActingAs(&owner).From(partnerPage).Put(tests.Path(workspace, "/registrations/"+registration.ID.String()), url.Values{"decision": {"reject"}}).AssertInvalid("decision")

	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().With("organization", "contact").WhereEq("workspace_id", workspace.ID).WhereEq("title", "Tumaini Academy").First(ctx)
	})
	if deal.PartnerID == nil || *deal.PartnerID != savannah.ID || deal.ValueMinor != 300_000 || deal.Contact == nil || deal.Contact.FirstName != "Grace" {
		t.Errorf("deal = %+v", deal)
	}
	emails.AssertQueued(func(m mails.RegistrationDecisionEmail, queued mail.QueuedEmail) bool {
		return queued.HasTo("wanjiku@savannah.co.ke") && m.Approved
	})
}

func TestRevokedPortalAccessEndsTheSession(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	savannah := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	partnerPage := tests.Path(workspace, "/partners/"+savannah.ID.String())
	client.ActingAs(&owner).From(partnerPage).Post(tests.Path(workspace, "/partners/"+savannah.ID.String()+"/portal-users"), url.Values{
		"email": {"wanjiku@savannah.co.ke"}, "name": {"Wanjiku Mwangi"},
	})
	partner := portalSignIn(t, client, emails, workspace, "wanjiku@savannah.co.ke")

	user := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PortalUser, error) {
		return model.Query[models.PortalUser]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From(partnerPage).Delete(tests.Path(workspace, "/portal-users/"+user.ID.String())).AssertRedirectBack()

	partner.Get("/p/" + workspace.Slug).AssertRedirect("/p/" + workspace.Slug + "/login")
}
