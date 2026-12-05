package feature_test

import (
	"context"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/database/factories"
	"app/mails"
	"app/models"
	"app/tenancy"
	"app/tests"
)

func platformOwner(t *testing.T, client *laraveltest.Client) models.User {
	t.Helper()

	user, _ := tests.OwnerWithWorkspace(t, client, "Noria Technologies")
	if err := model.Update(client.Context(), &user, db.Values{"platform_role": models.PlatformOwner}); err != nil {
		t.Fatal(err)
	}

	return user
}

func TestOnlyPlatformOwnersCanOpenThePlatform(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	suspension := "/platform/workspaces/" + workspace.ID.String() + "/suspension"

	client.Get("/platform/workspaces").AssertRedirect("/login")
	client.ActingAs(&owner).Get("/platform/workspaces").AssertNotFound()
	client.ActingAs(&owner).Get("/platform/people").AssertNotFound()
	client.ActingAs(&owner).PostJSON(suspension, nil).AssertNotFound()
	client.ActingAs(&owner).PutJSON("/platform/people/"+owner.ID.String()+"/role", map[string]string{"role": "owner"}).AssertNotFound()

	client.AssertDatabaseHas("workspaces", db.Values{"id": workspace.ID, "suspended_at": nil})
	client.AssertDatabaseHas("users", db.Values{"id": owner.ID, "platform_role": nil})
}

func TestThePlatformSeesEveryWorkspaceAndEveryPerson(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	_, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.MemberOf(t, client, acme, models.RoleMember)
	tests.OwnerWithWorkspace(t, client, "Globex")

	client.ActingAs(&operator).Get("/platform/workspaces").AssertOK().AssertInertia("platform/Workspaces").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("workspaces", 3).
				Equals("totals.workspaces", float64(3)).
				Equals("totals.active", float64(3)).
				Equals("totals.people", float64(4)).
				Equals("totals.seats", float64(4)).
				Where("workspaces", func(list []any) bool {
					for _, item := range list {
						row := item.(map[string]any)
						if row["name"] == "Acme" {
							return len(row["seats"].([]any)) == 2
						}
					}

					return false
				})
		})

	client.ActingAs(&operator).Get("/platform/people").AssertOK().AssertInertia("platform/People").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("people", 4) })
}

func TestMembershipsStayHiddenUnlessAPlatformOwnerAsks(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	outsider, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.MemberOf(t, client, acme, models.RoleMember)

	seats := func(ctx context.Context) (int, error) {
		return model.Query[models.Membership]().Count(ctx)
	}

	if count, err := seats(tenancy.Without(client.Context())); err != nil || count != 0 {
		t.Fatalf("saw %d memberships with nothing in scope (%v)", count, err)
	}
	if count, err := tenancy.AsPlatform(client.Context(), outsider.ID, seats); err != nil || count != 0 {
		t.Fatalf("someone without the platform role saw %d memberships (%v)", count, err)
	}
	if count, err := tenancy.AsPlatform(client.Context(), operator.ID, seats); err != nil || count != 3 {
		t.Fatalf("the platform owner saw %d memberships, want 3 (%v)", count, err)
	}
}

func TestASuspendedWorkspaceLocksEveryoneOutUntilItIsRestored(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	owner, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, acme, models.RoleMember)
	globex, err := actions.CreateWorkspace(client.Context(), owner, "Globex", "KES")
	if err != nil {
		t.Fatal(err)
	}
	tests.Scoped(t, client, acme, func(ctx context.Context) (models.Workspace, error) {
		return acme, tenancy.SwitchTo(ctx, owner.ID, acme.ID)
	})
	token := apiToken(t, client, acme, owner, models.AbilityRead)
	suspension := "/platform/workspaces/" + acme.ID.String() + "/suspension"

	client.ActingAs(&operator).From("/platform/workspaces").Post(suspension, nil).AssertRedirect("/platform/workspaces")

	client.ActingAs(&member).Get("/deals").AssertInertia("workspaces/Index").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("workspaces", 1).Equals("workspaces.0.suspended", true)
	})
	client.ActingAs(&owner).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Globex").Count("seats", 1)
	})
	client.ActingAs(&owner).Post("/workspaces/"+acme.ID.String()+"/switch", nil).AssertNotFound()
	client.WithToken(token).GetJSON("/api/v1/me").AssertUnauthorized()

	client.ActingAs(&operator).From("/platform/workspaces").Delete(suspension).AssertRedirect("/platform/workspaces")

	client.ActingAs(&member).Get("/deals").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Acme")
	})
	client.WithToken(token).GetJSON("/api/v1/me").AssertOK()
	client.AssertDatabaseHas("workspaces", db.Values{"id": globex.ID, "suspended_at": nil})
}

func TestThePlatformSchedulesADeletionAndCanKeepTheWorkspace(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	operator := platformOwner(t, client)
	owner, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	deletion := "/platform/workspaces/" + acme.ID.String() + "/deletion"

	client.ActingAs(&operator).From("/platform/workspaces").PostJSON(deletion, map[string]string{"confirm": "acme"}).AssertInvalid("confirm")
	client.AssertDatabaseHas("workspaces", db.Values{"id": acme.ID, "deletion_requested_at": nil})

	client.ActingAs(&operator).From("/platform/workspaces").PostJSON(deletion, map[string]string{"confirm": "Acme"}).AssertRedirect("/platform/workspaces")
	emails.AssertQueued(func(m mails.WorkspaceClosingEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email) && m.Requester == operator.Name
	})
	client.AssertDatabaseMissing("workspaces", db.Values{"id": acme.ID, "deletion_requested_at": nil})

	client.ActingAs(&operator).From("/platform/workspaces").Delete(deletion).AssertRedirect("/platform/workspaces")
	client.AssertDatabaseHas("workspaces", db.Values{"id": acme.ID, "deletion_requested_at": nil})
}

func TestThePlatformMakesAMemberAnOwner(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	_, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, acme, models.RoleMember)
	_, globex := tests.OwnerWithWorkspace(t, client, "Globex")
	stranger := tests.MemberOf(t, client, globex, models.RoleMember)
	owners := "/platform/workspaces/" + acme.ID.String() + "/owners"

	seatOf := func(workspace models.Workspace, user models.User) models.Membership {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
			return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", user.ID).First(ctx)
		})
	}

	client.ActingAs(&operator).From("/platform/workspaces").
		PostJSON(owners, map[string]string{"membership_id": seatOf(globex, stranger).ID.String()}).
		AssertInvalid("membership_id")

	client.ActingAs(&operator).From("/platform/workspaces").
		PostJSON(owners, map[string]string{"membership_id": seatOf(acme, member).ID.String()}).
		AssertRedirect("/platform/workspaces")
	if seat := seatOf(acme, member); seat.Role != models.RoleOwner {
		t.Errorf("the member is %s, want owner", seat.Role)
	}
	if seat := seatOf(globex, stranger); seat.Role != models.RoleMember {
		t.Errorf("a member of another workspace became %s", seat.Role)
	}
}

func TestPlatformOwnershipGoesOnlyToVerifiedPeopleAndIsNeverLeftEmpty(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	colleague, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	unverified := client.Create(factories.User)
	if err := model.Update(client.Context(), &unverified, db.Values{"email_verified_at": nil}); err != nil {
		t.Fatal(err)
	}
	role := func(user models.User) string { return "/platform/people/" + user.ID.String() + "/role" }

	client.ActingAs(&operator).From("/platform/people").PutJSON(role(unverified), map[string]string{"role": "owner"}).AssertInvalid("role")
	client.ActingAs(&operator).From("/platform/people").PutJSON(role(colleague), map[string]string{"role": "staff"}).AssertInvalid("role")
	client.ActingAs(&operator).From("/platform/people").PutJSON(role(operator), map[string]any{"role": nil}).
		AssertInvalidMessage("role", "The platform needs at least one owner. Make someone else an owner first.")

	client.ActingAs(&operator).From("/platform/people").PutJSON(role(colleague), map[string]string{"role": "owner"}).AssertRedirect("/platform/people")
	colleague = findUser(t, client, colleague)
	client.ActingAs(&colleague).Get("/platform/workspaces").AssertOK()

	client.ActingAs(&colleague).From("/platform/people").PutJSON(role(operator), map[string]any{"role": nil}).AssertRedirect("/platform/people")
	operator = findUser(t, client, operator)
	client.ActingAs(&operator).Get("/platform/workspaces").AssertNotFound()
	client.AssertDatabaseHas("users", db.Values{"id": unverified.ID, "platform_role": nil})
}

func TestTheLastPlatformOwnerCannotDeleteTheirAccount(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	other, acme := tests.OwnerWithWorkspace(t, client, "Acme")
	successor := tests.MemberOf(t, client, acme, models.RoleMember)
	if err := model.Update(client.Context(), &other, db.Values{"phone": "+254700000001"}); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(client.Context(), &successor, db.Values{"platform_role": models.PlatformOwner}); err != nil {
		t.Fatal(err)
	}
	if err := model.Update(client.Context(), &operator, db.Values{"platform_role": nil}); err != nil {
		t.Fatal(err)
	}

	client.ActingAs(&successor).From("/account").DeleteJSON("/account", map[string]string{"confirm": "DELETE"}).
		AssertInvalidMessage("confirm", "You are the only platform owner. Make someone else a platform owner first.")

	if err := model.Update(client.Context(), &other, db.Values{"platform_role": models.PlatformOwner}); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&successor).From("/account").DeleteJSON("/account", map[string]string{"confirm": "DELETE"}).AssertRedirect("/login")
	client.AssertDatabaseHas("users", db.Values{"id": successor.ID, "platform_role": nil, "phone": nil})
}

func TestSettingUpThePlatformOwnerLeavesThemReadyAndCanRunAgain(t *testing.T) {
	client := tests.New(t)
	setup := actions.PlatformOwnerSetup{
		Name:      "Joseph Gitonga",
		Email:     "Joseph@Noria.co.ke",
		Phone:     "+254 729 448 449",
		Workspace: "Noria Technologies",
		Currency:  "kes",
	}

	user, workspace, err := actions.SetUpPlatformOwner(client.Context(), setup)
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "joseph@noria.co.ke" || user.EmailVerifiedAt == nil || !user.IsPlatformOwner() ||
		user.Phone == nil || *user.Phone != "+254729448449" {
		t.Fatalf("set up %+v", user)
	}
	if workspace.Currency != "KES" || len(tests.Stages(t, client, workspace)) != 5 {
		t.Fatalf("the workspace is %s with %d stages", workspace.Currency, len(tests.Stages(t, client, workspace)))
	}

	again, same, err := actions.SetUpPlatformOwner(client.Context(), setup)
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != user.ID || same.ID != workspace.ID {
		t.Fatal("running the setup again made a second account or workspace")
	}
	client.AssertDatabaseCount("workspaces", 1)

	client.ActingAs(&again).Get("/").AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("tenant.name", "Noria Technologies").Equals("tenant.role", "owner").Equals("auth.user.platform_role", "owner")
	})
	client.ActingAs(&again).Get("/platform/workspaces").AssertOK()

	for _, broken := range []actions.PlatformOwnerSetup{
		{Name: "Joseph Gitonga", Email: "joseph@noria.co.ke", Phone: "0729 448 449", Workspace: "Noria Technologies", Currency: "KES"},
		{Name: "Joseph Gitonga", Email: "joseph@noria.co.ke", Workspace: "Noria Technologies", Currency: "XYZ"},
		{Name: "Joseph Gitonga", Email: "not-an-email", Workspace: "Noria Technologies", Currency: "KES"},
	} {
		if _, _, err := actions.SetUpPlatformOwner(client.Context(), broken); err == nil {
			t.Errorf("set up %+v without complaint", broken)
		}
	}
}
