package tenancy

import (
	"context"
	"net/http"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/models"
)

type Tenant struct {
	WorkspaceID uuid.UUID   `json:"workspace_id"`
	Slug        string      `json:"slug"`
	Name        string      `json:"name"`
	Currency    string      `json:"currency"`
	Timezone    string      `json:"timezone"`
	UserID      uuid.UUID   `json:"user_id"`
	Role        models.Role `json:"role"`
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
	return Run(ctx, t.WorkspaceID, work)
}

func (t Tenant) RequireManager() error {
	if !t.Role.CanManageWorkspace() {
		return &web.Error{Status: http.StatusForbidden}
	}

	return nil
}

func (t Tenant) Path(rest string) string {
	return "/w/" + t.Slug + rest
}

func Resolve(r *web.Request, next web.Next) *web.Response {
	user := models.CurrentUser(r)
	if user == nil {
		return web.Abort(http.StatusNotFound)
	}

	workspace, err := model.Query[models.Workspace]().WhereEq("slug", r.PathValue("workspace")).First(r)
	if err != nil {
		return web.Fail(err)
	}

	membership, err := RunValue(r, workspace.ID, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			First(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	tenant := Tenant{
		WorkspaceID: workspace.ID,
		Slug:        workspace.Slug,
		Name:        workspace.Name,
		Currency:    workspace.Currency,
		Timezone:    workspace.Timezone,
		UserID:      user.ID,
		Role:        membership.Role,
	}

	inertia.Share(r, "tenant", tenant)

	return next(r.WithContext(context.WithValue(r.Context(), contextKey{}, tenant)))
}

func Run(ctx context.Context, workspaceID uuid.UUID, work func(ctx context.Context) error) error {
	return withSetting(ctx, "app.workspace_id", workspaceID.String(), work)
}

func RunValue[T any](ctx context.Context, workspaceID uuid.UUID, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.workspace_id", workspaceID.String(), work)
}

func AsUser[T any](ctx context.Context, userID uuid.UUID, work func(ctx context.Context) (T, error)) (T, error) {
	return withSettingValue(ctx, "app.user_id", userID.String(), work)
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
