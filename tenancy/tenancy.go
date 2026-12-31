package tenancy

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
	"uuid"

	"go.laravel.com/auth"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"app/events"
	"app/models"
)

type Tenant struct {
	WorkspaceID        uuid.UUID                 `json:"workspace_id"`
	Slug               string                    `json:"slug"`
	Name               string                    `json:"name"`
	Currency           string                    `json:"currency"`
	Timezone           string                    `json:"timezone"`
	UserID             uuid.UUID                 `json:"user_id"`
	Role               models.Role               `json:"role"`
	Visibility         models.Visibility         `json:"visibility"`
	Partners           bool                      `json:"partners"`
	Features           models.WorkspaceFeatures  `json:"features"`
	Plan               models.Plan               `json:"plan"`
	SubscriptionStatus models.SubscriptionStatus `json:"subscription_status"`
	TrialEndsAt        *time.Time                `json:"trial_ends_at"`
	GraceEndsAt        *time.Time                `json:"grace_ends_at"`
	Capabilities       models.PlanCapabilities   `json:"capabilities"`
}

func (t Tenant) ViewScope() models.Visibility {
	if t.Role.CanManageWorkspace() || t.Visibility == "" {
		return models.VisibleToEveryone
	}

	return t.Visibility
}

func (t Tenant) Offers(entity models.Entity) bool {
	switch entity {
	case models.EntityPartner:
		return t.Partners
	case models.EntityCompany:
		return t.Features.Has(models.ModuleCompanies)
	case models.EntityDeal:
		return t.Features.Has(models.ModuleDeals)
	case models.EntityObject:
		return t.Features.Has(models.ModuleRecords)
	}
	return true
}

func RequirePartners(r *web.Request, next web.Next) *web.Response {
	tenant, err := Current(r)
	if err != nil || !tenant.Partners {
		return web.Abort(http.StatusNotFound)
	}

	return next(r)
}

func RequireFeature(feature string) web.MiddlewareFunc {
	return func(r *web.Request, next web.Next) *web.Response {
		tenant, err := Current(r)
		if err != nil || !tenant.Features.Has(feature) {
			return web.Abort(http.StatusNotFound)
		}

		return next(r)
	}
}

func With(ctx context.Context, tenant Tenant) context.Context {
	tagWorkspace(ctx, tenant.WorkspaceID)
	return context.WithValue(ctx, contextKey{}, tenant)
}

func tagWorkspace(ctx context.Context, workspaceID uuid.UUID) {
	if workspaceID == uuid.Nil() {
		return
	}
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(attribute.String("workspace.id", workspaceID.String()))
	}
}

func Without(ctx context.Context) context.Context {
	return context.WithValue(ctx, contextKey{}, nil)
}

type contextKey struct{}

func Current(ctx context.Context) (Tenant, error) {
	tenant, ok := ctx.Value(contextKey{}).(Tenant)
	if !ok {
		return Tenant{}, &web.Error{Status: http.StatusNotFound}
	}

	return tenant, nil
}

func (t Tenant) Scope(ctx context.Context, work func(ctx context.Context) error) error {
	return Run(With(ctx, t), t.WorkspaceID, work)
}

func (t Tenant) RequireManager() error {
	if !t.Role.CanManageWorkspace() {
		return &web.Error{Status: http.StatusForbidden}
	}

	return nil
}

func (t Tenant) Path(rest string) string {
	return rest
}

// For links read outside the app: it makes the workspace current first, so the page opens in the right one.
func Link(workspaceID uuid.UUID, rest string) string {
	return "/workspaces/" + workspaceID.String() + "/open?to=" + url.QueryEscape(rest)
}

var ErrNoWorkspace = errors.New("the person belongs to no workspace")

var ErrClosing = errors.New("the workspace is waiting to be deleted")

var ErrSuspended = errors.New("the workspace is suspended")

var Unread = func(ctx context.Context, userID uuid.UUID) (int, error) { return 0, nil }

func Resolve(r *web.Request, next web.Next) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}

	workspace, membership, err := current(r, *user)
	if errors.Is(err, ErrNoWorkspace) {
		return web.Redirect("/workspaces")
	}
	if err != nil {
		return web.Fail(err)
	}

	if expected := r.Header.Get("X-Workspace"); expected != "" && expected != workspace.ID.String() {
		return elsewhere(r, workspace)
	}

	spec := workspace.PlanSpec()
	tenant := Tenant{
		WorkspaceID:        workspace.ID,
		Slug:               workspace.Slug,
		Name:               workspace.Name,
		Currency:           workspace.Currency,
		Timezone:           workspace.Timezone,
		UserID:             user.ID,
		Role:               membership.Role,
		Visibility:         workspace.Visibility,
		Partners:           workspace.PartnersEnabled && spec.AllowsModule(models.ModulePartners),
		Features:           workspace.Features(),
		Plan:               spec.Key,
		SubscriptionStatus: workspace.SubscriptionStatus,
		TrialEndsAt:        workspace.TrialEndsAt,
		GraceEndsAt:        workspace.GraceEndsAt,
		Capabilities:       spec.Capabilities,
	}

	inertia.Share(r, "tenant", tenant)
	inertia.Share(r, "unread", inertia.Lazy(func(ctx context.Context) (int, error) {
		return Unread(ctx, user.ID)
	}))
	inertia.Share(r, "object_types", inertia.Lazy(func(ctx context.Context) ([]models.ObjectType, error) {
		return RunValue(Without(ctx), workspace.ID, func(ctx context.Context) ([]models.ObjectType, error) {
			return model.Query[models.ObjectType]().WhereEq("workspace_id", workspace.ID).Scope(models.ActiveObjectTypes).
				OrderBy("position").OrderBy("id").Get(ctx)
		})
	}))
	inertia.Share(r, "suggestions", inertia.Lazy(func(ctx context.Context) (int, error) {
		return RunValue(Without(ctx), workspace.ID, func(ctx context.Context) (int, error) {
			return model.Query[models.AgentAction]().
				WhereEq("workspace_id", workspace.ID).WhereEq("requester_id", user.ID).WhereEq("status", models.ActionProposed).Count(ctx)
		})
	}))

	scoped := events.As(With(r.Context(), tenant), &user.ID, events.SourceWeb)

	return next(r.WithContext(scoped))
}

// A page rendered for one workspace must not write into another that a different tab switched to.
func elsewhere(r *web.Request, workspace models.Workspace) *web.Response {
	message := "You switched to " + workspace.Name + " in another tab, so nothing was saved here."
	if r.Header.Get("X-Inertia") == "" {
		return web.JSON(map[string]string{"message": message}).WithStatus(http.StatusConflict)
	}
	inertia.Flash(r, "toast", message)

	return inertia.Location("/")
}

func current(ctx context.Context, user models.User) (models.Workspace, models.Membership, error) {
	chosen, err := Chosen(ctx, user.ID)
	if err != nil {
		return models.Workspace{}, models.Membership{}, err
	}
	if chosen != nil {
		workspace, membership, err := seat(ctx, *chosen, user.ID)
		if err == nil || (!db.IsNotFound(err) && !errors.Is(err, ErrClosing) && !errors.Is(err, ErrSuspended)) {
			return workspace, membership, err
		}
	}

	memberships, err := AsUser(ctx, user.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			WhereRaw("EXISTS (SELECT 1 FROM workspaces w WHERE w.id = memberships.workspace_id AND w.deletion_requested_at IS NULL AND w.suspended_at IS NULL)").
			OrderBy("created_at").
			OrderBy("id").
			Limit(1).
			Get(ctx)
	})
	if err != nil {
		return models.Workspace{}, models.Membership{}, err
	}
	if len(memberships) == 0 {
		return models.Workspace{}, models.Membership{}, ErrNoWorkspace
	}

	if err := SwitchTo(ctx, user.ID, memberships[0].WorkspaceID); err != nil {
		return models.Workspace{}, models.Membership{}, err
	}

	return seat(ctx, memberships[0].WorkspaceID, user.ID)
}

func Chosen(ctx context.Context, userID uuid.UUID) (*uuid.UUID, error) {
	return db.SelectOne[*uuid.UUID](Without(ctx), "SELECT current_workspace_id FROM users WHERE id = ?", userID)
}

func seat(ctx context.Context, workspaceID, userID uuid.UUID) (models.Workspace, models.Membership, error) {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return workspace, models.Membership{}, err
	}
	if workspace.Closing() {
		return workspace, models.Membership{}, ErrClosing
	}
	if workspace.Suspended() {
		return workspace, models.Membership{}, ErrSuspended
	}

	membership, err := RunValue(Without(ctx), workspaceID, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", userID).
			Scope(models.LiveMemberships).
			First(ctx)
	})

	return workspace, membership, err
}

func SwitchTo(ctx context.Context, userID, workspaceID uuid.UUID) error {
	if _, _, err := seat(ctx, workspaceID, userID); err != nil {
		return err
	}

	_, err := db.Exec(Without(ctx), "UPDATE users SET current_workspace_id = ?, updated_at = ? WHERE id = ?", workspaceID, date.Now(ctx), userID)

	return err
}

func Run(ctx context.Context, workspaceID uuid.UUID, work func(ctx context.Context) error) error {
	_, err := RunValue(ctx, workspaceID, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, work(ctx)
	})

	return err
}

func RunValue[T any](ctx context.Context, workspaceID uuid.UUID, work func(ctx context.Context) (T, error)) (T, error) {
	tagWorkspace(ctx, workspaceID)
	return withSettingValue(ctx, "app.workspace_id", workspaceID.String(), func(ctx context.Context) (T, error) {
		tenant, ok := ctx.Value(contextKey{}).(Tenant)
		if !ok || tenant.WorkspaceID != workspaceID || tenant.ViewScope() == models.VisibleToEveryone {
			return work(ctx)
		}

		return withSettingValue(ctx, "app.viewer_id", tenant.UserID.String(), func(ctx context.Context) (T, error) {
			return withSettingValue(ctx, "app.viewer_scope", string(tenant.ViewScope()), work)
		})
	})
}

func AsUser[T any](ctx context.Context, userID uuid.UUID, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.user_id", userID.String(), work)
}

func AsPlatform[T any](ctx context.Context, userID uuid.UUID, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.platform_user_id", userID.String(), work)
}

func ByInvitationToken[T any](ctx context.Context, tokenHash string, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.invitation_token", tokenHash, work)
}

func withSetting(ctx context.Context, name, value string, work func(ctx context.Context) error) error {
	_, err := withSettingValue(ctx, name, value, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, work(ctx)
	})

	return err
}

func withSettingValue[T any](ctx context.Context, name, value string, work func(ctx context.Context) (T, error)) (T, error) {
	return db.TransactionValue(ctx, func(ctx context.Context) (T, error) {
		var zero T

		previous, err := db.SelectOne[string](ctx, "SELECT coalesce(current_setting(?, true), '')", name)
		if err != nil {
			return zero, err
		}

		if _, err := db.Exec(ctx, "SELECT set_config(?, ?, true)", name, value); err != nil {
			return zero, err
		}

		result, err := work(ctx)
		if err != nil {
			return zero, err
		}

		if _, err := db.Exec(ctx, "SELECT set_config(?, ?, true)", name, previous); err != nil {
			return zero, err
		}

		return result, nil
	})
}

func ByTokenHash[T any](ctx context.Context, tokenHash string, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.token_hash", tokenHash, work)
}

func System(ctx context.Context, workspaceID, userID uuid.UUID) (Tenant, error) {
	tenant, _, err := Member(ctx, workspaceID, userID)

	return tenant, err
}

func LockMember(ctx context.Context, workspaceID, userID uuid.UUID) error {
	_, err := model.Query[models.Membership]().WhereEq("workspace_id", workspaceID).
		WhereEq("user_id", userID).Scope(models.LiveMemberships).LockForUpdate().First(ctx)
	return err
}

func Member(ctx context.Context, workspaceID, userID uuid.UUID) (Tenant, models.User, error) {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return Tenant{}, models.User{}, err
	}
	if workspace.Closing() {
		return Tenant{}, models.User{}, ErrClosing
	}
	if workspace.Suspended() {
		return Tenant{}, models.User{}, ErrSuspended
	}

	membership, err := RunValue(Without(ctx), workspaceID, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", userID).
			Scope(models.LiveMemberships).
			First(ctx)
	})
	if err != nil {
		return Tenant{}, models.User{}, err
	}

	spec := workspace.PlanSpec()
	return Tenant{
		WorkspaceID:        workspace.ID,
		Slug:               workspace.Slug,
		Name:               workspace.Name,
		Currency:           workspace.Currency,
		Timezone:           workspace.Timezone,
		UserID:             membership.UserID,
		Role:               membership.Role,
		Visibility:         workspace.Visibility,
		Partners:           workspace.PartnersEnabled && spec.AllowsModule(models.ModulePartners),
		Features:           workspace.Features(),
		Plan:               spec.Key,
		SubscriptionStatus: workspace.SubscriptionStatus,
		TrialEndsAt:        workspace.TrialEndsAt,
		GraceEndsAt:        workspace.GraceEndsAt,
		Capabilities:       spec.Capabilities,
	}, *membership.User, nil
}

func ActAs(ctx context.Context, tenant Tenant, user *models.User, source events.Source) context.Context {
	ctx = With(ctx, tenant)
	ctx = events.As(ctx, &user.ID, source)

	return auth.WithUser(ctx, user)
}
