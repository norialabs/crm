package feature_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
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

	"app/handlers/access"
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

func scimToken(t *testing.T, client *laraveltest.Client, workspace models.Workspace, owner models.User, ability models.TokenAbility) string {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (string, error) {
		plain, token := access.IssueToken(workspace.ID, owner.ID, "Provisioning", ability)
		return plain, model.Create(ctx, &token)
	})
}

func TestSCIMProvisionsAndDeprovisionsMembers(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	token := scimToken(t, client, workspace, owner, models.AbilitySCIM)
	scim := client.WithToken(token)

	created := scim.PostJSON("/scim/v2/Users", map[string]any{
		"schemas":  []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName": "Amina@Acme.co.ke",
		"name":     map[string]string{"givenName": "Amina", "familyName": "Otieno"},
		"active":   true,
	}).AssertCreated().AssertJSONPath("userName", "amina@acme.co.ke").AssertJSONPath("active", true)
	id := created.JSON[map[string]any]()["id"].(string)

	scim.GetJSON(`/scim/v2/Users?filter=userName%20eq%20%22amina@acme.co.ke%22`).AssertOK().AssertJSONPath("totalResults", float64(1))
	scim.PostJSON("/scim/v2/Users", map[string]any{"userName": "amina@acme.co.ke"}).AssertConflict()

	amina := userWithEmail(t, client, "amina@acme.co.ke")
	deal := tests.Deal(t, client, workspace, amina, "Amina's deal", 1_000, nil)

	scim.PatchJSON("/scim/v2/Users/"+id, map[string]any{
		"schemas":    []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"},
		"Operations": []map[string]any{{"op": "replace", "value": map[string]any{"active": false}}},
	}).AssertOK().AssertJSONPath("active", false)

	if moved := findDeal(t, client, workspace, deal); moved.OwnerID != owner.ID {
		t.Errorf("deal owner = %s, want the token's owner %s", moved.OwnerID, owner.ID)
	}

	scim.PatchJSON("/scim/v2/Users/"+id, map[string]any{
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": true}},
	}).AssertOK().AssertJSONPath("active", true)
}

func TestSCIMNeedsASCIMToken(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	apiToken := scimToken(t, client, workspace, owner, models.AbilityWrite)

	client.GetJSON("/scim/v2/Users").AssertUnauthorized()
	client.WithToken(apiToken).GetJSON("/scim/v2/Users").AssertForbidden()
}

func TestSingleSignOnCreatesTheMemberAndSignsThemIn(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	nonce := ""

	httpclienttest.New(client).
		Respond("idp.example.com/.well-known/openid-configuration", httpclienttest.JSON(map[string]string{
			"issuer":                 "https://idp.example.com",
			"authorization_endpoint": "https://idp.example.com/authorize",
			"token_endpoint":         "https://idp.example.com/token",
			"jwks_uri":               "https://idp.example.com/keys",
		})).
		Respond("idp.example.com/keys", httpclienttest.JSON(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": "k1", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})).
		Respond("idp.example.com/token", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
			return httpclienttest.JSON(map[string]string{"id_token": idToken(t, key, map[string]any{
				"iss": "https://idp.example.com", "aud": "crm-client", "sub": "s-1", "email": "neema@acme.co.ke",
				"email_verified": true, "exp": client.Now().Unix() + 600, "nonce": nonce, "name": "Neema Wairimu",
			})})
		}))

	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SSOConnection, error) {
		connection := models.SSOConnection{
			WorkspaceID: workspace.ID, Issuer: "https://idp.example.com", ClientID: "crm-client",
			ClientSecret: crypt.NewEncrypted("shh"), EmailDomain: "acme.co.ke", DefaultRole: models.RoleMember,
		}
		return connection, model.Create(ctx, &connection)
	})

	browser := client.NewBrowser().WithoutRedirects()
	start := browser.WithHeader("X-Inertia", "true").Post("/sso", url.Values{"email": {"neema@acme.co.ke"}})
	start.AssertStatus(http.StatusConflict)
	location, err := url.Parse(start.Header.Get("X-Inertia-Location"))
	if err != nil || location.Host != "idp.example.com" || location.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization redirect = %v", location)
	}
	nonce = location.Query().Get("nonce")

	browser.Get("/sso/callback?code=abc&state=wrong").AssertRedirect("/sso")

	browser = client.NewBrowser().WithoutRedirects()
	start = browser.WithHeader("X-Inertia", "true").Post("/sso", url.Values{"email": {"neema@acme.co.ke"}})
	location, _ = url.Parse(start.Header.Get("X-Inertia-Location"))
	nonce = location.Query().Get("nonce")

	neema := models.User{}
	browser.Get("/sso/callback?code=abc&state=" + location.Query().Get("state")).AssertRedirect("/w/" + workspace.Slug)
	neema = userWithEmail(t, client, "neema@acme.co.ke")
	if neema.Name != "Neema Wairimu" {
		t.Errorf("name = %q", neema.Name)
	}
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", neema.ID).First(ctx)
	})
	if seat.Role != models.RoleMember {
		t.Errorf("role = %s, want member", seat.Role)
	}
}

func TestEnforcedSingleSignOnBlocksPasswords(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	if _, err := db.Exec(client.Context(), "UPDATE users SET email = 'boss@acme.co.ke' WHERE id = ?", owner.ID); err != nil {
		t.Fatal(err)
	}
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SSOConnection, error) {
		connection := models.SSOConnection{
			WorkspaceID: workspace.ID, Issuer: "https://idp.example.com", ClientID: "crm",
			ClientSecret: crypt.NewEncrypted("shh"), EmailDomain: "acme.co.ke", DefaultRole: models.RoleMember, Enforced: true,
		}
		return connection, model.Create(ctx, &connection)
	})

	client.NewBrowser().WithoutRedirects().Post("/login", url.Values{"email": {"boss@acme.co.ke"}, "password": {"password"}}).
		AssertRedirect("/sso")
}

func idToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signed))
	signature, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])

	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}
