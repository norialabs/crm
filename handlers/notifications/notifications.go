package notifications

import (
	"cmp"
	"context"
	"net/http"
	"slices"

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

const listed = 200

type entry struct {
	models.Notification
	Workspace string `json:"workspace"`
}

func Index(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	seats, err := alerts.SeatsOf(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}

	list := []entry{}
	for _, seat := range seats {
		found, err := tenancy.RunValue(tenancy.Without(r), seat.WorkspaceID, func(ctx context.Context) ([]models.Notification, error) {
			return model.Query[models.Notification]().
				WhereEq("workspace_id", seat.WorkspaceID).
				WhereEq("user_id", user.ID).
				OrderByDesc("created_at").
				OrderByDesc("id").
				Limit(listed).
				Get(ctx)
		})
		if err != nil {
			return web.Fail(err)
		}
		for _, notice := range found {
			list = append(list, entry{Notification: notice, Workspace: seat.Name})
		}
	}

	slices.SortFunc(list, func(a, b entry) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID.String(), a.ID.String()))
	})
	if len(list) > listed {
		list = list[:listed]
	}

	return inertia.Render("notifications/Index", inertia.Props{"notifications": list, "workspaces": len(seats)})
}

func Read(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	id, err := lookups.RouteID(r, "notification")
	if err != nil {
		return web.Fail(err)
	}
	seats, err := alerts.SeatsOf(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}

	for _, seat := range seats {
		notice, err := tenancy.RunValue(tenancy.Without(r), seat.WorkspaceID, func(ctx context.Context) (models.Notification, error) {
			notice, err := model.Query[models.Notification]().
				WhereEq("workspace_id", seat.WorkspaceID).
				WhereEq("user_id", user.ID).
				WhereEq("id", id).
				First(ctx)
			if err != nil || notice.ReadAt != nil {
				return notice, err
			}

			return notice, model.Update(ctx, &notice, db.Values{"read_at": date.Now(ctx)})
		})
		if db.IsNotFound(err) {
			continue
		}
		if err != nil {
			return web.Fail(err)
		}

		return inertia.Location(notice.URL)
	}

	return web.Abort(http.StatusNotFound)
}

func ReadAll(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	seats, err := alerts.SeatsOf(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}

	for _, seat := range seats {
		err := tenancy.Run(tenancy.Without(r), seat.WorkspaceID, func(ctx context.Context) error {
			_, err := db.Exec(ctx, "UPDATE notifications SET read_at = ?, updated_at = ? WHERE workspace_id = ? AND user_id = ? AND read_at IS NULL",
				date.Now(ctx), date.Now(ctx), seat.WorkspaceID, user.ID)
			return err
		})
		if err != nil {
			return web.Fail(err)
		}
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
