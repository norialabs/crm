package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/rate"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/jobs"
	"app/models"
	"app/tenancy"
)

var EventTypes = []string{
	"call.ended", "call.missed",
	"deal.created", "deal.updated", "deal.stage_changed", "deal.won", "deal.lost", "deal.reopened", "deal.reassigned", "deal.deleted",
	"company.created", "company.updated", "company.deleted", "company.merged",
	"contact.created", "contact.updated", "contact.deleted", "contact.merged",
	"partner.created", "partner.updated", "partner.deleted",
	"activity.created", "activity.completed", "activity.deleted",
	"commission.accrued", "commission.approved", "commission.paid", "commission.void",
	"product.created", "product.updated", "product.archived",
	"quote.sent", "quote.accepted", "quote.declined",
	"message.received", "message.sent", "message.triaged",
}

type teamView struct {
	ID        uuid.UUID   `json:"id"`
	Name      string      `json:"name"`
	MemberIDs []uuid.UUID `json:"member_ids"`
}

type webhookView struct {
	models.WebhookEndpoint
	Deliveries []models.WebhookDelivery `json:"deliveries"`
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return nil, err
		}

		teams, err := model.Query[models.Team]().
			With("members").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveTeams).
			OrderBy("name").
			Get(ctx)
		if err != nil {
			return nil, err
		}
		views := make([]teamView, 0, len(teams))
		for _, team := range teams {
			view := teamView{ID: team.ID, Name: team.Name, MemberIDs: []uuid.UUID{}}
			for _, member := range team.Members {
				view.MemberIDs = append(view.MemberIDs, member.UserID)
			}
			views = append(views, view)
		}

		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return nil, err
		}

		tokens, err := model.Query[models.APIToken]().
			With("user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			When(!tenant.Role.CanManageWorkspace(), func(q *model.Builder[models.APIToken]) *model.Builder[models.APIToken] {
				return q.WhereEq("user_id", tenant.UserID)
			}).
			Scope(models.LiveTokens).
			OrderByDesc("created_at").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		props := inertia.Props{
			"visibility":  workspace.Visibility,
			"teams":       views,
			"members":     members,
			"tokens":      tokens,
			"event_types": EventTypes,
			"can_manage":  tenant.Role.CanManageWorkspace(),
			"api_url":     config.From(ctx).App.URL + "/api/v1",
			"mcp_url":     config.From(ctx).App.URL + "/mcp",
			"webhooks":    []webhookView{},
		}

		if !tenant.Role.CanManageWorkspace() {
			return props, nil
		}

		endpoints, err := model.Query[models.WebhookEndpoint]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveWebhooks).
			OrderBy("created_at").
			Get(ctx)
		if err != nil {
			return nil, err
		}
		hooks := make([]webhookView, 0, len(endpoints))
		for _, endpoint := range endpoints {
			deliveries, err := model.Query[models.WebhookDelivery]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("webhook_endpoint_id", endpoint.ID).
				OrderByDesc("created_at").
				OrderByDesc("id").
				Limit(15).
				Get(ctx)
			if err != nil {
				return nil, err
			}
			for index := range deliveries {
				deliveries[index].Payload = ""
			}
			hooks = append(hooks, webhookView{WebhookEndpoint: endpoint, Deliveries: deliveries})
		}
		props["webhooks"] = hooks

		return props, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Access", props)
}

type VisibilityChange struct {
	Visibility models.Visibility `json:"visibility"`
}

func (f *VisibilityChange) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Visibility, rule.Required, rule.In(models.Visibilities...)))
}

func UpdateVisibility(r *web.Request) *web.Response {
	tenant, form, err := managerForm[VisibilityChange](r)
	if err != nil {
		return web.Fail(err)
	}
	if form.Visibility != models.VisibleToEveryone && !tenant.Capabilities.TeamsAndVisibility {
		return web.Fail(lookups.Invalid("visibility", "Record visibility controls require the Growth plan or higher."))
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &workspace, db.Values{"member_visibility": form.Visibility})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Visibility saved.")

	return web.Back()
}

type TeamForm struct {
	Name      string      `json:"name"`
	MemberIDs []uuid.UUID `json:"member_ids"`
}

func (f *TeamForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.MemberIDs, rule.Max(500), rule.Each(rule.Distinct)),
	)
}

func StoreTeam(r *web.Request) *web.Response {
	tenant, form, err := managerForm[TeamForm](r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Capabilities.TeamsAndVisibility {
		return web.Fail(lookups.Invalid("name", "Teams require the Growth plan or higher."))
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureTeamNameFree(ctx, tenant, form.Name, nil); err != nil {
			return err
		}
		team := models.Team{WorkspaceID: tenant.WorkspaceID, Name: strings.TrimSpace(form.Name)}
		if err := model.Create(ctx, &team); err != nil {
			return err
		}

		return syncTeam(ctx, tenant, team, form.MemberIDs)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Team added.")

	return web.Back()
}

func UpdateTeam(r *web.Request) *web.Response {
	tenant, form, err := managerForm[TeamForm](r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "team")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		team, err := findTeam(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := ensureTeamNameFree(ctx, tenant, form.Name, &team.ID); err != nil {
			return err
		}
		if err := model.Update(ctx, &team, db.Values{"name": strings.TrimSpace(form.Name)}); err != nil {
			return err
		}

		return syncTeam(ctx, tenant, team, form.MemberIDs)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Team saved.")

	return web.Back()
}

func DestroyTeam(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "team")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		team, err := findTeam(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &team, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityTeam, id, "Team removed.")

	return web.Back()
}

type NewToken struct {
	Name          string              `json:"name"`
	Ability       models.TokenAbility `json:"ability"`
	ExpiresInDays *int                `json:"expires_in_days"`
}

func (f *NewToken) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.Ability, rule.Required, rule.In(models.AbilityRead, models.AbilityWrite)),
		rule.Field(&f.ExpiresInDays, rule.Min(1), rule.Max(730)),
	)
}

func StoreToken(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewToken]()
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Capabilities.RESTAPI {
		return web.Fail(lookups.Invalid("name", "API tokens require the Scale plan or higher."))
	}

	plain, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (string, error) {
		plain, token := IssueToken(tenant.WorkspaceID, tenant.UserID, form.Name, form.Ability)
		if form.ExpiresInDays != nil {
			expires := date.Now(ctx).Add(time.Duration(*form.ExpiresInDays) * 24 * time.Hour)
			token.ExpiresAt = &expires
		}

		return plain, model.Create(ctx, &token)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "new_token", plain)

	return web.Back()
}

func IssueToken(workspaceID, userID uuid.UUID, name string, ability models.TokenAbility) (string, models.APIToken) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	prefix := "noria_"
	plain := prefix + base64.RawURLEncoding.EncodeToString(raw)

	return plain, models.APIToken{
		WorkspaceID: workspaceID,
		UserID:      userID,
		Name:        strings.TrimSpace(name),
		Prefix:      plain[:len(prefix)+4],
		TokenHash:   HashToken(plain),
		Ability:     ability,
	}
}

func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))

	return hex.EncodeToString(sum[:])
}

func DestroyToken(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "token")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		token, err := model.Query[models.APIToken]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			Scope(models.LiveTokens).
			First(ctx)
		if err != nil {
			return err
		}
		if token.UserID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return &web.Error{Status: http.StatusNotFound}
		}

		return model.Update(ctx, &token, db.Values{"revoked_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Token revoked.")

	return web.Back()
}

type WebhookForm struct {
	URL         string   `json:"url"`
	Description *string  `json:"description"`
	Events      []string `json:"events"`
	Active      *bool    `json:"active"`
}

func (f *WebhookForm) Rules() validation.Rules {
	allowed := append([]string{"*"}, EventTypes...)

	return validation.For(f,
		rule.Field(&f.URL, rule.Required, rule.URL, rule.Max(1024)),
		rule.Field(&f.Description, rule.Max(256)),
		rule.Field(&f.Events, rule.Required, rule.Max(64), rule.Each(rule.In(allowed...), rule.Distinct)),
	)
}

func StoreWebhook(r *web.Request) *web.Response {
	tenant, form, err := managerForm[WebhookForm](r)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Capabilities.Webhooks {
		return web.Fail(lookups.Invalid("url", "Webhooks require the Scale plan or higher."))
	}
	if err := checkTarget(r, form.URL); err != nil {
		return web.Fail(err)
	}

	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	secret := "whsec_" + base64.RawURLEncoding.EncodeToString(raw)

	err = tenant.Scope(r, func(ctx context.Context) error {
		endpoint := models.WebhookEndpoint{
			WorkspaceID: tenant.WorkspaceID,
			URL:         form.URL,
			Description: form.Description,
			Events:      strings.Join(form.Events, ","),
			Secret:      crypt.NewEncrypted(secret),
			CreatorID:   tenant.UserID,
		}

		return model.Create(ctx, &endpoint)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "webhook_secret", secret)

	return web.Back()
}

func UpdateWebhook(r *web.Request) *web.Response {
	tenant, form, err := managerForm[WebhookForm](r)
	if err != nil {
		return web.Fail(err)
	}
	if err := checkTarget(r, form.URL); err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "webhook")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		endpoint, err := findWebhook(ctx, tenant, id)
		if err != nil {
			return err
		}

		change := db.Values{"url": form.URL, "description": form.Description, "events": strings.Join(form.Events, ",")}
		if form.Active != nil {
			change["disabled_at"] = nil
			if !*form.Active {
				change["disabled_at"] = date.Now(ctx)
			}
		}

		return model.Update(ctx, &endpoint, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Webhook saved.")

	return web.Back()
}

func DestroyWebhook(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "webhook")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		endpoint, err := findWebhook(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &endpoint, db.Values{"deleted_at": date.Now(ctx), "disabled_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Webhook removed.")

	return web.Back()
}

func RetryDelivery(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "delivery")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		delivery, err := model.Query[models.WebhookDelivery]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			First(ctx)
		if err != nil {
			return err
		}
		if delivery.Status == models.DeliveryDelivered {
			return lookups.Invalid("delivery", "This event was already delivered.")
		}
		if err := model.Update(ctx, &delivery, db.Values{"status": models.DeliveryPending, "failed_at": nil}); err != nil {
			return err
		}

		_, err = queue.Dispatch(ctx, jobs.DeliverWebhook{WorkspaceID: tenant.WorkspaceID, DeliveryID: delivery.ID})

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Delivery queued again.")

	return web.Back()
}

func manager(r *web.Request) (tenancy.Tenant, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, err
	}

	return tenant, tenant.RequireManager()
}

func managerForm[T any](r *web.Request) (tenancy.Tenant, T, error) {
	var form T
	tenant, err := manager(r)
	if err != nil {
		return tenant, form, err
	}

	form, err = r.Validate[T]()

	return tenant, form, err
}

func findTeam(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Team, error) {
	return model.Query[models.Team]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveTeams).
		First(ctx)
}

func ensureTeamNameFree(ctx context.Context, tenant tenancy.Tenant, name string, except *uuid.UUID) error {
	taken, err := model.Query[models.Team]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereRaw("lower(name) = lower(?)", strings.TrimSpace(name)).
		When(except != nil, func(q *model.Builder[models.Team]) *model.Builder[models.Team] {
			return q.WhereNe("id", *except)
		}).
		Scope(models.LiveTeams).
		Exists(ctx)
	if err != nil {
		return err
	}
	if taken {
		return lookups.Invalid("name", "Another team already has this name.")
	}

	return nil
}

func syncTeam(ctx context.Context, tenant tenancy.Tenant, team models.Team, memberIDs []uuid.UUID) error {
	for _, id := range memberIDs {
		if err := lookups.EnsureMember(ctx, tenant, &id, "member_ids"); err != nil {
			return err
		}
	}

	current, err := db.Select[uuid.UUID](ctx, "SELECT user_id FROM team_members WHERE workspace_id = ? AND team_id = ?", tenant.WorkspaceID, team.ID)
	if err != nil {
		return err
	}

	for _, id := range current {
		if !slices.Contains(memberIDs, id) {
			if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND team_id = ? AND user_id = ?", tenant.WorkspaceID, team.ID, id); err != nil {
				return err
			}
		}
	}
	for _, id := range memberIDs {
		if slices.Contains(current, id) {
			continue
		}
		member := models.TeamMember{WorkspaceID: tenant.WorkspaceID, TeamID: team.ID, UserID: id}
		if err := model.Create(ctx, &member); err != nil {
			return err
		}
	}

	return nil
}

func findWebhook(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.WebhookEndpoint, error) {
	return model.Query[models.WebhookEndpoint]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveWebhooks).
		First(ctx)
}

func checkTarget(ctx context.Context, target string) error {
	parsed, err := url.Parse(target)
	if err != nil {
		return lookups.Invalid("url", "Enter a full web address.")
	}

	production := config.From(ctx).App.Env == config.Production
	if production && parsed.Scheme != "https" {
		return lookups.Invalid("url", "Webhooks must use https.")
	}
	if !production {
		return nil
	}

	host := parsed.Hostname()
	if ip := net.ParseIP(host); ip != nil && !jobs.PublicIP(ip) {
		return lookups.Invalid("url", "Webhooks can't point at a private address.")
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".internal") {
		return lookups.Invalid("url", fmt.Sprintf("Webhooks can't point at %s.", host))
	}

	return nil
}

const (
	accessLife  = time.Hour
	refreshLife = 60 * 24 * time.Hour
	codeLife    = 5 * time.Minute
)

var oauthScopes = []string{"crm:read", "crm:write"}

func issuer(ctx context.Context) string {
	return strings.TrimRight(config.From(ctx).App.URL, "/")
}

func MCPResource(ctx context.Context) string {
	return issuer(ctx) + "/mcp"
}

func ResourceMetadataURL(ctx context.Context) string {
	return issuer(ctx) + "/.well-known/oauth-protected-resource"
}

func ProtectedResource(r *web.Request) *web.Response {
	return web.JSON(map[string]any{
		"resource":                 MCPResource(r),
		"resource_name":            "Noria CRM",
		"authorization_servers":    []string{issuer(r)},
		"scopes_supported":         oauthScopes,
		"bearer_methods_supported": []string{"header"},
	})
}

func AuthorizationServer(r *web.Request) *web.Response {
	base := issuer(r)

	return web.JSON(map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"client_id_metadata_document_supported": true,
		"scopes_supported":                      oauthScopes,
	})
}

func oauthError(status int, code, description string) *web.Response {
	return web.JSON(map[string]string{"error": code, "error_description": description}).WithStatus(status).WithHeader("Cache-Control", "no-store")
}

func allowedRedirect(raw string) bool {
	target, err := url.Parse(raw)
	if err != nil || target.Fragment != "" || target.User != nil || target.Hostname() == "" || len(raw) > 2048 {
		return false
	}
	if target.Scheme == "https" {
		return true
	}
	host := target.Hostname()

	return target.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

func Register(r *web.Request) *web.Response {
	if _, err := rate.Attempt(r, "oauth-register:"+r.IP(), rate.PerHour(20)); err != nil {
		return oauthError(http.StatusTooManyRequests, "slow_down", "Too many registrations from this address.")
	}
	var body struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body); err != nil {
		return oauthError(http.StatusBadRequest, "invalid_client_metadata", "Send the client metadata as JSON.")
	}
	if len(body.RedirectURIs) == 0 || len(body.RedirectURIs) > 10 {
		return oauthError(http.StatusBadRequest, "invalid_redirect_uri", "Register between one and ten redirect URIs.")
	}
	for _, redirect := range body.RedirectURIs {
		if !allowedRedirect(redirect) {
			return oauthError(http.StatusBadRequest, "invalid_redirect_uri", "Redirect URIs must use https, or http on localhost.")
		}
	}
	name := strings.TrimSpace(body.ClientName)
	if name == "" {
		name = "An MCP client"
	}
	name = string([]rune(name)[:min(len([]rune(name)), 64)])

	raw := make([]byte, 18)
	_, _ = rand.Read(raw)
	client := models.OAuthClient{ClientID: "mcp_" + base64.RawURLEncoding.EncodeToString(raw), Name: name, RedirectURIs: strings.Join(body.RedirectURIs, "\n")}
	if err := model.Create(r, &client); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{
		"client_id":                  client.ClientID,
		"client_name":                client.Name,
		"redirect_uris":              body.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}).WithStatus(http.StatusCreated)
}

func findClient(ctx context.Context, clientID, redirect string) (models.OAuthClient, bool) {
	client, err := model.Query[models.OAuthClient]().WhereEq("client_id", clientID).First(ctx)
	if err != nil {
		return client, false
	}

	return client, redirect == "" || slices.Contains(strings.Split(client.RedirectURIs, "\n"), redirect)
}

func clientForAuthorization(r *web.Request, request AuthorizeQuery) (models.OAuthClient, bool) {
	if !strings.HasPrefix(request.ClientID, "https://") {
		return findClient(r, request.ClientID, request.RedirectURI)
	}
	if !allowedRedirect(request.RedirectURI) || request.ResponseType != "code" || request.CodeChallengeMethod != "S256" ||
		len(request.CodeChallenge) < 43 || len(request.CodeChallenge) > 128 || !targetsMCP(r, request.Resource) {
		return models.OAuthClient{}, false
	}
	if _, err := rate.Attempt(r, "oauth-metadata:"+r.IP(), rate.PerMinute(12)); err != nil {
		return models.OAuthClient{}, false
	}
	if err := loadClientMetadata(r, request.ClientID, request.RedirectURI); err != nil {
		return models.OAuthClient{}, false
	}
	return findClient(r, request.ClientID, request.RedirectURI)
}

func loadClientMetadata(ctx context.Context, clientID, redirect string) error {
	invalid := errors.New("Invalid client metadata.")
	target, err := url.Parse(clientID)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil ||
		target.Path == "" || target.Path == "/" || target.Fragment != "" || len(clientID) > 2048 ||
		(target.Port() != "" && target.Port() != "443") {
		return invalid
	}

	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	response, err := jobs.Outbound(ctx).CheckRedirect(func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}).Stream(ctx, http.MethodGet, clientID)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return invalid
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (32<<10)+1))
	if err != nil || len(raw) > 32<<10 {
		return invalid
	}
	var document struct {
		ClientID     string   `json:"client_id"`
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if json.Unmarshal(raw, &document) != nil || document.ClientID != clientID ||
		len(document.RedirectURIs) == 0 || len(document.RedirectURIs) > 10 ||
		!slices.Contains(document.RedirectURIs, redirect) || (document.AuthMethod != "" && document.AuthMethod != "none") {
		return invalid
	}
	for _, uri := range document.RedirectURIs {
		if !allowedRedirect(uri) {
			return invalid
		}
	}
	name := []rune(strings.TrimSpace(document.ClientName))
	if len(name) == 0 {
		return invalid
	}
	now := date.Now(ctx)
	_, err = db.Exec(ctx, `INSERT INTO oauth_clients (client_id, name, redirect_uris, created_at, updated_at)
        VALUES (?, ?, ?, ?, ?) ON CONFLICT (client_id) DO UPDATE
        SET name = EXCLUDED.name, redirect_uris = EXCLUDED.redirect_uris, updated_at = EXCLUDED.updated_at`,
		clientID, string(name[:min(len(name), 64)]), strings.Join(document.RedirectURIs, "\n"), now, now)
	return err
}

func redirectWith(redirect string, values url.Values) string {
	target, _ := url.Parse(redirect)
	query := target.Query()
	for key, list := range values {
		for _, value := range list {
			if value != "" {
				query.Set(key, value)
			}
		}
	}
	target.RawQuery = query.Encode()

	return target.String()
}

type AuthorizeQuery struct {
	ResponseType        string `json:"response_type"`
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state"`
	Scope               string `json:"scope"`
	Resource            string `json:"resource"`
}

func Authorize(r *web.Request) *web.Response {
	query := r.URL.Query()
	request := AuthorizeQuery{
		ResponseType: query.Get("response_type"), ClientID: query.Get("client_id"), RedirectURI: query.Get("redirect_uri"),
		CodeChallenge: query.Get("code_challenge"), CodeChallengeMethod: query.Get("code_challenge_method"),
		State: query.Get("state"), Scope: query.Get("scope"), Resource: query.Get("resource"),
	}
	client, ok := clientForAuthorization(r, request)
	if !ok || request.RedirectURI == "" {
		return inertia.Render("oauth/Authorize", inertia.Props{"problem": "This app is not registered with Noria CRM, or it asked to return somewhere it did not register. Add the connector again from the app."})
	}
	fail := func(code, description string) *web.Response {
		return web.Redirect(redirectWith(request.RedirectURI, url.Values{"error": {code}, "error_description": {description}, "state": {request.State}, "iss": {issuer(r)}}))
	}
	if request.ResponseType != "code" {
		return fail("unsupported_response_type", "Only the code flow is supported.")
	}
	if request.CodeChallengeMethod != "S256" || len(request.CodeChallenge) < 43 || len(request.CodeChallenge) > 128 {
		return fail("invalid_request", "A PKCE S256 code challenge is required.")
	}
	if !targetsMCP(r, request.Resource) {
		return fail("invalid_target", "This server only issues tokens for "+MCPResource(r)+".")
	}

	user := models.CurrentUser(r)
	memberships, err := tenancy.AsUser(r, user.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().With("workspace").WhereEq("user_id", user.ID).Scope(models.LiveMemberships).Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	choices := make([]map[string]any, 0, len(memberships))
	for _, membership := range memberships {
		if membership.Workspace != nil && membership.Workspace.Available() && membership.Workspace.PlanSpec().Capabilities.MCPConnector {
			choices = append(choices, map[string]any{"id": membership.WorkspaceID, "name": membership.Workspace.Name})
		}
	}
	chosen, err := tenancy.Chosen(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}
	current := ""
	if chosen != nil {
		current = chosen.String()
	}
	request.Resource = MCPResource(r)
	requestID := uuid.NewV7().String()
	r.Session().Put("oauth:request:"+requestID, consentRequest{Query: request, ExpiresAt: date.Now(r).Add(10 * time.Minute)})

	return inertia.Render("oauth/Authorize", inertia.Props{
		"client":     map[string]string{"name": client.Name, "host": hostOf(request.RedirectURI)},
		"request_id": requestID,
		"workspaces": choices,
		"current":    current,
		"write":      wantsWrite(request.Scope),
	})
}

func targetsMCP(ctx context.Context, resource string) bool {
	return strings.TrimRight(resource, "/") == MCPResource(ctx)
}

// The grant is already bound to the MCP resource, so a token request that omits it loses nothing.
func boundTarget(ctx context.Context, resource string) bool {
	return resource == "" || targetsMCP(ctx, resource)
}

func wantsWrite(scope string) bool {
	return slices.Contains(strings.Fields(scope), "crm:write")
}

func hostOf(raw string) string {
	target, err := url.Parse(raw)
	if err != nil {
		return raw
	}

	return target.Host
}

type consentRequest struct {
	Query     AuthorizeQuery `json:"query"`
	ExpiresAt time.Time      `json:"expires_at"`
}

type Consent struct {
	RequestID   uuid.UUID           `json:"request_id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	Ability     models.TokenAbility `json:"ability"`
	Allow       bool                `json:"allow"`
}

func (f *Consent) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.RequestID, rule.Required),
		rule.Field(&f.Ability, rule.Required, rule.In(models.AbilityRead, models.AbilityWrite)),
	)
}

func Consented(r *web.Request) *web.Response {
	form, err := r.Validate[Consent]()
	if err != nil {
		return web.Fail(err)
	}
	key := "oauth:request:" + form.RequestID.String()
	saved, ok := r.Session().Value[consentRequest](key)
	if !ok || !saved.ExpiresAt.After(date.Now(r)) {
		return web.Fail(lookups.Invalid("request_id", "This authorization expired. Reconnect the app."))
	}
	request := saved.Query
	client, ok := findClient(r, request.ClientID, request.RedirectURI)
	if !ok {
		return web.Abort(http.StatusBadRequest)
	}
	back := url.Values{"state": {request.State}, "iss": {issuer(r)}}
	if !targetsMCP(r, request.Resource) {
		back.Set("error", "invalid_target")
		return inertia.Location(redirectWith(request.RedirectURI, back))
	}

	user := models.CurrentUser(r)
	if form.Allow {
		tenant, _, err := tenancy.Member(r, form.WorkspaceID, user.ID)
		if err != nil {
			return web.Fail(lookups.Invalid("workspace_id", "Pick one of your workspaces."))
		}
		if !tenant.Capabilities.MCPConnector {
			return web.Fail(lookups.Invalid("workspace_id", "The MCP connector requires the Scale plan or higher."))
		}
	}
	fresh, err := cache.Add(r, key+":used", true, 10*time.Minute)
	if err != nil {
		return web.Fail(err)
	}
	if !fresh {
		return web.Fail(lookups.Invalid("request_id", "This authorization was already used. Reconnect the app."))
	}
	r.Session().Forget(key)
	if !form.Allow {
		back.Set("error", "access_denied")
		return inertia.Location(redirectWith(request.RedirectURI, back))
	}

	ability := form.Ability
	if !wantsWrite(request.Scope) {
		ability = models.AbilityRead
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)
	code := base64.RawURLEncoding.EncodeToString(raw)
	err = tenancy.Run(r, form.WorkspaceID, func(ctx context.Context) error {
		if err := tenancy.LockMember(ctx, form.WorkspaceID, user.ID); err != nil {
			return err
		}
		now := date.Now(ctx)
		grant := models.OAuthCode{
			WorkspaceID: form.WorkspaceID, UserID: user.ID, OAuthClientID: client.ID, CodeHash: HashToken(code),
			RedirectURI: request.RedirectURI, CodeChallenge: request.CodeChallenge, Ability: ability, Resource: &request.Resource,
			ExpiresAt: now.Add(codeLife), CreatedAt: now,
		}
		return model.Create(ctx, &grant)
	})
	if err != nil {
		return web.Fail(err)
	}
	slog.InfoContext(r, "connector authorized", "client", client.Name, "workspace", form.WorkspaceID, "user", user.ID)
	back.Set("code", code)

	return inertia.Location(redirectWith(request.RedirectURI, back))
}

func IssueOAuthToken(r *web.Request) *web.Response {
	if err := r.ParseForm(); err != nil {
		return oauthError(http.StatusBadRequest, "invalid_request", "Send the request form-encoded.")
	}
	if _, err := rate.Attempt(r, "oauth-token:"+r.IP(), rate.PerMinute(30)); err != nil {
		return oauthError(http.StatusTooManyRequests, "slow_down", "Too many requests.")
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		return exchangeCode(r)
	case "refresh_token":
		return refresh(r)
	}

	return oauthError(http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
}

func exchangeCode(r *web.Request) *web.Response {
	form := r.PostForm
	client, ok := findClient(r, form.Get("client_id"), form.Get("redirect_uri"))
	if !ok {
		return oauthError(http.StatusUnauthorized, "invalid_client", "This client is not registered.")
	}
	hash := HashToken(form.Get("code"))
	grant, err := tenancy.ByTokenHash(r, hash, func(ctx context.Context) (models.OAuthCode, error) {
		return model.Query[models.OAuthCode]().WhereEq("code_hash", hash).First(ctx)
	})
	if err != nil || grant.OAuthClientID != client.ID || grant.RedirectURI != form.Get("redirect_uri") || grant.UsedAt != nil || grant.ExpiresAt.Before(date.Now(r)) {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The code is wrong, used or expired.")
	}
	verifier := sha256.Sum256([]byte(form.Get("code_verifier")))
	if base64.RawURLEncoding.EncodeToString(verifier[:]) != grant.CodeChallenge {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The code verifier does not match.")
	}
	if grant.Resource == nil || *grant.Resource != MCPResource(r) || !boundTarget(r, form.Get("resource")) {
		return oauthError(http.StatusBadRequest, "invalid_target", "This server only issues tokens for "+MCPResource(r)+".")
	}
	grantTenant, _, err := tenancy.Member(r, grant.WorkspaceID, grant.UserID)
	if err != nil {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The person who approved this is no longer in the workspace.")
	}
	if !grantTenant.Capabilities.MCPConnector {
		return oauthError(http.StatusForbidden, "access_denied", "The MCP connector requires the Scale plan or higher.")
	}

	var plain, refreshToken string
	err = tenancy.Run(r, grant.WorkspaceID, func(ctx context.Context) error {
		if err := tenancy.LockMember(ctx, grant.WorkspaceID, grant.UserID); err != nil {
			return err
		}
		used, err := db.Exec(ctx, "UPDATE oauth_codes SET used_at = ? WHERE workspace_id = ? AND id = ? AND used_at IS NULL", date.Now(ctx), grant.WorkspaceID, grant.ID)
		if err != nil {
			return err
		}
		if rows, _ := used.RowsAffected(); rows == 0 {
			return errCodeUsed
		}
		var token models.APIToken
		plain, token = IssueToken(grant.WorkspaceID, grant.UserID, client.Name, grant.Ability)
		refreshToken = newRefreshToken()
		now := date.Now(ctx)
		expires, refreshExpires, hash := now.Add(accessLife), now.Add(refreshLife), HashToken(refreshToken)
		token.ExpiresAt, token.RefreshExpiresAt, token.RefreshHash, token.OAuthClientID = &expires, &refreshExpires, &hash, &client.ID
		token.OAuthResource = grant.Resource
		return model.Create(ctx, &token)
	})
	if errors.Is(err, errCodeUsed) || db.IsNotFound(err) {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The code is wrong, used or expired.")
	}
	if err != nil {
		return web.Fail(err)
	}

	return tokenResponse(plain, refreshToken, grant.Ability)
}

var errCodeUsed = errors.New("the code was already used")

func newRefreshToken() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)

	return "noria_rt_" + base64.RawURLEncoding.EncodeToString(raw)
}

func tokenResponse(access, refreshToken string, ability models.TokenAbility) *web.Response {
	scope := "crm:read"
	if ability == models.AbilityWrite {
		scope = "crm:read crm:write"
	}

	return web.JSON(map[string]any{
		"access_token": access, "token_type": "Bearer", "expires_in": int(accessLife.Seconds()), "refresh_token": refreshToken, "scope": scope,
	}).WithHeader("Cache-Control", "no-store")
}

func refresh(r *web.Request) *web.Response {
	form := r.PostForm
	client, ok := findClient(r, form.Get("client_id"), "")
	if !ok {
		return oauthError(http.StatusUnauthorized, "invalid_client", "This client is not registered.")
	}
	hash := HashToken(form.Get("refresh_token"))
	token, err := tenancy.ByTokenHash(r, hash, func(ctx context.Context) (models.APIToken, error) {
		return model.Query[models.APIToken]().WhereEq("refresh_hash", hash).First(ctx)
	})
	if err != nil || token.RevokedAt != nil || token.OAuthClientID == nil || *token.OAuthClientID != client.ID ||
		token.RefreshExpiresAt == nil || token.RefreshExpiresAt.Before(date.Now(r)) {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The refresh token is wrong, revoked or expired.")
	}
	if !boundTarget(r, form.Get("resource")) || token.OAuthResource != nil && *token.OAuthResource != MCPResource(r) {
		return oauthError(http.StatusBadRequest, "invalid_target", "This server only issues tokens for "+MCPResource(r)+".")
	}
	tokenTenant, _, err := tenancy.Member(r, token.WorkspaceID, token.UserID)
	if err != nil {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The person who approved this is no longer in the workspace.")
	}
	if !tokenTenant.Capabilities.MCPConnector {
		return oauthError(http.StatusForbidden, "access_denied", "The MCP connector requires the Scale plan or higher.")
	}

	plain, fresh := IssueToken(token.WorkspaceID, token.UserID, token.Name, token.Ability)
	refreshToken := newRefreshToken()
	err = tenancy.Run(r, token.WorkspaceID, func(ctx context.Context) error {
		if err := tenancy.LockMember(ctx, token.WorkspaceID, token.UserID); err != nil {
			return err
		}
		now := date.Now(ctx)
		rotated, err := db.Exec(ctx, `UPDATE api_tokens SET token_hash = ?, prefix = ?, refresh_hash = ?, expires_at = ?, refresh_expires_at = ?, updated_at = ?, oauth_resource = ?
            WHERE workspace_id = ? AND id = ? AND refresh_hash = ? AND revoked_at IS NULL`,
			fresh.TokenHash, fresh.Prefix, HashToken(refreshToken), now.Add(accessLife), now.Add(refreshLife), now, MCPResource(r), token.WorkspaceID, token.ID, hash)
		if err != nil {
			return err
		}
		if rows, _ := rotated.RowsAffected(); rows == 0 {
			return errCodeUsed
		}
		return nil
	})
	if errors.Is(err, errCodeUsed) || db.IsNotFound(err) {
		return oauthError(http.StatusBadRequest, "invalid_grant", "The refresh token was already used.")
	}
	if err != nil {
		return web.Fail(err)
	}

	return tokenResponse(plain, refreshToken, token.Ability)
}
