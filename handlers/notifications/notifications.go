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
	list, seats, err := latest(r, listed)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("notifications/Index", inertia.Props{"notifications": list, "workspaces": seats})
}

func Latest(r *web.Request) *web.Response {
	list, seats, err := latest(r, 8)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"notifications": list, "workspaces": seats})
}

func latest(r *web.Request, limit int) ([]entry, int, error) {
	user := models.CurrentUser(r)
	seats, err := alerts.SeatsOf(r, user.ID)
	if err != nil {
		return nil, 0, err
	}

	list := []entry{}
	for _, seat := range seats {
		found, err := tenancy.RunValue(tenancy.Without(r), seat.WorkspaceID, func(ctx context.Context) ([]models.Notification, error) {
			return model.Query[models.Notification]().
				WhereEq("workspace_id", seat.WorkspaceID).
				WhereEq("user_id", user.ID).
				OrderByDesc("created_at").
				OrderByDesc("id").
				Limit(limit).
				Get(ctx)
		})
		if err != nil {
			return nil, 0, err
		}
		for _, notice := range found {
			list = append(list, entry{Notification: notice, Workspace: seat.Name})
		}
	}

	slices.SortFunc(list, func(a, b entry) int {
		return cmp.Or(b.CreatedAt.Compare(a.CreatedAt), cmp.Compare(b.ID.String(), a.ID.String()))
	})
	if len(list) > limit {
		list = list[:limit]
	}

	return list, len(seats), nil
}

func Read(r *web.Request) *web.Response {
	notice, err := markNotice(r, func(ctx context.Context) any { return date.Now(ctx) })
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Location(notice.URL)
}

func Unread(r *web.Request) *web.Response {
	if _, err := markNotice(r, func(context.Context) any { return nil }); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func markNotice(r *web.Request, readAt func(context.Context) any) (models.Notification, error) {
	user := models.CurrentUser(r)
	id, err := lookups.RouteID(r, "notification")
	if err != nil {
		return models.Notification{}, err
	}
	seats, err := alerts.SeatsOf(r, user.ID)
	if err != nil {
		return models.Notification{}, err
	}

	for _, seat := range seats {
		notice, err := tenancy.RunValue(tenancy.Without(r), seat.WorkspaceID, func(ctx context.Context) (models.Notification, error) {
			notice, err := model.Query[models.Notification]().
				WhereEq("workspace_id", seat.WorkspaceID).
				WhereEq("user_id", user.ID).
				WhereEq("id", id).
				First(ctx)
			if err != nil {
				return notice, err
			}

			return notice, model.Update(ctx, &notice, db.Values{"read_at": readAt(ctx)})
		})
		if db.IsNotFound(err) {
			continue
		}

		return notice, err
	}

	return models.Notification{}, &web.Error{Status: http.StatusNotFound}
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
	Kind     alerts.Kind `json:"kind"`
	InApp    bool        `json:"in_app"`
	Email    bool        `json:"email"`
	SMS      bool        `json:"sms"`
	WhatsApp bool        `json:"whatsapp"`
	Telegram bool        `json:"telegram"`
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

	choice := alerts.Choice{InApp: form.InApp, Email: form.Email, SMS: form.SMS, WhatsApp: form.WhatsApp, Telegram: form.Telegram}
	if err := alerts.SavePreference(r, tenant.WorkspaceID, tenant.UserID, form.Kind, choice); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

type TextAlerts struct {
	SMS      *bool `json:"sms"`
	WhatsApp *bool `json:"whatsapp"`
}

func (f *TextAlerts) Rules() validation.Rules {
	return validation.For(f)
}

func UpdateTextAlerts(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[TextAlerts]()
	if err != nil {
		return web.Fail(err)
	}
	if form.WhatsApp != nil && *form.WhatsApp && !alerts.WhatsAppReady(r) {
		return web.Fail(lookups.Invalid("whatsapp", "WhatsApp alerts need an approved template set as REACH_WHATSAPP_ALERT_TEMPLATE first."))
	}

	change := db.Values{}
	if form.SMS != nil {
		change["sms_alerts"] = *form.SMS
	}
	if form.WhatsApp != nil {
		change["whatsapp_alerts"] = *form.WhatsApp
	}
	if len(change) == 0 {
		return web.Back()
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &workspace, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}
