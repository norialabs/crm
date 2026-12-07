package feature_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/bootstrap"
	"app/commands"
	"app/mails"
	"app/models"
	"app/tenancy"
	"app/tests"
)

func TestRegisteringCreatesAWorkspaceWithAnOwnerAndAPipeline(t *testing.T) {
	client := tests.New(t)

	client.WithoutRedirects().
		WithSession(map[string]any{"pending_sign_up": map[string]any{"email": "wanjiku@example.com"}}).
		Post("/register", url.Values{
			"name":      {"Wanjiku Kamau"},
			"workspace": {"Noria Technologies"},
			"currency":  {"kes"},
		}).
		AssertRedirect("/")

	user, err := model.Query[models.User]().WhereEq("email", "wanjiku@example.com").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := model.Query[models.Workspace]().WhereEq("slug", "noria-technologies").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Currency != "KES" {
		t.Errorf("currency = %q, want KES", workspace.Currency)
	}

	seats := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	stages := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		pipeline, err := model.Query[models.Pipeline]().WhereEq("workspace_id", workspace.ID).First(ctx)
		if err != nil {
			return 0, err
		}

		return model.Query[models.PipelineStage]().WhereEq("pipeline_id", pipeline.ID).Count(ctx)
	})

	if len(seats) != 1 {
		t.Fatalf("seats = %d, want 1", len(seats))
	}
	if seats[0].UserID != user.ID {
		t.Errorf("seat user = %v, want %v", seats[0].UserID, user.ID)
	}
	if seats[0].Role != models.RoleOwner {
		t.Errorf("seat role = %q, want owner", seats[0].Role)
	}
	if stages != 5 {
		t.Errorf("stages = %d, want 5", stages)
	}
}

func TestASecondWorkspaceWithTheSameNameGetsItsOwnSlug(t *testing.T) {
	client := tests.New(t)
	_, first := tests.OwnerWithWorkspace(t, client, "Acme")
	_, second := tests.OwnerWithWorkspace(t, client, "Acme")

	if first.Slug != "acme" {
		t.Errorf("first slug = %q, want acme", first.Slug)
	}
	if second.Slug == first.Slug {
		t.Errorf("second slug = %q, want a slug of its own", second.Slug)
	}
	if !strings.HasPrefix(second.Slug, "acme-") {
		t.Errorf("second slug = %q, want it to start with acme-", second.Slug)
	}
}

func TestAWorkspaceOnlyTakesASupportedCurrency(t *testing.T) {
	client := tests.New(t)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).
		Post("/workspaces", url.Values{"name": {"Kampala office"}, "currency": {"UGX"}}).
		AssertInvalid("currency")

	client.ActingAs(&owner).
		Get("/workspaces?all=1").
		AssertProp("currencies", map[string]any{
			"EUR": map[string]any{"symbol": "€", "exponent": 2},
			"KES": map[string]any{"symbol": "Ksh", "exponent": 0},
			"USD": map[string]any{"symbol": "$", "exponent": 2},
		})
}

func TestOutsidersCannotOpenAWorkspace(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Globex")

	client.ActingAs(&outsider).Post("/workspaces/"+workspace.ID.String()+"/switch", nil).AssertNotFound()
	client.ActingAs(&outsider).Get("/workspaces/" + workspace.ID.String() + "/open?to=/settings").AssertNotFound()
	client.ActingAs(&outsider).Get("/settings/workspace").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Globex")
	})
}

func TestTheCurrentWorkspaceFollowsThePersonAcrossSwitches(t *testing.T) {
	client := tests.New(t)
	owner, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	globex, err := actions.CreateWorkspace(client.Context(), owner, "Globex", "USD")
	if err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&owner).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Acme").Count("seats", 2)
	})

	client.ActingAs(&owner).Post("/workspaces/"+globex.ID.String()+"/switch", nil).AssertRedirect("/")
	client.ActingAs(&owner).Get("/deals").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Globex")
	})

	client.ActingAs(&owner).WithHeader("X-Workspace", acme.ID.String()).
		PostJSON("/deals", map[string]string{"title": "Written from a stale tab"}).
		AssertStatus(http.StatusConflict).AssertJSONPath("message", "You switched to Globex in another tab, so nothing was saved here.")

	client.WithoutRedirects().ActingAs(&owner).Get("/workspaces/" + acme.ID.String() + "/open?to=/settings/workspace").AssertRedirect("/settings/workspace")
	client.ActingAs(&owner).Get("/").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Acme")
	})
	client.WithoutRedirects().ActingAs(&owner).Get("/workspaces/" + acme.ID.String() + "/open?to=//evil.example.com").AssertRedirect("/")

	deals := tests.Scoped(t, client, acme, func(ctx context.Context) (int, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", acme.ID).WhereEq("title", "Written from a stale tab").Count(ctx)
	})
	if deals != 0 {
		t.Error("a stale tab wrote into a workspace that is no longer current")
	}
}

func TestRowsAreInvisibleWithoutAWorkspaceInScope(t *testing.T) {
	client := tests.New(t)
	tests.OwnerWithWorkspace(t, client, "Acme")

	pipelines, err := model.Query[models.Pipeline]().Count(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	memberships, err := model.Query[models.Membership]().Count(client.Context())
	if err != nil {
		t.Fatal(err)
	}

	if pipelines != 0 {
		t.Errorf("pipelines = %d, want 0", pipelines)
	}
	if memberships != 0 {
		t.Errorf("memberships = %d, want 0", memberships)
	}
}

func TestAnInvitedPersonJoinsWithANewAccount(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	page := client.ActingAs(&owner).
		From(tests.Path(workspace, "/settings/workspace")).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {"Baraka@Example.com"}, "role": {"member"}}).
		AssertInertia("settings/Workspace").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("invitations", 1) }).
		AssertProp("invitations.0.email", "baraka@example.com")
	if page.Flash[string]("invitation_url") == "" {
		t.Error("want an invitation_url flash")
	}

	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "baraka@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	client.Get("/invitations/"+token).
		AssertInertia("invitations/Accept").
		AssertProp("email", "baraka@example.com").
		AssertProp("workspace", "Acme")

	client.WithoutRedirects().
		Post("/invitations/"+token, url.Values{"name": {"Baraka"}}).
		AssertRedirect(tests.Path(workspace, ""))

	joined, err := model.Query[models.User]().WhereEq("email", "baraka@example.com").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", joined.ID).
			First(ctx)
	})
	if seat.Role != models.RoleMember {
		t.Errorf("seat role = %q, want member", seat.Role)
	}

	client.Get("/invitations/" + token).AssertNotFound()
}

func TestAnInvitationOnlyWorksForTheAddressItWasSentTo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	someoneElse, _ := tests.OwnerWithWorkspace(t, client, "Globex")
	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "baraka@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	client.WithoutRedirects().
		ActingAs(&someoneElse).
		Post("/invitations/"+token, url.Values{"signed_in": {"1"}}).
		AssertInvalid("signed_in")
}

func TestMembersCannotInviteOrChangeRoles(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&seller).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {"x@example.com"}, "role": {"member"}}).
		AssertForbidden()
}

func TestAdminsCannotMakeOwners(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	admin := tests.MemberOf(t, client, workspace, models.RoleAdmin)

	client.ActingAs(&admin).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {"x@example.com"}, "role": {"owner"}}).
		AssertForbidden()
}

func TestTheLastOwnerCannotStepDown(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	client.WithoutRedirects().
		ActingAs(&owner).
		Delete(tests.Path(workspace, "/members/"+seat.ID.String())).
		AssertInvalid("member")
}

func TestRemovingAMemberHandsTheirDealsToWhoeverRemovedThem(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	theirs := tests.Deal(t, client, workspace, seller, "Payroll", 1_000, nil)
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", seller.ID).
			First(ctx)
	})

	client.WithoutRedirects().
		ActingAs(&owner).
		Delete(tests.Path(workspace, "/members/"+seat.ID.String())).
		AssertRedirectContains("/")

	handedOver := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Find[models.Deal](ctx, theirs.ID)
	})
	if handedOver.OwnerID != owner.ID {
		t.Errorf("deal owner = %v, want %v", handedOver.OwnerID, owner.ID)
	}

	client.WithoutRedirects().ActingAs(&seller).Get("/deals").AssertRedirect("/workspaces")
}

func TestARemovedMemberKeepsTheirSeatAndGetsItBackWhenInvitedAgain(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	account := tests.Company(t, client, workspace, "Globex")
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		if err := model.Update(ctx, &account, db.Values{"owner_id": seller.ID}); err != nil {
			return models.Membership{}, err
		}

		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", seller.ID).
			First(ctx)
	})

	script := apiToken(t, client, workspace, seller, models.AbilityWrite)
	connector, refreshToken, connectorID := connectorToken(t, client, workspace, seller)
	client.WithToken(script).GetJSON("/api/v1/me").AssertOK()
	locked := func() {
		t.Helper()
		client.WithToken(script).GetJSON("/api/v1/me").AssertUnauthorized()
		client.WithToken(connector).PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}).AssertUnauthorized()
		client.Post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {connectorID}}).
			AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	}

	client.WithoutRedirects().
		ActingAs(&owner).
		Delete(tests.Path(workspace, "/members/"+seat.ID.String())).
		AssertRedirectContains("/")
	locked()

	removed := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Find[models.Membership](ctx, seat.ID)
	})
	unowned := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Find[models.Company](ctx, account.ID)
	})
	if removed.DeletedAt == nil {
		t.Error("want the removed seat to be soft deleted")
	}
	if unowned.OwnerID != nil {
		t.Errorf("company owner = %v, want none", *unowned.OwnerID)
	}

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/settings/workspace")).
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("members", 1) })

	client.WithoutRedirects().
		ActingAs(&owner).
		Post(tests.Path(workspace, "/invitations"), url.Values{"email": {seller.Email}, "role": {"member"}}).
		AssertRedirectContains("/")

	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, seller.Email, models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	client.WithoutRedirects().
		ActingAs(&seller).
		Post("/invitations/"+token, url.Values{"signed_in": {"1"}}).
		AssertRedirect(tests.Path(workspace, ""))

	restored := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Find[models.Membership](ctx, seat.ID)
	})
	if restored.DeletedAt != nil {
		t.Errorf("restored seat deleted_at = %v, want none", *restored.DeletedAt)
	}
	if restored.Role != models.RoleMember {
		t.Errorf("restored seat role = %q, want member", restored.Role)
	}

	client.ActingAs(&seller).Get(tests.Path(workspace, "/deals")).AssertOK()
	locked()
}

func TestARevokedInvitationIsKeptButNoLongerOpens(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	invitation, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "baraka@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	client.WithoutRedirects().
		ActingAs(&owner).
		Delete(tests.Path(workspace, "/invitations/"+invitation.ID.String())).
		AssertRedirectContains("/")

	client.Get("/invitations/" + token).AssertNotFound()

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/settings/workspace")).
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("invitations", 0) })

	revoked := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Invitation, error) {
		return model.Find[models.Invitation](ctx, invitation.ID)
	})
	if revoked.DeletedAt == nil {
		t.Error("want the revoked invitation to be soft deleted")
	}

	assertPruned(t, client, 0)

	tests.Scoped(t, client, workspace, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, model.Update(ctx, &revoked, db.Values{"deleted_at": date.Now(ctx).Add(-8 * 24 * time.Hour)})
	})

	assertPruned(t, client, 1)
}

func TestStaleInvitationsArePruned(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	invitation, _, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "late@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	tests.Scoped(t, client, workspace, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, model.Update(ctx, &invitation, db.Values{"expires_at": date.Now(ctx).Add(-24 * time.Hour)})
	})

	assertPruned(t, client, 1)
}

func assertPruned(t *testing.T, client *laraveltest.Client, want int64) {
	t.Helper()

	pruned, err := commands.PruneStaleInvitations(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if pruned != want {
		t.Errorf("pruned = %d, want %d", pruned, want)
	}
}

func TestAMemberLeavesAndTheirDealsGoToAnOwner(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	theirs := tests.Deal(t, client, workspace, seller, "Payroll", 1_000, nil)
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", seller.ID).First(ctx)
	})

	client.WithoutRedirects().ActingAs(&seller).From("/settings/workspace").Delete("/members/" + seat.ID.String()).AssertRedirect("/workspaces?all=1")

	client.ActingAs(&seller).Get("/deals").AssertOK().AssertInertia("workspaces/Index")
	handed := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Find[models.Deal](ctx, theirs.ID)
	})
	if handed.OwnerID != owner.ID {
		t.Errorf("the leaver's deal belongs to %s, want the owner", handed.OwnerID)
	}
}

func TestAnOwnerHandsTheWorkspaceToSomeoneAndStepsDown(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	admin := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	successor := tests.MemberOf(t, client, workspace, models.RoleMember)
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Other")
	seatOf := func(user models.User) models.Membership {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
			return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", user.ID).First(ctx)
		})
	}
	handOver := "/members/" + seatOf(successor).ID.String() + "/ownership"

	client.ActingAs(&admin).Post(handOver, nil).AssertForbidden()
	client.ActingAs(&outsider).Post(handOver, nil).AssertNotFound()
	client.ActingAs(&owner).From("/settings/workspace").Post("/members/"+seatOf(owner).ID.String()+"/ownership", nil).AssertInvalid("member")
	client.ActingAs(&owner).From("/settings/workspace").Post(handOver, nil).AssertRedirectBack().AssertValid()

	if role := seatOf(successor).Role; role != models.RoleOwner {
		t.Errorf("the successor is %s, want owner", role)
	}
	if role := seatOf(owner).Role; role != models.RoleAdmin {
		t.Errorf("the previous owner is %s, want admin", role)
	}
	client.ActingAs(&owner).From("/settings/workspace").Post(handOver, nil).AssertForbidden()
}

func TestADeletedWorkspaceLocksAtOnceAndIsPurgedAfterItsGrace(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	partner := tests.MemberOf(t, client, workspace, models.RoleOwner)
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	globexOwner, globex := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Scoped(t, client, globex, func(ctx context.Context) (models.Membership, error) {
		seat := models.Membership{WorkspaceID: globex.ID, UserID: owner.ID, Role: models.RoleMember}
		return seat, model.Create(ctx, &seat)
	})
	kept := tests.Deal(t, client, globex, globexOwner, "Globex deal", 1_000, nil)
	gone := tests.Deal(t, client, workspace, owner, "Acme deal", 1_000, nil)
	tests.Contact(t, client, workspace, "Achieng", nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Workspace, error) {
		return workspace, tenancy.SwitchTo(ctx, owner.ID, workspace.ID)
	})
	token := apiToken(t, client, workspace, owner, models.AbilityRead)
	client.WithToken(token).GetJSON("/api/v1/me").AssertOK()

	client.ActingAs(&member).DeleteJSON("/workspace", map[string]string{"confirm": "Acme"}).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").DeleteJSON("/workspace", map[string]string{"confirm": "acme"}).AssertInvalid("confirm")
	client.WithoutRedirects().ActingAs(&owner).From("/settings/workspace").DeleteJSON("/workspace", map[string]string{"confirm": "Acme"}).
		AssertRedirect("/workspaces?all=1")
	for _, who := range []models.User{owner, partner} {
		emails.AssertQueued(func(m mails.WorkspaceClosingEmail, email mail.QueuedEmail) bool {
			return email.HasTo(who.Email) && m.Workspace == "Acme"
		})
	}
	emails.AssertQueuedTimes[mails.WorkspaceClosingEmail](2)

	client.ActingAs(&member).Get("/deals").AssertInertia("workspaces/Index").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("workspaces", 0)
	})
	client.ActingAs(&owner).Get("/workspaces?all=1").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("workspaces", 2).Where("workspaces", func(list []any) bool {
			for _, item := range list {
				entry := item.(map[string]any)
				if entry["name"] == "Acme" && entry["purge_on"] != nil {
					return true
				}
			}
			return false
		})
	})
	client.WithToken(token).GetJSON("/api/v1/me").AssertUnauthorized()
	client.ActingAs(&member).Post("/workspaces/"+workspace.ID.String()+"/keeping", nil).AssertNotFound()

	client.WithoutRedirects().ActingAs(&partner).Post("/workspaces/"+workspace.ID.String()+"/keeping", nil).AssertRedirect("/")
	client.ActingAs(&member).Get("/deals").AssertInertia("deals/Index")
	client.WithToken(token).GetJSON("/api/v1/me").AssertOK()

	client.ActingAs(&owner).Get("/settings/workspace")
	client.WithoutRedirects().ActingAs(&owner).From("/settings/workspace").DeleteJSON("/workspace", map[string]string{"confirm": "Acme"}).
		AssertRedirect("/workspaces?all=1")

	client.Travel(29 * 24 * time.Hour)
	if purged, err := actions.PurgeWorkspaces(client.Context()); err != nil || purged != 0 {
		t.Fatalf("purged %d workspaces inside the grace period, err %v", purged, err)
	}
	client.Travel(2 * 24 * time.Hour)
	if purged, err := actions.PurgeWorkspaces(client.Context()); err != nil || purged != 1 {
		t.Fatalf("purged %d workspaces after the grace period, err %v", purged, err)
	}

	client.AssertDatabaseMissing("workspaces", db.Values{"id": workspace.ID})
	if left := tests.Events(t, client, workspace, gone.ID); len(left) != 0 {
		t.Errorf("%d audit events of the purged workspace remain", len(left))
	}
	if found := findDeal(t, client, globex, kept); found.Title != "Globex deal" {
		t.Errorf("the other workspace lost its deal")
	}
	client.ActingAs(&owner).Get("/deals").AssertInertia("deals/Index").AssertProp("tenant.name", "Globex")
}

func TestPurgingAFullWorkspaceLeavesNoRowBehind(t *testing.T) {
	client := tests.New(t)
	client.Command("demo:seed purge@example.com").AssertSuccessful()
	owner, err := model.Query[models.User]().WhereEq("email", "purge@example.com").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	seat, err := tenancy.AsUser(client.Context(), owner.ID, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("user_id", owner.ID).First(ctx)
	})
	if err != nil {
		t.Fatalf("the demo owner has no workspace: %v", err)
	}
	workspace := models.Workspace{ID: seat.WorkspaceID}
	tables, err := db.Select[string](client.Context(), `SELECT table_name FROM information_schema.columns
        WHERE table_schema = current_schema() AND column_name = 'workspace_id' ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	rowsLeft := func() map[string]int {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (map[string]int, error) {
			counts := map[string]int{}
			for _, table := range tables {
				count, err := db.SelectOne[int](ctx, "SELECT count(*) FROM "+table+" WHERE workspace_id = ?", workspace.ID)
				if err != nil {
					return nil, err
				}
				if count > 0 {
					counts[table] = count
				}
			}
			return counts, nil
		})
	}
	if before := rowsLeft(); len(before) < 10 {
		t.Fatalf("the demo workspace fills only %d tables, too few to prove the purge", len(before))
	}

	if err := actions.ScheduleWorkspaceDeletion(client.Context(), workspace.ID); err != nil {
		t.Fatal(err)
	}
	client.Travel(31 * 24 * time.Hour)
	if _, err := actions.PurgeWorkspaces(client.Context()); err != nil {
		t.Fatal(err)
	}

	if left := rowsLeft(); len(left) > 0 {
		t.Errorf("rows survived the purge: %v", left)
	}
}

func TestConfigureStorageUsesTwoR2BucketsWithLocalFallback(t *testing.T) {
	env := config.NewEnv(map[string]string{
		"R2_ENDPOINT":          "https://account.r2.cloudflarestorage.com",
		"R2_ACCESS_KEY_ID":     "key-id",
		"R2_SECRET_ACCESS_KEY": "secret-key",
		"R2_PRIVATE_BUCKET":    "crm-private",
		"R2_PUBLIC_BUCKET":     "crm-public",
		"R2_PUBLIC_URL":        "https://media.noria.co.ke",
	})
	cfg := config.Config{
		Filesystems: config.Filesystems{
			Default: "local",
			Disks: map[string]config.Disk{
				"local":  config.LocalDisk{Root: "storage/app/private"},
				"public": config.LocalDisk{Root: "storage/app/public", Public: true},
			},
		},
	}

	bootstrap.Options().Configure(&cfg, env)

	if cfg.Filesystems.Default != "private" {
		t.Fatalf("expected default disk private, got %q", cfg.Filesystems.Default)
	}
	privateS3, ok := cfg.Filesystems.Disks["r2_private"].(config.S3Disk)
	if !ok || privateS3.Bucket != "crm-private" || privateS3.Region != "auto" || !privateS3.PathStyle {
		t.Fatalf("unexpected r2_private disk: %#v", cfg.Filesystems.Disks["r2_private"])
	}
	privateRT, ok := cfg.Filesystems.Disks["private"].(config.ReadThroughDisk)
	if !ok || privateRT.Primary != "r2_private" || privateRT.Fallback != "local" {
		t.Fatalf("unexpected private disk: %#v", cfg.Filesystems.Disks["private"])
	}
	publicS3, ok := cfg.Filesystems.Disks["r2_public"].(config.S3Disk)
	if !ok || publicS3.Bucket != "crm-public" || publicS3.URL != "https://media.noria.co.ke" || publicS3.Region != "auto" || !publicS3.PathStyle {
		t.Fatalf("unexpected r2_public disk: %#v", cfg.Filesystems.Disks["r2_public"])
	}
	publicRT, ok := cfg.Filesystems.Disks["public"].(config.ReadThroughDisk)
	if !ok || publicRT.Primary != "r2_public" || publicRT.Fallback != "local" {
		t.Fatalf("unexpected public disk: %#v", cfg.Filesystems.Disks["public"])
	}
}
