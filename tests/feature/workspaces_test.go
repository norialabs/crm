package feature_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/commands"
	"app/models"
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
	client.ActingAs(&outsider).Get("/settings").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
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

	client.WithoutRedirects().ActingAs(&owner).Get("/workspaces/" + acme.ID.String() + "/open?to=/settings").AssertRedirect("/settings")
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
		From(tests.Path(workspace, "/settings")).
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
	account := tests.Organization(t, client, workspace, "Globex")
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		if err := model.Update(ctx, &account, db.Values{"owner_id": seller.ID}); err != nil {
			return models.Membership{}, err
		}

		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", seller.ID).
			First(ctx)
	})

	client.WithoutRedirects().
		ActingAs(&owner).
		Delete(tests.Path(workspace, "/members/"+seat.ID.String())).
		AssertRedirectContains("/")

	removed := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Find[models.Membership](ctx, seat.ID)
	})
	unowned := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		return model.Find[models.Organization](ctx, account.ID)
	})
	if removed.DeletedAt == nil {
		t.Error("want the removed seat to be soft deleted")
	}
	if unowned.OwnerID != nil {
		t.Errorf("organization owner = %v, want none", *unowned.OwnerID)
	}

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/settings")).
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
		Get(tests.Path(workspace, "/settings")).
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
