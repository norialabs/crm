package records

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/storage"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/events"
	"app/handlers/lookups"
	"app/models"
	"app/money"
	"app/tenancy"
)

type FieldEntry struct {
	Field   models.CustomField `json:"field"`
	Values  []string           `json:"values"`
	Display *string            `json:"display"`
}

type Extras struct {
	Fields      []FieldEntry         `json:"fields"`
	Tags        []models.Tag         `json:"tags"`
	AllTags     []models.Tag         `json:"all_tags"`
	Attachments []models.Attachment  `json:"attachments"`
	History     []models.RecordEvent `json:"history"`
	Messages    []models.Message     `json:"messages"`
	Summary     *models.Insight      `json:"summary"`
	Health      *models.Insight      `json:"health"`
	Suggestions []Suggestion         `json:"suggestions"`
	Links       []Link               `json:"links"`
	Score       *actions.Score       `json:"score"`
	Fit         *models.Insight      `json:"fit"`
	Retro       *models.Insight      `json:"retro"`
}

type Suggestion struct {
	ID        uuid.UUID           `json:"id"`
	Tool      string              `json:"tool"`
	Summary   string              `json:"summary"`
	Status    models.ActionStatus `json:"status"`
	Path      *string             `json:"path"`
	Undoable  bool                `json:"undoable"`
	Error     *string             `json:"error"`
	CreatedAt time.Time           `json:"created_at"`
}

type Link struct {
	UserID   uuid.UUID `json:"user_id"`
	Name     string    `json:"name"`
	Touches  int64     `json:"touches"`
	LastAt   time.Time `json:"last_at"`
	Score    float64   `json:"score"`
	Strength string    `json:"strength"`
}

func Load(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) (Extras, error) {
	var extras Extras
	var err error

	if extras.Fields, err = fieldEntries(ctx, tenant, entity, id); err != nil {
		return extras, err
	}
	if extras.Tags, err = recordTags(ctx, tenant, entity, id); err != nil {
		return extras, err
	}
	if extras.AllTags, err = Tags(ctx, tenant); err != nil {
		return extras, err
	}

	extras.Attachments, err = model.Query[models.Attachment]().
		With("uploader").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq(entity.Column(), id).
		Scope(models.LiveAttachments).
		OrderByDesc("created_at").
		OrderByDesc("id").
		Get(ctx)
	if err != nil {
		return extras, err
	}

	extras.Messages = []models.Message{}
	if entity.Linkable() {
		extras.Messages, err = model.Query[models.Message]().
			With("user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq(entity.Column(), id).
			Scope(models.LiveMessages).
			When(!tenant.Partners, models.WithoutPartnerOnlyMessages).
			OrderByDesc("sent_at").
			OrderByDesc("id").
			Limit(100).
			Get(ctx)
		if err != nil {
			return extras, err
		}
		if !tenant.Partners {
			models.HideMessagePartners(extras.Messages)
		}
	}

	for kind, into := range map[string]**models.Insight{"summary": &extras.Summary, "health": &extras.Health, "qualification": &extras.Fit, "retro": &extras.Retro} {
		insight, err := model.Query[models.Insight]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("kind", kind).
			WhereEq(entity.Column(), id).
			First(ctx)
		if err == nil {
			*into = &insight
		} else if !db.IsNotFound(err) {
			return extras, err
		}
	}

	if extras.Suggestions, err = suggestionsFor(ctx, tenant, entity, id); err != nil {
		return extras, err
	}
	if extras.Links, err = Strongest(ctx, tenant, entity, id); err != nil {
		return extras, err
	}
	if extras.Score, err = actions.ScoreOf(ctx, tenant.WorkspaceID, entity, id); err != nil {
		return extras, err
	}

	extras.History, err = model.Query[models.RecordEvent]().
		With("actor", "changes").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("entity", entity).
		WhereEq("record_id", id).
		OrderByDesc("occurred_at").
		OrderByDesc("id").
		Limit(100).
		Get(ctx)
	if err != nil || tenant.Partners {
		return extras, err
	}
	extras.History = models.WithoutPartnerChanges(extras.History)

	return extras, nil
}

func suggestionsFor(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]Suggestion, error) {
	about, err := json.Marshal(map[string]string{"id": id.String(), "entity": string(entity)})
	if err != nil {
		return nil, err
	}
	keyed, err := json.Marshal(map[string]string{entity.Column(): id.String()})
	if err != nil {
		return nil, err
	}

	rows, err := model.Query[models.AgentAction]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("requester_id", tenant.UserID).
		WhereEq("status", models.ActionProposed).
		WhereRaw("((entity = ? AND record_id = ?) OR arguments @> ?::jsonb OR arguments @> ?::jsonb)", entity, id, string(about), string(keyed)).
		OrderByDesc("created_at").
		OrderByDesc("id").
		Limit(20).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	listed := make([]Suggestion, 0, len(rows))
	for _, row := range rows {
		listed = append(listed, Suggestion{ID: row.ID, Tool: row.Tool, Summary: row.Summary, Status: row.Status, Error: row.Error, CreatedAt: row.CreatedAt})
	}

	return listed, nil
}

func Strongest(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]Link, error) {
	var touching string
	switch entity {
	case models.EntityContact:
		touching = "contact_id = ?"
	case models.EntityDeal:
		touching = "deal_id = ?"
	case models.EntityCompany:
		touching = "(company_id = ? OR contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = x.workspace_id AND c.company_id = ?))"
	default:
		return []Link{}, nil
	}
	args := func() []any {
		if entity == models.EntityCompany {
			return []any{id, id}
		}
		return []any{id}
	}

	since := date.Now(ctx).AddDate(0, 0, -180)
	query := `SELECT u.id AS user_id, u.name, count(*)::bigint AS touches, max(t.at) AS last_at,
            sum(exp(-extract(epoch FROM (? - t.at)) / 86400 / 30))::float8 AS score
        FROM (
            SELECT x.user_id AS who, x.sent_at AS at FROM messages x
            WHERE x.workspace_id = ? AND x.deleted_at IS NULL AND x.user_id IS NOT NULL AND x.sent_at >= ? AND ` + touching + `
            UNION ALL
            SELECT coalesce(x.assignee_id, x.creator_id), coalesce(x.completed_at, x.due_at, x.created_at) FROM activities x
            WHERE x.workspace_id = ? AND x.deleted_at IS NULL AND x.kind IN ('call', 'meeting', 'email', 'note')
              AND coalesce(x.completed_at, x.due_at, x.created_at) BETWEEN ? AND ? AND ` + touching + `
        ) t JOIN users u ON u.id = t.who
        GROUP BY u.id, u.name ORDER BY score DESC, u.id LIMIT 3`

	now := date.Now(ctx)
	values := []any{now, tenant.WorkspaceID, since}
	values = append(values, args()...)
	values = append(values, tenant.WorkspaceID, since, now)
	values = append(values, args()...)

	links, err := db.Select[Link](ctx, query, values...)
	if err != nil {
		return nil, err
	}
	for index := range links {
		switch score := links[index].Score; {
		case score >= 3:
			links[index].Strength = "strong"
		case score >= 1:
			links[index].Strength = "steady"
		default:
			links[index].Strength = "faint"
		}
	}

	return links, nil
}

func Tags(ctx context.Context, tenant tenancy.Tenant) ([]models.Tag, error) {
	return model.Query[models.Tag]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveTags).
		OrderBy("name").
		Get(ctx)
}

func TagsByRecord(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, ids []uuid.UUID) (map[string][]models.Tag, error) {
	tagged := map[string][]models.Tag{}
	if len(ids) == 0 {
		return tagged, nil
	}

	taggings, err := model.Query[models.Tagging]().
		WithWhere("tag", func(q *model.Builder[models.Tag]) *model.Builder[models.Tag] { return q.Scope(models.LiveTags) }).
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereIn(entity.Column(), ids).
		Get(ctx)
	if err != nil {
		return nil, err
	}

	for _, tagging := range taggings {
		if tagging.Tag == nil || tagging.Tag.DeletedAt != nil {
			continue
		}
		key := linkedID(tagging.DealID, tagging.CompanyID, tagging.ContactID, tagging.PartnerID)
		tagged[key] = append(tagged[key], *tagging.Tag)
	}

	return tagged, nil
}

func Views(ctx context.Context, tenant tenancy.Tenant, entity models.Entity) ([]models.SavedView, error) {
	return model.Query[models.SavedView]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("entity", entity).
		WhereGroup(func(q *model.Builder[models.SavedView]) *model.Builder[models.SavedView] {
			return q.WhereEq("owner_id", tenant.UserID).OrWhereEq("shared", true)
		}).
		OrderBy("name").
		OrderBy("id").
		Get(ctx)
}

type AccountFilters struct {
	Q             *string    `json:"q"`
	Owner         *uuid.UUID `json:"owner"`
	Tag           *uuid.UUID `json:"tag"`
	Field         *uuid.UUID `json:"field"`
	Value         *string    `json:"value"`
	Hot           bool       `json:"hot"`
	NoDeal        bool       `json:"no_deal"`
	Page          int        `json:"page"`
	lookups.Table `json:",inline"`
}

func (f *AccountFilters) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Q, rule.Max(128)), rule.Field(&f.Value, rule.Max(128)), rule.Field(&f.Page, rule.Min(1)))
}

func ContactListing(tenant tenancy.Tenant, filters AccountFilters) *model.Builder[models.Contact] {
	return model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveContacts).
		When(filters.Q != nil, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return lookups.MatchingEveryWord[models.Contact](*filters.Q,
				"contacts.first_name", "contacts.last_name", "contacts.email", "contacts.phone", "contacts.job_title",
				"(SELECT o.name FROM companies o WHERE o.workspace_id = contacts.workspace_id AND o.id = contacts.company_id)")(q)
		}).
		When(filters.Owner != nil, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return q.WhereEq("owner_id", *filters.Owner)
		}).
		When(filters.Hot, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return q.WhereGe("score", 60)
		}).
		Scope(Narrowed[models.Contact](models.EntityContact, tenant.WorkspaceID, filters.Tag, filters.Field, filters.Value)).
		OrderBy("first_name").OrderBy("id")
}

func TaggedClause(entity models.Entity, workspaceID, tagID uuid.UUID) (string, []any) {
	return "id IN (SELECT " + entity.Column() + " FROM taggings WHERE workspace_id = ? AND tag_id = ? AND " +
		entity.Column() + " IS NOT NULL)", []any{workspaceID, tagID}
}

func FieldClause(entity models.Entity, workspaceID, fieldID uuid.UUID, value string) (string, []any) {
	return `id IN (SELECT v.` + entity.Column() + ` FROM custom_field_values v
            LEFT JOIN custom_field_options o ON o.workspace_id = v.workspace_id AND o.id = v.option_id
            WHERE v.workspace_id = ? AND v.custom_field_id = ? AND v.` + entity.Column() + ` IS NOT NULL
            AND (v.text_value ILIKE ? OR o.label ILIKE ? OR v.option_id::text = ? OR v.number_value::text = ?
                OR v.minor_value::text = ? OR v.date_value::text = ? OR v.boolean_value::text = lower(?)))`,
		[]any{workspaceID, fieldID, lookups.Containing(value), value, value, value, value, value, value}
}

func Narrowed[T any](entity models.Entity, workspaceID uuid.UUID, tag, field *uuid.UUID, value *string) func(*model.Builder[T]) *model.Builder[T] {
	return func(q *model.Builder[T]) *model.Builder[T] {
		if tag != nil {
			clause, args := TaggedClause(entity, workspaceID, *tag)
			q = q.WhereRaw(clause, args...)
		}
		if field != nil && value != nil && strings.TrimSpace(*value) != "" {
			clause, args := FieldClause(entity, workspaceID, *field, strings.TrimSpace(*value))
			q = q.WhereRaw(clause, args...)
		}

		return q
	}
}

type ListExtras struct {
	Views   []models.SavedView      `json:"views"`
	Tags    []models.Tag            `json:"tags"`
	Fields  []models.CustomField    `json:"fields"`
	RowTags map[string][]models.Tag `json:"row_tags"`
}

func LoadList(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, rowIDs []uuid.UUID) (ListExtras, error) {
	var extras ListExtras
	var err error

	if extras.Views, err = Views(ctx, tenant, entity); err != nil {
		return extras, err
	}
	if extras.Tags, err = Tags(ctx, tenant); err != nil {
		return extras, err
	}
	if extras.Fields, err = ActiveFields(ctx, tenant, entity); err != nil {
		return extras, err
	}
	extras.RowTags, err = TagsByRecord(ctx, tenant, entity, rowIDs)

	return extras, err
}

func ActiveFields(ctx context.Context, tenant tenancy.Tenant, entity models.Entity) ([]models.CustomField, error) {
	return activeFields(ctx, tenant, entity, nil)
}

func ObjectFields(ctx context.Context, tenant tenancy.Tenant, typeID uuid.UUID) ([]models.CustomField, error) {
	return activeFields(ctx, tenant, models.EntityObject, &typeID)
}

func activeFields(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, typeID *uuid.UUID) ([]models.CustomField, error) {
	query := model.Query[models.CustomField]().
		WithWhere("options", func(q *model.Builder[models.CustomFieldOption]) *model.Builder[models.CustomFieldOption] {
			return q.Scope(models.ActiveOptions).OrderBy("position").OrderBy("id")
		}).
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("entity", entity)
	if typeID != nil {
		query = query.WhereEq("object_type_id", *typeID)
	} else {
		query = query.WhereNull("object_type_id")
	}

	return query.Scope(models.ActiveFields).OrderBy("position").OrderBy("id").Get(ctx)
}

func fieldsFor(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]models.CustomField, error) {
	if entity != models.EntityObject {
		return ActiveFields(ctx, tenant, entity)
	}
	typeID, err := db.SelectOne[uuid.UUID](ctx, "SELECT object_type_id FROM objects WHERE workspace_id = ? AND id = ?", tenant.WorkspaceID, id)
	if err != nil {
		return nil, err
	}

	return ObjectFields(ctx, tenant, typeID)
}

func ShowFields(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		fields, err := model.Query[models.CustomField]().
			WithWhere("options", func(q *model.Builder[models.CustomFieldOption]) *model.Builder[models.CustomFieldOption] {
				return q.Scope(models.ActiveOptions).OrderBy("position").OrderBy("id")
			}).
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.ActiveFields).
			OrderBy("entity").
			OrderBy("position").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		tags, err := Tags(ctx, tenant)
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"fields":     fields,
			"tags":       tags,
			"kinds":      models.FieldKinds,
			"colors":     models.TagColors,
			"can_manage": tenant.Role.CanManageWorkspace(),
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Fields", props)
}

type NewField struct {
	Entity       models.Entity    `json:"entity"`
	ObjectTypeID *uuid.UUID       `json:"object_type_id"`
	Label        string           `json:"label"`
	Kind         models.FieldKind `json:"kind"`
	Options      []string         `json:"options"`
}

func (f *NewField) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Entity, rule.Required, rule.In(models.EntityDeal, models.EntityCompany, models.EntityContact, models.EntityPartner, models.EntityObject)),
		rule.Field(&f.Label, rule.Required, rule.Max(128)),
		rule.Field(&f.Kind, rule.Required, rule.In(models.FieldKinds...)),
		rule.Field(&f.Options, rule.Max(100), rule.Each(rule.Max(128))),
	)
}

type FieldChange struct {
	Label    string   `json:"label"`
	Options  []string `json:"options"`
	Position *int32   `json:"position"`
}

func (f *FieldChange) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Label, rule.Required, rule.Max(128)),
		rule.Field(&f.Options, rule.Max(100), rule.Each(rule.Max(128))),
		rule.Field(&f.Position, rule.Min(0), rule.Max(10000)),
	)
}

func CreateField(ctx context.Context, tenant tenancy.Tenant, form NewField) (models.CustomField, error) {
	options := cleanOptions(form.Options)
	if form.Kind.HasOptions() && len(options) == 0 {
		return models.CustomField{}, lookups.Invalid("options", "List at least one choice.")
	}

	var field models.CustomField
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		if form.Entity == models.EntityObject {
			if form.ObjectTypeID == nil {
				return lookups.Invalid("object_type_id", "Pick which kind of record this field is for.")
			}
			exists, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", *form.ObjectTypeID).Exists(ctx)
			if err != nil {
				return err
			}
			if !exists {
				return lookups.Invalid("object_type_id", "That kind of record is not in this workspace.")
			}
		} else {
			form.ObjectTypeID = nil
		}
		key, err := freeKey(ctx, tenant, form.Entity, form.ObjectTypeID, form.Label)
		if err != nil {
			return err
		}

		count, err := model.Query[models.CustomField]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("entity", form.Entity).
			Count(ctx)
		if err != nil {
			return err
		}

		field = models.CustomField{
			WorkspaceID: tenant.WorkspaceID,
			ObjectType:  form.ObjectTypeID,
			Entity:      form.Entity,
			Key:         key,
			Label:       strings.TrimSpace(form.Label),
			Kind:        form.Kind,
			Position:    int32(count),
		}
		if err := model.Create(ctx, &field); err != nil {
			return err
		}

		if !field.Kind.HasOptions() {
			return nil
		}

		return syncOptions(ctx, tenant, field, options)
	})

	return field, err
}

func StoreField(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewField]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := CreateField(r, tenant, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Field added.")

	return web.Back()
}

func UpdateField(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "field")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[FieldChange]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		field, err := findField(ctx, tenant, id)
		if err != nil {
			return err
		}

		options := cleanOptions(form.Options)
		if field.Kind.HasOptions() && len(options) == 0 {
			return lookups.Invalid("options", "List at least one choice.")
		}

		change := db.Values{"label": strings.TrimSpace(form.Label)}
		if form.Position != nil {
			change["position"] = *form.Position
		}
		if err := model.Update(ctx, &field, change); err != nil {
			return err
		}

		if !field.Kind.HasOptions() {
			return nil
		}

		return syncOptions(ctx, tenant, field, options)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Field saved.")

	return web.Back()
}

func DestroyField(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "field")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		field, err := findField(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &field, db.Values{"archived_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Field archived. Its values are kept.")

	return web.Back()
}

type FieldValues struct {
	Values map[string][]string `json:"values"`
}

func (f *FieldValues) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Values, rule.Max(200), rule.Each(rule.Max(100), rule.Each(rule.Max(10000)))),
	)
}

func UpdateValues(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity, id, err := recordParams(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[FieldValues]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureRecord(ctx, tenant, entity, id); err != nil {
			return err
		}

		return SaveValues(ctx, tenant, entity, id, form.Values)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Details saved.")

	return web.Back()
}

func SaveValues(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, submitted map[string][]string) error {
	fields, err := fieldsFor(ctx, tenant, entity, id)
	if err != nil {
		return err
	}
	byID := make(map[string]models.CustomField, len(fields))
	for _, field := range fields {
		byID[field.ID.String()] = field
	}

	before, err := fieldEntries(ctx, tenant, entity, id)
	if err != nil {
		return err
	}
	shown := map[string]*string{}
	for _, entry := range before {
		shown[entry.Field.ID.String()] = entry.Display
	}

	keys := make([]string, 0, len(submitted))
	for key := range submitted {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	var changes []events.Change
	for _, key := range keys {
		field, ok := byID[key]
		if !ok {
			return lookups.Invalid("values."+key, "This field is not in use.")
		}

		rows, display, err := parseValues(tenant, field, entity, id, submitted[key])
		if err != nil {
			return lookups.Invalid("values."+key, err.Error())
		}

		if _, err := db.Exec(ctx,
			"DELETE FROM custom_field_values WHERE workspace_id = ? AND custom_field_id = ? AND "+entity.Column()+" = ?",
			tenant.WorkspaceID, field.ID, id); err != nil {
			return err
		}
		if len(rows) > 0 {
			if err := model.InsertMany(ctx, rows); err != nil {
				return err
			}
		}

		if !sameText(shown[key], display) {
			changes = append(changes, events.Change{Field: "field:" + field.Key, Before: shown[key], After: display})
		}
	}

	if len(changes) == 0 {
		return nil
	}

	return events.Record(ctx, tenant.WorkspaceID, entity, id, "fields_changed", changes...)
}

type NewTag struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

func (f *NewTag) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.Color, rule.In(models.TagColors...)),
	)
}

func StoreTag(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewTag]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		_, err := ensureTag(ctx, tenant, form.Name, form.Color)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Tag added.")

	return web.Back()
}

func UpdateTag(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "tag")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewTag]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		tag, err := findTag(ctx, tenant, id)
		if err != nil {
			return err
		}

		if err := ensureTagNameFree(ctx, tenant, form.Name, &tag.ID); err != nil {
			return err
		}

		change := db.Values{"name": strings.TrimSpace(form.Name)}
		if form.Color != "" {
			change["color"] = form.Color
		}

		return model.Update(ctx, &tag, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Tag saved.")

	return web.Back()
}

func DestroyTag(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "tag")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		tag, err := findTag(ctx, tenant, id)
		if err != nil {
			return err
		}

		if _, err := db.Exec(ctx, "DELETE FROM taggings WHERE workspace_id = ? AND tag_id = ?", tenant.WorkspaceID, tag.ID); err != nil {
			return err
		}

		return model.Update(ctx, &tag, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Tag deleted.")

	return web.Back()
}

type RecordTags struct {
	TagIDs []uuid.UUID `json:"tag_ids"`
	NewTag *string     `json:"new_tag"`
}

func (f *RecordTags) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.TagIDs, rule.Max(50), rule.Each(rule.Distinct)),
		rule.Field(&f.NewTag, rule.Max(64)),
	)
}

func UpdateTags(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity, id, err := recordParams(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[RecordTags]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureRecord(ctx, tenant, entity, id); err != nil {
			return err
		}

		wanted := slices.Clone(form.TagIDs)
		if form.NewTag != nil && strings.TrimSpace(*form.NewTag) != "" {
			tag, err := ensureTag(ctx, tenant, *form.NewTag, "")
			if err != nil {
				return err
			}
			if !slices.Contains(wanted, tag.ID) {
				wanted = append(wanted, tag.ID)
			}
		}

		return SetTags(ctx, tenant, entity, id, wanted)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func SetTags(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, wanted []uuid.UUID) error {
	current, err := recordTags(ctx, tenant, entity, id)
	if err != nil {
		return err
	}

	live, err := Tags(ctx, tenant)
	if err != nil {
		return err
	}
	names := make(map[uuid.UUID]string, len(live))
	for _, tag := range live {
		names[tag.ID] = tag.Name
	}
	for _, tagID := range wanted {
		if _, ok := names[tagID]; !ok {
			return lookups.Invalid("tag_ids", "Pick tags in this workspace.")
		}
	}

	have := make([]uuid.UUID, 0, len(current))
	for _, tag := range current {
		have = append(have, tag.ID)
	}

	for _, tagID := range have {
		if slices.Contains(wanted, tagID) {
			continue
		}
		if _, err := db.Exec(ctx,
			"DELETE FROM taggings WHERE workspace_id = ? AND tag_id = ? AND "+entity.Column()+" = ?",
			tenant.WorkspaceID, tagID, id); err != nil {
			return err
		}
	}

	for _, tagID := range wanted {
		if slices.Contains(have, tagID) {
			continue
		}
		link := models.LinkTo(entity, id)
		tagging := models.Tagging{
			WorkspaceID: tenant.WorkspaceID,
			TagID:       tagID,
			DealID:      link.DealID,
			CompanyID:   link.CompanyID,
			ContactID:   link.ContactID,
			PartnerID:   link.PartnerID,
			ObjectID:    link.ObjectID,
		}
		if err := model.Create(ctx, &tagging); err != nil {
			return err
		}
	}

	before, after := tagNames(have, names), tagNames(wanted, names)
	if sameText(before, after) {
		return nil
	}

	return events.Record(ctx, tenant.WorkspaceID, entity, id, "tags_changed", events.Change{Field: "tags", Before: before, After: after})
}

type NewAttachment struct {
	File  *web.Upload `json:"file"`
	Label *string     `json:"label"`
}

func (f *NewAttachment) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.File, rule.Required, rule.File, rule.Max(25*1024)),
		rule.Field(&f.Label, rule.Max(64)),
	)
}

func StoreAttachment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity, id, err := recordParams(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewAttachment]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureRecord(ctx, tenant, entity, id); err != nil {
			return err
		}

		path, err := form.File.Store(ctx, storage.From(ctx), "attachments/"+tenant.WorkspaceID.String())
		if err != nil {
			return err
		}

		link := models.LinkTo(entity, id)
		var label *string
		if form.Label != nil {
			if trimmed := strings.TrimSpace(*form.Label); trimmed != "" {
				label = &trimmed
			}
		}
		attachment := models.Attachment{
			WorkspaceID: tenant.WorkspaceID,
			DealID:      link.DealID,
			CompanyID:   link.CompanyID,
			ContactID:   link.ContactID,
			PartnerID:   link.PartnerID,
			ObjectID:    link.ObjectID,
			FileName:    clipName(form.File.Name),
			Label:       label,
			ContentType: form.File.ContentType(),
			SizeBytes:   form.File.Size,
			Path:        path,
			UploaderID:  tenant.UserID,
		}
		if err := model.Create(ctx, &attachment); err != nil {
			return err
		}

		return events.Record(ctx, tenant.WorkspaceID, entity, id, "attachment_added",
			events.Change{Field: "attachment", After: &attachment.FileName})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "File attached.")

	return web.Back()
}

func ShowAttachment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "attachment")
	if err != nil {
		return web.Fail(err)
	}

	attachment, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Attachment, error) {
		return findAttachment(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.DiskDownload(storage.From(r), attachment.Path, attachment.FileName)
}

func DestroyAttachment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "attachment")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		attachment, err := findAttachment(ctx, tenant, id)
		if err != nil {
			return err
		}

		if err := model.Update(ctx, &attachment, db.Values{"deleted_at": date.Now(ctx)}); err != nil {
			return err
		}

		entity, recordID := attachment.Parent()

		return events.Record(ctx, tenant.WorkspaceID, entity, recordID, "attachment_removed",
			events.Change{Field: "attachment", Before: &attachment.FileName})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "File removed.")

	return web.Back()
}

type SearchQuery struct {
	Q     string `json:"q"`
	Limit int    `json:"limit"`
}

func (f *SearchQuery) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Limit, rule.Min(1), rule.Max(50)),
	)
}

type Hit struct {
	Entity   string     `json:"entity"`
	ID       uuid.UUID  `json:"id"`
	Title    string     `json:"title"`
	Subtitle *string    `json:"subtitle"`
	URL      string     `json:"url"`
	Score    float64    `json:"score"`
	Match    string     `json:"match"`
	Parent   *uuid.UUID `json:"-" db:"parent"`
	ParentOf *string    `json:"-" db:"parent_of"`
}

const meaningHits = 10

func Search(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	query := SearchQuery{Limit: 20}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}

	hits, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]Hit, error) {
		return Find(ctx, tenant, query.Q, query.Limit)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"results": hits})
}

func Find(ctx context.Context, tenant tenancy.Tenant, text string, limit int) ([]Hit, error) {
	text = strings.TrimSpace(text)
	if len([]rune(text)) < 2 {
		return []Hit{}, nil
	}
	pattern := lookups.Containing(text)

	hits, err := db.Select[Hit](ctx, `SELECT * FROM (
            SELECT 'company' AS entity, id, name AS title, city AS subtitle,
                word_similarity(?, name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')) AS score
            FROM companies WHERE workspace_id = ? AND deleted_at IS NULL
                AND (name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')) ILIKE ?
            UNION ALL
            SELECT 'contact', id, first_name || coalesce(' ' || last_name, ''), coalesce(email, phone, job_title),
                word_similarity(?, first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '') || ' ' || coalesce(phone, ''))
            FROM contacts WHERE workspace_id = ? AND deleted_at IS NULL
                AND (first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '') || ' ' || coalesce(phone, '')) ILIKE ?
            UNION ALL
            SELECT 'deal', id, title,
                initcap(status) || coalesce(', ' || (SELECT o.name FROM companies o WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id), ''),
                word_similarity(?, title)
            FROM deals WHERE workspace_id = ? AND deleted_at IS NULL AND title ILIKE ?
            UNION ALL
            SELECT 'partner', id, name, status, word_similarity(?, name)
            FROM partners WHERE workspace_id = ? AND ? AND deleted_at IS NULL AND name ILIKE ?
            UNION ALL
            SELECT 'product', id, name, code, word_similarity(?, name || ' ' || code)
            FROM products WHERE workspace_id = ? AND archived_at IS NULL AND (name || ' ' || code) ILIKE ?
            UNION ALL
            SELECT 'activity', id, subject, kind, word_similarity(?, subject)
            FROM activities WHERE workspace_id = ? AND deleted_at IS NULL AND subject ILIKE ?
            UNION ALL
            SELECT 'object', o.id, o.name, t.singular, word_similarity(?, o.name)
            FROM objects o JOIN object_types t ON t.workspace_id = o.workspace_id AND t.id = o.object_type_id AND t.archived_at IS NULL
            WHERE o.workspace_id = ? AND o.deleted_at IS NULL AND o.name ILIKE ?
        ) found ORDER BY score DESC, title, id LIMIT ?`,
		text, tenant.WorkspaceID, pattern,
		text, tenant.WorkspaceID, pattern,
		text, tenant.WorkspaceID, pattern,
		text, tenant.WorkspaceID, tenant.Partners, pattern,
		text, tenant.WorkspaceID, pattern,
		text, tenant.WorkspaceID, pattern,
		text, tenant.WorkspaceID, pattern,
		limit)
	if err != nil {
		return nil, err
	}

	for index := range hits {
		hits[index].Match = "words"
	}

	meaning, err := byMeaning(ctx, tenant, text, hits)
	if err != nil {
		return nil, err
	}
	hits = append(hits, meaning...)

	for index := range hits {
		hits[index].URL = hitURL(tenant, hits[index])
	}

	return hits, nil
}

func byMeaning(ctx context.Context, tenant tenancy.Tenant, text string, found []Hit) ([]Hit, error) {
	if ai.Ready(ctx, tenant.WorkspaceID) != nil {
		return nil, nil
	}
	indexed, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM embeddings WHERE workspace_id = ? AND model = ?)", tenant.WorkspaceID, ai.EmbeddingModel)
	if err != nil || !indexed {
		return nil, err
	}

	var requester *uuid.UUID
	if tenant.UserID != (uuid.UUID{}) {
		requester = &tenant.UserID
	}
	vector, err := ai.EmbedQuery(ctx, tenant.WorkspaceID, requester, text)
	if err != nil {
		slog.WarnContext(ctx, "search by meaning is unavailable", "error", err)
		return nil, nil
	}

	seen := map[string]bool{}
	for _, hit := range found {
		seen[hit.Entity+hit.ID.String()] = true
	}

	literal := ai.VectorLiteral(vector)
	candidates, err := db.Select[Hit](ctx, `SELECT e.entity, e.record_id AS id,
            coalesce(o.name, c.first_name || coalesce(' ' || c.last_name, ''), d.title, p.name, a.subject, coalesce(m.subject, m.snippet, 'Message')) AS title,
            coalesce(o.city, c.job_title, d.status, p.status, a.kind, m.from_name, m.from_address) AS subtitle,
            1 - (e.embedding <=> ?::halfvec) AS score,
            coalesce(m.deal_id, m.contact_id, m.company_id, m.partner_id, a.deal_id, a.contact_id, a.company_id, a.partner_id) AS parent,
            CASE WHEN coalesce(m.deal_id, a.deal_id) IS NOT NULL THEN 'deal'
                 WHEN coalesce(m.contact_id, a.contact_id) IS NOT NULL THEN 'contact'
                 WHEN coalesce(m.company_id, a.company_id) IS NOT NULL THEN 'company'
                 WHEN coalesce(m.partner_id, a.partner_id) IS NOT NULL THEN 'partner' END AS parent_of
        FROM embeddings e
        LEFT JOIN companies o ON e.entity = 'company' AND o.workspace_id = e.workspace_id AND o.id = e.record_id AND o.deleted_at IS NULL
        LEFT JOIN contacts c ON e.entity = 'contact' AND c.workspace_id = e.workspace_id AND c.id = e.record_id AND c.deleted_at IS NULL
        LEFT JOIN deals d ON e.entity = 'deal' AND d.workspace_id = e.workspace_id AND d.id = e.record_id AND d.deleted_at IS NULL
        LEFT JOIN partners p ON e.entity = 'partner' AND p.workspace_id = e.workspace_id AND p.id = e.record_id AND p.deleted_at IS NULL
        LEFT JOIN activities a ON e.entity = 'activity' AND a.workspace_id = e.workspace_id AND a.id = e.record_id AND a.deleted_at IS NULL
        LEFT JOIN messages m ON e.entity = 'message' AND m.workspace_id = e.workspace_id AND m.id = e.record_id AND m.deleted_at IS NULL
        WHERE e.workspace_id = ? AND e.model = ?
          AND coalesce(o.id, c.id, d.id, p.id, a.id, m.id) IS NOT NULL
        ORDER BY e.embedding <=> ?::halfvec, e.id
        LIMIT ?`, literal, tenant.WorkspaceID, ai.EmbeddingModel, literal, meaningHits+len(found))
	if err != nil {
		return nil, err
	}

	hits := make([]Hit, 0, meaningHits)
	for _, hit := range candidates {
		if seen[hit.Entity+hit.ID.String()] || len(hits) == meaningHits {
			continue
		}
		if !tenant.Offers(models.Entity(hit.Entity)) || hit.ParentOf != nil && !tenant.Offers(models.Entity(*hit.ParentOf)) {
			continue
		}
		hit.Match = "meaning"
		hits = append(hits, hit)
	}

	return hits, nil
}

type DuplicateQuery struct {
	Entity *models.Entity `json:"entity"`
}

func (f *DuplicateQuery) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Entity, rule.In(models.EntityContact, models.EntityCompany, models.EntityPartner)),
	)
}

type Pair struct {
	SurvivorID    uuid.UUID `json:"survivor_id"`
	SurvivorName  string    `json:"survivor_name"`
	SurvivorHint  *string   `json:"survivor_hint"`
	DuplicateID   uuid.UUID `json:"duplicate_id"`
	DuplicateName string    `json:"duplicate_name"`
	DuplicateHint *string   `json:"duplicate_hint"`
	Reason        string    `json:"reason"`
	Score         float64   `json:"score"`
}

func ShowDuplicates(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	query := DuplicateQuery{}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}
	entity := models.EntityContact
	if query.Entity != nil {
		entity = *query.Entity
	}

	pairs, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]Pair, error) {
		return Duplicates(ctx, tenant, entity)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("records/Duplicates", inertia.Props{"entity": entity, "pairs": pairs})
}

func Duplicates(ctx context.Context, tenant tenancy.Tenant, entity models.Entity) ([]Pair, error) {
	switch entity {
	case models.EntityContact:
		return db.Select[Pair](ctx, `SELECT a.id AS survivor_id, a.first_name || coalesce(' ' || a.last_name, '') AS survivor_name,
                coalesce(a.email, a.phone) AS survivor_hint,
                b.id AS duplicate_id, b.first_name || coalesce(' ' || b.last_name, '') AS duplicate_name,
                coalesce(b.email, b.phone) AS duplicate_hint,
                CASE WHEN lower(a.email) = lower(b.email) THEN 'Same email'
                     WHEN a.phone = b.phone THEN 'Same phone'
                     ELSE 'Similar name' END AS reason,
                CASE WHEN lower(a.email) = lower(b.email) OR a.phone = b.phone THEN 1
                     ELSE similarity(a.first_name || ' ' || coalesce(a.last_name, ''), b.first_name || ' ' || coalesce(b.last_name, '')) END AS score
            FROM contacts a JOIN contacts b ON b.workspace_id = a.workspace_id AND b.id > a.id
            WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND b.deleted_at IS NULL
              AND (lower(a.email) = lower(b.email) OR a.phone = b.phone
                   OR ((a.first_name || ' ' || coalesce(a.last_name, '')) % (b.first_name || ' ' || coalesce(b.last_name, ''))
                       AND similarity(a.first_name || ' ' || coalesce(a.last_name, ''), b.first_name || ' ' || coalesce(b.last_name, '')) >= 0.6
                       AND a.company_id IS NOT DISTINCT FROM b.company_id))
            ORDER BY score DESC, a.id, b.id LIMIT 200`, tenant.WorkspaceID)
	case models.EntityCompany:
		return db.Select[Pair](ctx, `SELECT a.id AS survivor_id, a.name AS survivor_name, coalesce(a.website, a.city) AS survivor_hint,
                b.id AS duplicate_id, b.name AS duplicate_name, coalesce(b.website, b.city) AS duplicate_hint,
                CASE WHEN `+siteHost("a")+` = `+siteHost("b")+` THEN 'Same website' ELSE 'Similar name' END AS reason,
                CASE WHEN `+siteHost("a")+` = `+siteHost("b")+` THEN 1 ELSE similarity(a.name, b.name) END AS score
            FROM companies a JOIN companies b ON b.workspace_id = a.workspace_id AND b.id > a.id
            WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND b.deleted_at IS NULL
              AND ((a.website IS NOT NULL AND `+siteHost("a")+` = `+siteHost("b")+`)
                   OR (a.name % b.name AND similarity(a.name, b.name) >= 0.6))
            ORDER BY score DESC, a.id, b.id LIMIT 200`, tenant.WorkspaceID)
	default:
		return db.Select[Pair](ctx, `SELECT a.id AS survivor_id, a.name AS survivor_name, a.email AS survivor_hint,
                b.id AS duplicate_id, b.name AS duplicate_name, b.email AS duplicate_hint,
                CASE WHEN lower(a.email) = lower(b.email) THEN 'Same email' ELSE 'Similar name' END AS reason,
                CASE WHEN lower(a.email) = lower(b.email) THEN 1 ELSE similarity(a.name, b.name) END AS score
            FROM partners a JOIN partners b ON b.workspace_id = a.workspace_id AND b.id > a.id
            WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND b.deleted_at IS NULL
              AND (lower(a.email) = lower(b.email) OR (a.name % b.name AND similarity(a.name, b.name) >= 0.6))
            ORDER BY score DESC, a.id, b.id LIMIT 200`, tenant.WorkspaceID)
	}
}

type Merge struct {
	Entity      models.Entity `json:"entity"`
	SurvivorID  uuid.UUID     `json:"survivor_id"`
	DuplicateID uuid.UUID     `json:"duplicate_id"`
}

func (f *Merge) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Entity, rule.Required, rule.In(models.EntityContact, models.EntityCompany, models.EntityPartner)),
		rule.Field(&f.SurvivorID, rule.Required),
		rule.Field(&f.DuplicateID, rule.Required, rule.Different(&f.SurvivorID)),
	)
}

func StoreMerge(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Merge]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		return actions.Merge(ctx, tenant.WorkspaceID, form.Entity, form.SurvivorID, form.DuplicateID)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Records merged.")

	return web.Back()
}

type NewView struct {
	Entity models.Entity `json:"entity"`
	Name   string        `json:"name"`
	Query  string        `json:"query"`
	Shared bool          `json:"shared"`
}

func (f *NewView) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Entity, rule.Required, rule.In(models.EntityDeal, models.EntityCompany, models.EntityContact, models.EntityPartner, models.EntityActivity)),
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.Query, rule.Max(2048)),
	)
}

func StoreView(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewView]()
	if err != nil {
		return web.Fail(err)
	}

	query, err := url.ParseQuery(strings.TrimPrefix(form.Query, "?"))
	if err != nil {
		return web.Fail(lookups.Invalid("query", "This view's filters could not be read."))
	}
	query.Del("page")

	err = tenant.Scope(r, func(ctx context.Context) error {
		view := models.SavedView{
			WorkspaceID: tenant.WorkspaceID,
			OwnerID:     tenant.UserID,
			Entity:      form.Entity,
			Name:        strings.TrimSpace(form.Name),
			Query:       query.Encode(),
			Shared:      form.Shared,
		}

		return model.Create(ctx, &view)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "View saved.")

	return web.Back()
}

func DestroyView(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "view")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		view, err := model.Query[models.SavedView]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			First(ctx)
		if err != nil {
			return err
		}
		if view.OwnerID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return &web.Error{Status: http.StatusForbidden}
		}

		return model.Delete(ctx, &view)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "View removed.")

	return web.Back()
}

type BulkAction string

const (
	BulkOwner  BulkAction = "owner"
	BulkStage  BulkAction = "stage"
	BulkTag    BulkAction = "tag"
	BulkUntag  BulkAction = "untag"
	BulkDelete BulkAction = "delete"
)

type Bulk struct {
	Entity  models.Entity `json:"entity"`
	IDs     []uuid.UUID   `json:"ids"`
	Action  BulkAction    `json:"action"`
	OwnerID *uuid.UUID    `json:"owner_id"`
	StageID *uuid.UUID    `json:"stage_id"`
	TagID   *uuid.UUID    `json:"tag_id"`
}

func (f *Bulk) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Entity, rule.Required, rule.In(models.EntityDeal, models.EntityCompany, models.EntityContact, models.EntityPartner)),
		rule.Field(&f.IDs, rule.Required, rule.Max(500), rule.Each(rule.Distinct)),
		rule.Field(&f.Action, rule.Required, rule.In(BulkOwner, BulkStage, BulkTag, BulkUntag, BulkDelete)),
		rule.Field(&f.OwnerID, rule.When(f.Action == BulkOwner, rule.Required)),
		rule.Field(&f.StageID, rule.When(f.Action == BulkStage, rule.Required)),
		rule.Field(&f.TagID, rule.When(f.Action == BulkTag || f.Action == BulkUntag, rule.Required)),
	)
}

func StoreBulk(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Bulk]()
	if err != nil {
		return web.Fail(err)
	}
	if form.Action == BulkStage && form.Entity != models.EntityDeal {
		return web.Fail(lookups.Invalid("action", "Only deals move between stages."))
	}

	outcome, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (actions.BulkOutcome, error) {
		switch form.Action {
		case BulkOwner:
			if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
				return actions.BulkOutcome{}, err
			}
		case BulkTag, BulkUntag:
			if _, err := findTag(ctx, tenant, *form.TagID); err != nil {
				return actions.BulkOutcome{}, lookups.Invalid("tag_id", "Pick a tag in this workspace.")
			}
		}

		return applyBulk(ctx, tenant, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	message := fmt.Sprintf("Updated %d.", outcome.Done)
	if outcome.Skipped > 0 {
		message += fmt.Sprintf(" Skipped %d: %s", outcome.Skipped, outcome.Reason)
	}
	inertia.Flash(r, "toast", message)

	return web.Back()
}

func applyBulk(ctx context.Context, tenant tenancy.Tenant, form Bulk) (actions.BulkOutcome, error) {
	switch form.Action {
	case BulkOwner:
		return actions.BulkReassign(ctx, tenant.WorkspaceID, form.Entity, form.IDs, *form.OwnerID)
	case BulkStage:
		return actions.BulkMove(ctx, tenant.WorkspaceID, form.IDs, *form.StageID, tenant.UserID)
	case BulkDelete:
		return actions.BulkDelete(ctx, tenant.WorkspaceID, form.Entity, form.IDs)
	}

	var outcome actions.BulkOutcome
	for _, id := range form.IDs {
		if err := ensureRecord(ctx, tenant, form.Entity, id); err != nil {
			outcome.Skip("some were not found")
			continue
		}
		tags, err := recordTags(ctx, tenant, form.Entity, id)
		if err != nil {
			return outcome, err
		}
		wanted := make([]uuid.UUID, 0, len(tags)+1)
		for _, tag := range tags {
			if tag.ID != *form.TagID {
				wanted = append(wanted, tag.ID)
			}
		}
		if form.Action == BulkTag {
			wanted = append(wanted, *form.TagID)
		}
		if err := SetTags(ctx, tenant, form.Entity, id, wanted); err != nil {
			return outcome, err
		}
		outcome.Done++
	}

	return outcome, nil
}

func recordParams(r *web.Request) (models.Entity, uuid.UUID, error) {
	entity := models.Entity(r.PathValue("entity"))
	tenant, err := tenancy.Current(r)
	if err != nil {
		return entity, uuid.UUID{}, err
	}
	if !entity.Attachable() || !tenant.Offers(entity) {
		return entity, uuid.UUID{}, &web.Error{Status: http.StatusNotFound}
	}

	id, err := lookups.RouteID(r, "record")

	return entity, id, err
}

func ensureRecord(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) error {
	if !entity.Attachable() {
		return &web.Error{Status: http.StatusNotFound}
	}

	found, err := db.SelectOne[bool](ctx,
		"SELECT EXISTS (SELECT 1 FROM "+entity.Table()+" WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL)",
		tenant.WorkspaceID, id)
	if err != nil {
		return err
	}
	if !found {
		return &web.Error{Status: http.StatusNotFound}
	}

	return nil
}

func fieldEntries(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]FieldEntry, error) {
	fields, err := fieldsFor(ctx, tenant, entity, id)
	if err != nil || len(fields) == 0 {
		return []FieldEntry{}, err
	}

	values, err := model.Query[models.CustomFieldValue]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq(entity.Column(), id).
		OrderBy("created_at").
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	entries := make([]FieldEntry, 0, len(fields))
	for _, field := range fields {
		entry := FieldEntry{Field: field, Values: []string{}}
		var shown []string
		for _, value := range values {
			if value.CustomFieldID != field.ID {
				continue
			}
			raw, display := describe(field, value, tenant.Currency)
			entry.Values = append(entry.Values, raw)
			shown = append(shown, display)
		}
		if len(shown) > 0 {
			joined := strings.Join(shown, ", ")
			entry.Display = &joined
		}
		entries = append(entries, entry)
	}

	return entries, nil
}

func describe(field models.CustomField, value models.CustomFieldValue, currency string) (string, string) {
	switch {
	case value.OptionID != nil:
		for _, option := range field.Options {
			if option.ID == *value.OptionID {
				return option.ID.String(), option.Label
			}
		}
		return value.OptionID.String(), "-"
	case value.MinorValue != nil:
		return money.Major(*value.MinorValue, currency), money.Display(*value.MinorValue, currency)
	case value.NumberValue != nil:
		text := value.NumberValue.String()
		return text, text
	case value.DateValue != nil:
		text := value.DateValue.String()
		return text, text
	case value.BooleanValue != nil:
		if *value.BooleanValue {
			return "true", "Yes"
		}
		return "false", "No"
	case value.TextValue != nil:
		return *value.TextValue, *value.TextValue
	}

	return "", ""
}

var phonePattern = regexp.MustCompile(`^\+?[0-9 ()-]{6,20}$`)

func CheckValue(tenant tenancy.Tenant, field models.CustomField, submitted []string) error {
	_, _, err := parseValues(tenant, field, field.Entity, uuid.UUID{}, submitted)

	return err
}

func parseValues(tenant tenancy.Tenant, field models.CustomField, entity models.Entity, id uuid.UUID, submitted []string) ([]models.CustomFieldValue, *string, error) {
	cleaned := make([]string, 0, len(submitted))
	for _, value := range submitted {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			cleaned = append(cleaned, trimmed)
		}
	}
	if len(cleaned) == 0 {
		return nil, nil, nil
	}
	if field.Kind != models.FieldMultiChoice && len(cleaned) > 1 {
		return nil, nil, fmt.Errorf("This field takes one value.")
	}

	link := models.LinkTo(entity, id)
	base := models.CustomFieldValue{
		WorkspaceID:   tenant.WorkspaceID,
		CustomFieldID: field.ID,
		DealID:        link.DealID,
		CompanyID:     link.CompanyID,
		ContactID:     link.ContactID,
		PartnerID:     link.PartnerID,
		ObjectID:      link.ObjectID,
	}

	rows := make([]models.CustomFieldValue, 0, len(cleaned))
	shown := make([]string, 0, len(cleaned))
	for _, raw := range cleaned {
		row := base
		display := raw

		switch field.Kind {
		case models.FieldText, models.FieldLongText:
			limit := 1024
			if field.Kind == models.FieldLongText {
				limit = 10000
			}
			if len([]rune(raw)) > limit {
				return nil, nil, fmt.Errorf("Keep this under %d characters.", limit)
			}
			row.TextValue = &raw
		case models.FieldURL:
			parsed, err := url.Parse(raw)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || len(raw) > 1024 {
				return nil, nil, fmt.Errorf("Enter a full web address starting with https://.")
			}
			row.TextValue = &raw
		case models.FieldEmail:
			address, err := mail.ParseAddress(raw)
			if err != nil || address.Address != raw || len(raw) > 256 {
				return nil, nil, fmt.Errorf("Enter a valid email address.")
			}
			row.TextValue = &raw
		case models.FieldPhone:
			if !phonePattern.MatchString(raw) {
				return nil, nil, fmt.Errorf("Enter a valid phone number.")
			}
			row.TextValue = &raw
		case models.FieldNumber:
			number, err := numeric.Parse(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("Enter a number.")
			}
			row.NumberValue = &number
			display = number.String()
		case models.FieldMoney:
			number, err := numeric.Parse(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("Enter an amount.")
			}
			amount, ok := money.FromDecimal(number, tenant.Currency)
			if !ok || amount.Minor < 0 {
				return nil, nil, fmt.Errorf("Enter a positive amount with at most two decimal places.")
			}
			row.MinorValue = &amount.Minor
			display = money.Display(amount.Minor, tenant.Currency)
		case models.FieldDate:
			day, err := date.Parse(raw)
			if err != nil {
				return nil, nil, fmt.Errorf("Enter a date as YYYY-MM-DD.")
			}
			row.DateValue = &day
			display = day.String()
		case models.FieldBoolean:
			yes := raw == "true" || raw == "1" || strings.EqualFold(raw, "yes")
			if !yes && raw != "false" && raw != "0" && !strings.EqualFold(raw, "no") {
				return nil, nil, fmt.Errorf("Choose yes or no.")
			}
			row.BooleanValue = &yes
			display = "No"
			if yes {
				display = "Yes"
			}
		case models.FieldChoice, models.FieldMultiChoice:
			option, ok := findOption(field, raw)
			if !ok {
				return nil, nil, fmt.Errorf("Pick one of the listed choices.")
			}
			if slices.ContainsFunc(rows, func(existing models.CustomFieldValue) bool {
				return existing.OptionID != nil && *existing.OptionID == option.ID
			}) {
				continue
			}
			row.OptionID = &option.ID
			display = option.Label
		}

		rows = append(rows, row)
		shown = append(shown, display)
	}

	joined := strings.Join(shown, ", ")

	return rows, &joined, nil
}

func findOption(field models.CustomField, raw string) (models.CustomFieldOption, bool) {
	for _, option := range field.Options {
		if option.ID.String() == raw || strings.EqualFold(option.Label, raw) {
			return option, true
		}
	}

	return models.CustomFieldOption{}, false
}

func syncOptions(ctx context.Context, tenant tenancy.Tenant, field models.CustomField, labels []string) error {
	existing, err := model.Query[models.CustomFieldOption]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("custom_field_id", field.ID).
		Get(ctx)
	if err != nil {
		return err
	}

	for _, option := range existing {
		position := slices.IndexFunc(labels, func(label string) bool { return strings.EqualFold(label, option.Label) })
		if position < 0 {
			if option.ArchivedAt == nil {
				if err := model.Update(ctx, &option, db.Values{"archived_at": date.Now(ctx)}); err != nil {
					return err
				}
			}
			continue
		}
		if err := model.Update(ctx, &option, db.Values{"archived_at": nil, "position": int32(position), "label": labels[position]}); err != nil {
			return err
		}
	}

	for position, label := range labels {
		known := slices.ContainsFunc(existing, func(option models.CustomFieldOption) bool { return strings.EqualFold(option.Label, label) })
		if known {
			continue
		}
		option := models.CustomFieldOption{
			WorkspaceID:   tenant.WorkspaceID,
			CustomFieldID: field.ID,
			Label:         label,
			Position:      int32(position),
		}
		if err := model.Create(ctx, &option); err != nil {
			return err
		}
	}

	return nil
}

func cleanOptions(options []string) []string {
	cleaned := make([]string, 0, len(options))
	for _, option := range options {
		for line := range strings.SplitSeq(option, "\n") {
			label := strings.TrimSpace(line)
			if label == "" || slices.ContainsFunc(cleaned, func(seen string) bool { return strings.EqualFold(seen, label) }) {
				continue
			}
			cleaned = append(cleaned, label)
		}
	}

	return cleaned
}

var keyCleaner = regexp.MustCompile(`[^a-z0-9]+`)

func freeKey(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, typeID *uuid.UUID, label string) (string, error) {
	base := strings.Trim(keyCleaner.ReplaceAllString(strings.ToLower(label), "_"), "_")
	if base == "" {
		base = "field"
	}
	if len(base) > 56 {
		base = base[:56]
	}

	for attempt := 1; ; attempt++ {
		key := base
		if attempt > 1 {
			key = fmt.Sprintf("%s_%d", base, attempt)
		}
		query := model.Query[models.CustomField]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("entity", entity).
			WhereEq("key", key)
		if typeID != nil {
			query = query.WhereEq("object_type_id", *typeID)
		} else {
			query = query.WhereNull("object_type_id")
		}
		taken, err := query.Exists(ctx)
		if err != nil {
			return "", err
		}
		if !taken {
			return key, nil
		}
	}
}

func findField(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.CustomField, error) {
	return model.Query[models.CustomField]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.ActiveFields).
		First(ctx)
}

func findTag(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Tag, error) {
	return model.Query[models.Tag]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveTags).
		First(ctx)
}

func EnsureTag(ctx context.Context, tenant tenancy.Tenant, name string) (models.Tag, error) {
	return ensureTag(ctx, tenant, name, "")
}

func ensureTag(ctx context.Context, tenant tenancy.Tenant, name, color string) (models.Tag, error) {
	name = strings.TrimSpace(name)

	existing, err := model.Query[models.Tag]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereRaw("lower(name) = lower(?)", name).
		Scope(models.LiveTags).
		First(ctx)
	if err == nil {
		return existing, nil
	}
	if !db.IsNotFound(err) {
		return existing, err
	}

	tag := models.Tag{WorkspaceID: tenant.WorkspaceID, Name: name, Color: color}

	return tag, model.Create(ctx, &tag)
}

func ensureTagNameFree(ctx context.Context, tenant tenancy.Tenant, name string, except *uuid.UUID) error {
	taken, err := model.Query[models.Tag]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereRaw("lower(name) = lower(?)", strings.TrimSpace(name)).
		When(except != nil, func(q *model.Builder[models.Tag]) *model.Builder[models.Tag] {
			return q.WhereNe("id", *except)
		}).
		Scope(models.LiveTags).
		Exists(ctx)
	if err != nil {
		return err
	}
	if taken {
		return lookups.Invalid("name", "Another tag already has this name.")
	}

	return nil
}

func recordTags(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID) ([]models.Tag, error) {
	tagged, err := TagsByRecord(ctx, tenant, entity, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}

	tags := tagged[id.String()]
	if tags == nil {
		tags = []models.Tag{}
	}
	slices.SortFunc(tags, func(a, b models.Tag) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })

	return tags, nil
}

func findAttachment(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Attachment, error) {
	attachment, err := model.Query[models.Attachment]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveAttachments).
		First(ctx)
	if err != nil {
		return attachment, err
	}

	entity, recordID := attachment.Parent()
	if !tenant.Offers(entity) {
		return attachment, &web.Error{Status: http.StatusNotFound}
	}

	return attachment, ensureRecord(ctx, tenant, entity, recordID)
}

func linkedID(ids ...*uuid.UUID) string {
	for _, id := range ids {
		if id != nil {
			return id.String()
		}
	}

	return ""
}

func tagNames(ids []uuid.UUID, names map[uuid.UUID]string) *string {
	if len(ids) == 0 {
		return nil
	}

	labels := make([]string, 0, len(ids))
	for _, id := range ids {
		labels = append(labels, names[id])
	}
	slices.Sort(labels)
	joined := strings.Join(labels, ", ")

	return &joined
}

func hitURL(tenant tenancy.Tenant, hit Hit) string {
	switch hit.Entity {
	case "message", "activity":
		if hit.Parent != nil && hit.ParentOf != nil {
			return tenant.Path("/" + models.Entity(*hit.ParentOf).Path() + "/" + hit.Parent.String())
		}
		if hit.Entity == "message" {
			return tenant.Path("/inbox?q=" + url.QueryEscape(hit.Title))
		}
	}

	switch hit.Entity {
	case "product":
		return tenant.Path("/products?q=" + url.QueryEscape(hit.Title))
	case "activity":
		return tenant.Path("/tasks?q=" + url.QueryEscape(hit.Title))
	}

	return tenant.Path("/" + models.Entity(hit.Entity).Path() + "/" + hit.ID.String())
}

func siteHost(alias string) string {
	return `lower(regexp_replace(regexp_replace(coalesce(` + alias + `.website, ''), '^https?://(www\.)?', ''), '/.*$', ''))`
}

func clipName(name string) string {
	runes := []rune(name)
	if len(runes) > 256 {
		return string(runes[:256])
	}

	return name
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

func ShowTrash(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	manager := tenant.Role.CanManageWorkspace()
	var deleter *uuid.UUID
	if !manager {
		deleter = &tenant.UserID
	}

	trashed, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]actions.Trashed, error) {
		return actions.Trash(ctx, tenant.WorkspaceID, deleter)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Deleted", inertia.Props{"trashed": trashed, "everyone": manager})
}

func Restore(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	entity := models.Entity(r.PathValue("entity"))
	if !tenant.Offers(entity) {
		return web.Abort(http.StatusNotFound)
	}
	id, err := lookups.RouteID(r, "record")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		return actions.Restore(ctx, tenant.WorkspaceID, entity, id, tenant.UserID, tenant.Role.CanManageWorkspace())
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Restored.")

	return web.Back()
}
