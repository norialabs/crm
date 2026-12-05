package feature_test

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/jobs"
	"app/models"
	"app/tests"
)

func setVisibility(t *testing.T, client *laraveltest.Client, workspace models.Workspace, visibility models.Visibility) {
	t.Helper()

	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET member_visibility = ? WHERE id = ?", visibility, workspace.ID); err != nil {
		t.Fatal(err)
	}
}

func team(t *testing.T, client *laraveltest.Client, workspace models.Workspace, members ...models.User) {
	t.Helper()

	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		team := models.Team{WorkspaceID: workspace.ID, Name: "Team " + uuid.New().String()[30:]}
		if err := model.Create(ctx, &team); err != nil {
			return team, err
		}
		for _, member := range members {
			row := models.TeamMember{WorkspaceID: workspace.ID, TeamID: team.ID, UserID: member.ID}
			if err := model.Create(ctx, &row); err != nil {
				return team, err
			}
		}

		return team, nil
	})
}

func TestMembersSeeOnlyTheirOwnDealsWhenTheWorkspaceSaysSo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mine := tests.Deal(t, client, workspace, member, "Mine", 1_000, nil)
	theirs := tests.Deal(t, client, workspace, owner, "Theirs", 1_000, nil)
	setVisibility(t, client, workspace, models.VisibleToOwner)

	client.ActingAs(&member).Get(tests.Path(workspace, "/deals?view=list")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("deals.data", 1).Equals("deals.data.0.id", mine.ID.String())
		})
	client.ActingAs(&member).Get(tests.Path(workspace, "/deals/"+theirs.ID.String())).AssertNotFound()
	client.ActingAs(&owner).Get(tests.Path(workspace, "/deals?view=list")).
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("deals.data", 2) })
}

func TestTeamVisibilityShowsTeammatesRecords(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mate := tests.MemberOf(t, client, workspace, models.RoleMember)
	outsider := tests.MemberOf(t, client, workspace, models.RoleMember)
	team(t, client, workspace, member, mate)
	tests.Deal(t, client, workspace, mate, "Mate's", 1_000, nil)
	hidden := tests.Deal(t, client, workspace, outsider, "Outsider's", 1_000, nil)
	tests.Deal(t, client, workspace, owner, "Owner's", 1_000, nil)
	setVisibility(t, client, workspace, models.VisibleToTeam)

	client.ActingAs(&member).Get(tests.Path(workspace, "/deals?view=list")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("deals.data", 1).Equals("deals.data.0.title", "Mate's")
		})
	client.ActingAs(&member).Get(tests.Path(workspace, "/deals/"+hidden.ID.String())).AssertNotFound()

	stage := tests.Stages(t, client, workspace)[0]
	client.ActingAs(&member).Post(tests.Path(workspace, "/deals"), url.Values{
		"title": {"For the outsider"}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {outsider.ID.String()},
	}).AssertInvalid("owner_id")
	client.ActingAs(&member).Post(tests.Path(workspace, "/deals"), url.Values{
		"title": {"For my mate"}, "pipeline_stage_id": {stage.ID.String()}, "owner_id": {mate.ID.String()},
	}).AssertRedirectContains(tests.Path(workspace, "/deals/"))
}

func TestOnlyManagersChangeVisibility(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	settings := tests.Path(workspace, "/settings/access")

	client.ActingAs(&member).Put(tests.Path(workspace, "/visibility"), url.Values{"visibility": {"own"}}).AssertForbidden()
	client.ActingAs(&owner).From(settings).Put(tests.Path(workspace, "/visibility"), url.Values{"visibility": {"own"}}).AssertRedirectBack()

	updated, _ := model.Find[models.Workspace](client.Context(), workspace.ID)
	if updated.Visibility != models.VisibleToOwner {
		t.Errorf("visibility = %s, want own", updated.Visibility)
	}
}

func TestWebhooksDeliverSignedEventsAndRecordTheOutcome(t *testing.T) {
	client := tests.New(t)
	received := httpclienttest.New(client).
		Respond("hooks.example.com/ok", httpclienttest.Status(200)).
		Respond("hooks.example.com/down", httpclienttest.Status(500))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	endpoint := func(path, events string) models.WebhookEndpoint {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WebhookEndpoint, error) {
			hook := models.WebhookEndpoint{
				WorkspaceID: workspace.ID, URL: "https://hooks.example.com/" + path, Events: events,
				Secret: crypt.NewEncrypted("whsec_test"), CreatorID: owner.ID,
			}
			return hook, model.Create(ctx, &hook)
		})
	}
	ok := endpoint("ok", "deal.*")
	down := endpoint("down", "deal.created")
	endpoint("ok", "contact.created")

	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)

	received.AssertSent(func(req *httpclienttest.Request) bool {
		if req.URL != "https://hooks.example.com/ok" || req.Header.Get("Noria-Event-Type") != "deal.created" {
			return false
		}
		timestamp, signature, _ := strings.Cut(strings.TrimPrefix(req.Header.Get("Noria-Signature"), "t="), ",v1=")
		var payload struct {
			RecordID string         `json:"record_id"`
			Data     map[string]any `json:"data"`
		}
		_ = json.Unmarshal(req.Body, &payload)

		return signature == jobs.Sign("whsec_test", timestamp, string(req.Body)) &&
			payload.RecordID == deal.ID.String() && payload.Data["title"] == "Payroll"
	})

	deliveries := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.WebhookDelivery, error) {
		return model.Query[models.WebhookDelivery]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(deliveries) != 2 {
		t.Fatalf("got %d deliveries, want 2", len(deliveries))
	}
	for _, delivery := range deliveries {
		switch delivery.WebhookEndpointID {
		case ok.ID:
			if delivery.Status != models.DeliveryDelivered {
				t.Errorf("ok delivery status = %s", delivery.Status)
			}
		case down.ID:
			if delivery.Status == models.DeliveryDelivered || delivery.ResponseStatus == nil || *delivery.ResponseStatus != 500 {
				t.Errorf("down delivery = %s, %v", delivery.Status, delivery.ResponseStatus)
			}
		}
	}
}

func TestWebhookSettingsAreForManagersAndShowTheSecretOnce(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	settings := tests.Path(workspace, "/settings/access")
	form := url.Values{"url": {"https://hooks.example.com/crm"}, "events[]": {"deal.won", "contact.created"}}

	client.ActingAs(&member).Post(tests.Path(workspace, "/webhooks"), form).AssertForbidden()
	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/webhooks"), url.Values{"url": {"https://x.example.com"}, "events[]": {"nope"}}).
		AssertInvalid("events.0")
	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/webhooks"), form).AssertRedirectBack()

	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("webhooks", 1).Equals("webhooks.0.events", "deal.won,contact.created").Missing("webhooks.0.secret")
	})
}

func teamMembers(t *testing.T, client *laraveltest.Client, workspace models.Workspace, name string) []uuid.UUID {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx, `SELECT m.user_id FROM team_members m JOIN teams t ON t.workspace_id = m.workspace_id AND t.id = m.team_id
			WHERE t.workspace_id = ? AND t.name = ? AND t.deleted_at IS NULL ORDER BY m.user_id`, workspace.ID, name)
	})
}

func TestManagersBuildTeamsThatDecideWhatMembersSee(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mate := tests.MemberOf(t, client, workspace, models.RoleMember)
	stranger, _ := tests.OwnerWithWorkspace(t, client, "Other")
	tests.Deal(t, client, workspace, mate, "Mate's", 1_000, nil)
	setVisibility(t, client, workspace, models.VisibleToTeam)
	settings := "/settings/access"
	visibleDeals := func(n int) {
		t.Helper()
		client.ActingAs(&member).Get("/deals?view=list").AssertInertiaMatches(func(props *webtest.JSON) { props.Count("deals.data", n) })
	}

	north := url.Values{"name": {"North"}, "member_ids[]": {member.ID.String(), mate.ID.String()}}
	client.ActingAs(&member).Post("/teams", north).AssertForbidden()
	client.ActingAs(&owner).From(settings).Post("/teams", url.Values{"name": {"North"}, "member_ids[]": {stranger.ID.String()}}).AssertInvalid("member_ids")
	client.ActingAs(&owner).From(settings).Post("/teams", north).AssertRedirectBack().AssertValid()
	client.ActingAs(&owner).From(settings).Post("/teams", url.Values{"name": {" north "}}).AssertInvalid("name")
	if got := teamMembers(t, client, workspace, "North"); len(got) != 2 {
		t.Fatalf("North has %d members, want 2", len(got))
	}
	visibleDeals(1)

	team := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		return model.Query[models.Team]().WhereEq("workspace_id", workspace.ID).WhereEq("name", "North").First(ctx)
	})
	path := "/teams/" + team.ID.String()
	client.ActingAs(&member).Put(path, north).AssertForbidden()
	client.ActingAs(&owner).From(settings).Put(path, url.Values{"name": {"North region"}, "member_ids[]": {member.ID.String()}}).
		AssertRedirectBack().AssertValid()
	if got := teamMembers(t, client, workspace, "North region"); len(got) != 1 || got[0] != member.ID {
		t.Fatalf("North region members = %v, want only the member", got)
	}
	visibleDeals(0)

	client.ActingAs(&owner).From(settings).Put(path, north).AssertRedirectBack()
	visibleDeals(1)

	client.ActingAs(&member).Delete(path).AssertForbidden()
	client.ActingAs(&owner).From(settings).Delete(path).AssertRedirectBack()
	visibleDeals(0)
	client.AssertDatabaseMissing("team_members", db.Values{"team_id": team.ID})
	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) { props.Count("teams", 0) })
	client.ActingAs(&owner).From(settings).Post("/teams", url.Values{"name": {"North"}}).AssertRedirectBack().AssertValid()
}

func TestTeamsOfAnotherWorkspaceAreNotFound(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Other")
	client.ActingAs(&owner).From("/settings/access").Post("/teams", url.Values{"name": {"North"}}).AssertRedirectBack()
	team := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		return model.Query[models.Team]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	client.ActingAs(&outsider).Put("/teams/"+team.ID.String(), url.Values{"name": {"Mine"}}).AssertNotFound()
	client.ActingAs(&outsider).Delete("/teams/" + team.ID.String()).AssertNotFound()
}

func TestAFailedWebhookDeliveryIsRetriedByAManager(t *testing.T) {
	client := tests.New(t)
	received := httpclienttest.New(client).Respond("hooks.example.com/flaky", httpclienttest.NewSequence(httpclienttest.Status(500)).WhenEmpty(httpclienttest.Status(200)))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Other")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WebhookEndpoint, error) {
		hook := models.WebhookEndpoint{
			WorkspaceID: workspace.ID, URL: "https://hooks.example.com/flaky", Events: "deal.created",
			Secret: crypt.NewEncrypted("whsec_test"), CreatorID: owner.ID,
		}
		return hook, model.Create(ctx, &hook)
	})
	tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	delivery := func() models.WebhookDelivery {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WebhookDelivery, error) {
			return model.Query[models.WebhookDelivery]().WhereEq("workspace_id", workspace.ID).First(ctx)
		})
	}
	failed := delivery()
	if failed.Status == models.DeliveryDelivered {
		t.Fatalf("the first delivery should have failed, status = %s", failed.Status)
	}
	retry := "/webhook-deliveries/" + failed.ID.String() + "/retry"

	client.ActingAs(&member).Post(retry, nil).AssertForbidden()
	client.ActingAs(&outsider).Post(retry, nil).AssertNotFound()
	client.ActingAs(&owner).From("/settings/access").Post(retry, nil).AssertRedirectBack()

	if retried := delivery(); retried.Status != models.DeliveryDelivered {
		t.Errorf("after a retry the delivery is %s, want delivered", retried.Status)
	}
	received.AssertSentCount(2)
	client.ActingAs(&owner).From("/settings/access").Post(retry, nil).AssertInvalid("delivery")
	received.AssertSentCount(2)
}

func TestARemovedMemberLeavesTheirTeams(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mate := tests.MemberOf(t, client, workspace, models.RoleMember)
	client.ActingAs(&owner).From("/settings/access").Post("/teams", url.Values{
		"name": {"North"}, "member_ids[]": {member.ID.String(), mate.ID.String()},
	}).AssertRedirectBack()
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", member.ID).First(ctx)
	})

	client.WithoutRedirects().ActingAs(&owner).From("/settings/workspace").Delete("/members/" + seat.ID.String()).AssertRedirectBack()

	if got := teamMembers(t, client, workspace, "North"); len(got) != 1 || got[0] != mate.ID {
		t.Errorf("after removing the member, North has %v", got)
	}
}
