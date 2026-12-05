package objects

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/pagination"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/events"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/tenancy"
)

type TypeForm struct {
	Singular string `json:"singular"`
	Plural   string `json:"plural"`
}

func (f *TypeForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Singular, rule.Required, rule.Max(64)),
		rule.Field(&f.Plural, rule.Required, rule.Max(64)),
	)
}

type TypeView struct {
	models.ObjectType
	Records int                  `json:"records"`
	Fields  []models.CustomField `json:"fields"`
}

func Types(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	views, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]TypeView, error) {
		types, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActiveObjectTypes).
			OrderBy("position").OrderBy("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		views := make([]TypeView, 0, len(types))
		for _, kind := range types {
			count, err := model.Query[models.Object]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("object_type_id", kind.ID).
				Scope(models.LiveObjects).Count(ctx)
			if err != nil {
				return nil, err
			}
			fields, err := records.ObjectFields(ctx, tenant, kind.ID)
			if err != nil {
				return nil, err
			}
			views = append(views, TypeView{ObjectType: kind, Records: count, Fields: fields})
		}
		return views, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Objects", inertia.Props{"types": views, "kinds": models.FieldKinds})
}

var keyCleaner = regexp.MustCompile(`[^a-z0-9]+`)

func StoreType(r *web.Request) *web.Response {
	tenant, form, err := managed[TypeForm](r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		base := strings.Trim(keyCleaner.ReplaceAllString(strings.ToLower(form.Plural), "-"), "-")
		if base == "" {
			base = "records"
		}
		key := base
		for attempt := 2; ; attempt++ {
			taken, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("key", key).Exists(ctx)
			if err != nil {
				return err
			}
			if !taken {
				break
			}
			key = fmt.Sprintf("%s-%d", base, attempt)
		}
		count, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).Count(ctx)
		if err != nil {
			return err
		}
		kind := models.ObjectType{
			WorkspaceID: tenant.WorkspaceID, Key: key, Singular: strings.TrimSpace(form.Singular),
			Plural: strings.TrimSpace(form.Plural), Position: int32(count),
		}
		return model.Create(ctx, &kind)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Plural+" added. Add the fields they need below.")

	return web.Back()
}

func UpdateType(r *web.Request) *web.Response {
	tenant, form, err := managed[TypeForm](r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "type")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		kind, err := FindType(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &kind, db.Values{"singular": strings.TrimSpace(form.Singular), "plural": strings.TrimSpace(form.Plural)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Saved.")

	return web.Back()
}

func DestroyType(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "type")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		kind, err := FindType(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &kind, db.Values{"archived_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Archived. Its records are kept and come back if you add the kind again.")

	return web.Back()
}

func FindType(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.ObjectType, error) {
	return model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.ActiveObjectTypes).First(ctx)
}

func TypeByKey(ctx context.Context, tenant tenancy.Tenant, key string) (models.ObjectType, error) {
	return model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("key", key).Scope(models.ActiveObjectTypes).First(ctx)
}

type Filters struct {
	Type          string `json:"type"`
	Q             string `json:"q"`
	lookups.Table `json:",inline"`
}

var sorting = lookups.Sorting{
	Table:    "objects",
	Columns:  map[string]string{"name": "lower(objects.name)", "created": "objects.created_at", "updated": "objects.updated_at"},
	Fallback: "updated",
}

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	var filters Filters
	if err := r.QueryInto(&filters); err != nil {
		return web.Fail(err)
	}

	type listed struct {
		kind    models.ObjectType
		objects *pagination.Paginator[models.Object]
		fields  []models.CustomField
		lookups lookups.Lookups
	}
	found, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (listed, error) {
		kind, err := TypeByKey(ctx, tenant, filters.Type)
		if db.IsNotFound(err) {
			return listed{}, &web.Error{Status: http.StatusNotFound}
		}
		if err != nil {
			return listed{}, err
		}
		page, err := model.Query[models.Object]().With("owner", "company", "contact", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("object_type_id", kind.ID).Scope(models.LiveObjects).
			When(filters.Q != "", lookups.MatchingEveryWord[models.Object](filters.Q, "objects.name", "objects.notes")).
			Scope(func(q *model.Builder[models.Object]) *model.Builder[models.Object] {
				return lookups.Sorted(q, filters.Table, sorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return listed{}, err
		}
		fields, err := records.ObjectFields(ctx, tenant, kind.ID)
		if err != nil {
			return listed{}, err
		}
		choices, err := lookups.Load(ctx, tenant)
		return listed{kind: kind, objects: page, fields: fields, lookups: choices}, err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("objects/Index", inertia.Props{
		"type": found.kind, "objects": found.objects, "filters": filters, "fields": found.fields, "lookups": found.lookups,
	})
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "object")
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		object, err := Find(ctx, tenant, id)
		if err != nil {
			return nil, err
		}
		extras, err := records.Load(ctx, tenant, models.EntityObject, id)
		if err != nil {
			return nil, err
		}
		activities, err := model.Query[models.Activity]().With("assignee", "creator").
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("object_id", id).Scope(models.LiveActivities).
			Latest("created_at").OrderByDesc("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		choices, err := lookups.Load(ctx, tenant)
		return inertia.Props{"object": object, "extras": extras, "lookups": choices, "activities": activities}, err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("objects/Show", props)
}

type ObjectForm struct {
	ObjectTypeID uuid.UUID  `json:"object_type_id"`
	Name         string     `json:"name"`
	OwnerID      *uuid.UUID `json:"owner_id"`
	CompanyID    *uuid.UUID `json:"company_id"`
	ContactID    *uuid.UUID `json:"contact_id"`
	DealID       *uuid.UUID `json:"deal_id"`
	Notes        *string    `json:"notes"`
}

func (f *ObjectForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.ObjectTypeID, rule.Required),
		rule.Field(&f.Name, rule.Required, rule.Max(256)),
		rule.Field(&f.Notes, rule.Max(20000)),
	)
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ObjectForm]()
	if err != nil {
		return web.Fail(err)
	}

	object, err := Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", object.Name+" added.")

	return web.Redirect(tenant.Path("/objects/" + object.ID.String()))
}

func Create(ctx context.Context, tenant tenancy.Tenant, form ObjectForm) (models.Object, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Object, error) {
		if _, err := FindType(ctx, tenant, form.ObjectTypeID); err != nil {
			return models.Object{}, lookups.Invalid("object_type_id", "That kind of record is not in this workspace.")
		}
		if form.OwnerID == nil {
			form.OwnerID = &tenant.UserID
		}
		if err := references(ctx, tenant, form); err != nil {
			return models.Object{}, err
		}
		object := models.Object{
			WorkspaceID: tenant.WorkspaceID, ObjectTypeID: form.ObjectTypeID, Name: strings.TrimSpace(form.Name), OwnerID: form.OwnerID,
			CompanyID: form.CompanyID, ContactID: form.ContactID, DealID: form.DealID, Notes: form.Notes,
		}
		if err := model.Create(ctx, &object); err != nil {
			return object, err
		}
		return object, events.Created(ctx, tenant.WorkspaceID, models.EntityObject, object.ID)
	})
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "object")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ObjectForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form ObjectForm) (models.Object, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Object, error) {
		object, err := Find(ctx, tenant, id)
		if err != nil {
			return object, err
		}
		if err := references(ctx, tenant, form); err != nil {
			return object, err
		}
		before := object
		if err := model.Update(ctx, &object, db.Values{
			"name": strings.TrimSpace(form.Name), "owner_id": form.OwnerID, "company_id": form.CompanyID,
			"contact_id": form.ContactID, "deal_id": form.DealID, "notes": form.Notes,
		}); err != nil {
			return object, err
		}
		return object, events.Updated(ctx, tenant.WorkspaceID, models.EntityObject, object.ID, before, object)
	})
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "object")
	if err != nil {
		return web.Fail(err)
	}

	kind, err := Remove(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	lookups.Deleted(r, models.EntityObject, id, kind.Singular+" deleted.")
	return web.Redirect(tenant.Path("/objects?type=" + kind.Key))
}

func Remove(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.ObjectType, error) {
	var kind models.ObjectType
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		object, err := Find(ctx, tenant, id)
		if err != nil {
			return err
		}
		kind = *object.Type
		if err := model.Update(ctx, &object, db.Values{"deleted_at": date.Now(ctx)}); err != nil {
			return err
		}
		return events.Deleted(ctx, tenant.WorkspaceID, models.EntityObject, object.ID)
	})
	return kind, err
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Object, error) {
	object, err := model.Query[models.Object]().With("type", "owner", "company", "contact", "deal").
		WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveObjects).First(ctx)
	if db.IsNotFound(err) {
		return object, &web.Error{Status: http.StatusNotFound}
	}

	return object, err
}

func references(ctx context.Context, tenant tenancy.Tenant, form ObjectForm) error {
	if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
		return err
	}
	if err := lookups.EnsureCompany(ctx, tenant, form.CompanyID); err != nil {
		return err
	}
	for column, id := range map[string]*uuid.UUID{"contacts": form.ContactID, "deals": form.DealID} {
		if id == nil {
			continue
		}
		found, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM "+column+" WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL)", tenant.WorkspaceID, *id)
		if err != nil {
			return err
		}
		if !found {
			return lookups.Invalid(strings.TrimSuffix(column, "s")+"_id", "That record is not in this workspace.")
		}
	}

	return nil
}

func managed[T any](r *web.Request) (tenancy.Tenant, T, error) {
	var form T
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, form, err
	}
	if err := tenant.RequireManager(); err != nil {
		return tenant, form, err
	}
	validated, err := r.Validate[T]()

	return tenant, validated, err
}
