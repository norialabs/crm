package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/jobs"
	"app/models"
	"app/tenancy"
)

var EventTypes = []string{
	"deal.created", "deal.updated", "deal.stage_changed", "deal.won", "deal.lost", "deal.reopened", "deal.reassigned", "deal.deleted",
	"organization.created", "organization.updated", "organization.deleted", "organization.merged",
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
			"scim_url":    config.From(ctx).App.URL + "/scim/v2",
			"webhooks":    []webhookView{},
			"sso":         nil,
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

		connection, err := model.Query[models.SSOConnection]().WhereEq("workspace_id", tenant.WorkspaceID).First(ctx)
		if err == nil {
			props["sso"] = connection
		} else if !db.IsNotFound(err) {
			return nil, err
		}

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
		if _, err := db.Exec(ctx, "DELETE FROM team_members WHERE workspace_id = ? AND team_id = ?", tenant.WorkspaceID, team.ID); err != nil {
			return err
		}

		return model.Update(ctx, &team, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Team removed.")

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
		rule.Field(&f.Ability, rule.Required, rule.In(models.AbilityRead, models.AbilityWrite, models.AbilitySCIM)),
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
	if form.Ability == models.AbilitySCIM {
		if err := tenant.RequireManager(); err != nil {
			return web.Fail(err)
		}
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
	if ability == models.AbilitySCIM {
		prefix = "noria_scim_"
	}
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

type SSOForm struct {
	Issuer       string      `json:"issuer"`
	ClientID     string      `json:"client_id"`
	ClientSecret *string     `json:"client_secret"`
	EmailDomain  string      `json:"email_domain" transform:"lowercase"`
	DefaultRole  models.Role `json:"default_role"`
	Enforced     bool        `json:"enforced"`
}

func (f *SSOForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Issuer, rule.Required, rule.URL, rule.Max(512)),
		rule.Field(&f.ClientID, rule.Required, rule.Max(256)),
		rule.Field(&f.ClientSecret, rule.Max(1024)),
		rule.Field(&f.EmailDomain, rule.Required, rule.Max(256), lookups.Matches(`\A[a-z0-9.-]+\.[a-z]{2,}\z`)),
		rule.Field(&f.DefaultRole, rule.Required, rule.In(models.RoleAdmin, models.RoleMember)),
	)
}

func UpdateSSO(r *web.Request) *web.Response {
	tenant, form, err := managerForm[SSOForm](r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		existing, err := model.Query[models.SSOConnection]().WhereEq("workspace_id", tenant.WorkspaceID).First(ctx)
		if db.IsNotFound(err) {
			if form.ClientSecret == nil {
				return lookups.Invalid("client_secret", "Enter the client secret from your identity provider.")
			}
			connection := models.SSOConnection{
				WorkspaceID:  tenant.WorkspaceID,
				Issuer:       strings.TrimRight(form.Issuer, "/"),
				ClientID:     form.ClientID,
				ClientSecret: crypt.NewEncrypted(*form.ClientSecret),
				EmailDomain:  form.EmailDomain,
				DefaultRole:  form.DefaultRole,
				Enforced:     form.Enforced,
			}

			return model.Create(ctx, &connection)
		}
		if err != nil {
			return err
		}

		change := db.Values{
			"issuer":       strings.TrimRight(form.Issuer, "/"),
			"client_id":    form.ClientID,
			"email_domain": form.EmailDomain,
			"default_role": form.DefaultRole,
			"enforced":     form.Enforced,
		}
		if form.ClientSecret != nil {
			change["client_secret"] = *form.ClientSecret
		}

		return model.Update(ctx, &existing, change)
	})
	if db.IsUniqueViolation(err) {
		return web.Fail(lookups.Invalid("email_domain", "Another workspace already signs in with this domain."))
	}
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Single sign-on saved.")

	return web.Back()
}

func DestroySSO(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		_, err := db.Exec(ctx, "DELETE FROM sso_connections WHERE workspace_id = ?", tenant.WorkspaceID)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Single sign-on removed.")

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
