package notifications

import (
	"context"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/models"
	alerts "app/notifications"
	"app/tenancy"
)

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	list, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", tenant.UserID).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(200).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("notifications/Index", inertia.Props{"notifications": list})
}

func Read(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "notification")
	if err != nil {
		return web.Fail(err)
	}

	notice, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Notification, error) {
		notice, err := model.Query[models.Notification]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", tenant.UserID).
			WhereEq("id", id).
			First(ctx)
		if err != nil || notice.ReadAt != nil {
			return notice, err
		}

		return notice, model.Update(ctx, &notice, db.Values{"read_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Location(notice.URL)
}

func ReadAll(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenancy.Run(r, tenant.WorkspaceID, func(ctx context.Context) error {
		_, err := db.Exec(ctx, "UPDATE notifications SET read_at = ?, updated_at = ? WHERE workspace_id = ? AND user_id = ? AND read_at IS NULL",
			date.Now(ctx), date.Now(ctx), tenant.WorkspaceID, tenant.UserID)
		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

type PreferenceChange struct {
	Kind  alerts.Kind `json:"kind"`
	InApp bool        `json:"in_app"`
	Email bool        `json:"email"`
}

func (f *PreferenceChange) Rules() validation.Rules {
	kinds := make([]alerts.Kind, 0, len(alerts.Kinds))
	for _, info := range alerts.Kinds {
		kinds = append(kinds, info.Kind)
	}

	return validation.For(f, rule.Field(&f.Kind, rule.Required, rule.In(kinds...)))
}

func UpdatePreference(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PreferenceChange]()
	if err != nil {
		return web.Fail(err)
	}

	if err := alerts.SavePreference(r, tenant.WorkspaceID, tenant.UserID, form.Kind, form.InApp, form.Email); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}
