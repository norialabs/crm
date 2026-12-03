package privacy

import (
	"context"
	"encoding/json"
	"strings"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/lookups"
	"app/models"
	"app/tenancy"
)

type ConsentState struct {
	Channel string          `json:"channel"`
	Latest  *models.Consent `json:"latest"`
}

func ForContact(ctx context.Context, tenant tenancy.Tenant, contactID uuid.UUID) ([]ConsentState, []models.Consent, error) {
	history, err := model.Query[models.Consent]().
		With("recorder").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("contact_id", contactID).
		OrderByDesc("recorded_at").
		OrderByDesc("id").
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}

	states := make([]ConsentState, 0, len(models.ConsentChannels))
	for _, channel := range models.ConsentChannels {
		state := ConsentState{Channel: channel}
		for index := range history {
			if history[index].Channel == channel {
				state.Latest = &history[index]
				break
			}
		}
		states = append(states, state)
	}

	return states, history, nil
}

type ConsentForm struct {
	Channel string  `json:"channel"`
	Status  string  `json:"status"`
	Basis   string  `json:"basis"`
	Source  string  `json:"source"`
	Note    *string `json:"note"`
}

func (f *ConsentForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Channel, rule.Required, rule.In(models.ConsentChannels...)),
		rule.Field(&f.Status, rule.Required, rule.In("granted", "withdrawn")),
		rule.Field(&f.Basis, rule.Required, rule.In(models.ConsentBases...)),
		rule.Field(&f.Source, rule.Required, rule.Max(64)).Label("how you know"),
		rule.Field(&f.Note, rule.Max(512)),
	)
}

func StoreConsent(r *web.Request) *web.Response {
	tenant, contactID, err := contactParam(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ConsentForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureContact(ctx, tenant, contactID); err != nil {
			return err
		}

		return actions.RecordConsent(ctx, models.Consent{
			WorkspaceID: tenant.WorkspaceID, ContactID: contactID, Channel: form.Channel, Status: form.Status,
			Basis: form.Basis, Source: strings.TrimSpace(form.Source), Note: form.Note, RecorderID: &tenant.UserID,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Consent recorded.")

	return web.Back()
}

func Export(r *web.Request) *web.Response {
	tenant, contactID, err := contactParam(r)
	if err != nil {
		return web.Fail(err)
	}

	export, err := actions.ExportContact(r, tenant.WorkspaceID, contactID, tenant.UserID)
	if err != nil {
		return web.Fail(err)
	}

	encoded, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return web.Fail(err)
	}

	return web.Text(string(encoded)).
		WithHeader("Content-Type", "application/json; charset=utf-8").
		WithHeader("Content-Disposition", `attachment; filename="contact-`+contactID.String()+`.json"`)
}

type Erasure struct {
	Confirm string  `json:"confirm"`
	Note    *string `json:"note"`
}

func (f *Erasure) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Confirm, rule.Required, rule.In("ERASE")),
		rule.Field(&f.Note, rule.Max(512)),
	)
}

func Erase(r *web.Request) *web.Response {
	tenant, contactID, err := contactParam(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Erasure]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		return ensureContact(ctx, tenant, contactID)
	})
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.EraseContact(r, tenant.WorkspaceID, contactID, tenant.UserID, form.Note); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Their personal data was erased. The record of the request is kept.")

	return web.Redirect(tenant.Path("/contacts"))
}

type Settings struct {
	MessageRetentionDays *int32 `json:"message_retention_days"`
	OutreachNeedsConsent bool   `json:"outreach_needs_consent"`
}

func (f *Settings) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.MessageRetentionDays, rule.Min(30), rule.Max(3650)))
}

func UpdateSettings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Settings]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &workspace, db.Values{
			"message_retention_days": form.MessageRetentionDays,
			"outreach_needs_consent": form.OutreachNeedsConsent,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Privacy settings saved.")

	return web.Back()
}

func Requests(ctx context.Context, tenant tenancy.Tenant) ([]models.DataRequest, error) {
	return model.Query[models.DataRequest]().
		With("handler").
		WhereEq("workspace_id", tenant.WorkspaceID).
		OrderByDesc("completed_at").
		Limit(50).
		Get(ctx)
}

func contactParam(r *web.Request) (tenancy.Tenant, uuid.UUID, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, uuid.UUID{}, err
	}

	id, err := lookups.RouteID(r, "contact")

	return tenant, id, err
}

func ensureContact(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	_, err := model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveContacts).
		First(ctx)

	return err
}
