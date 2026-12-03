package activities

import (
	"context"
	"errors"
	"regexp"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/models"
	"app/tenancy"
	"app/transfer"
)

type Whose string

const (
	WhoseMine     Whose = "mine"
	WhoseEveryone Whose = "everyone"
)

type TaskFilters struct {
	Whose    *Whose     `json:"whose"`
	Assignee *uuid.UUID `json:"assignee"`
}

func (f *TaskFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Whose, rule.In(WhoseMine, WhoseEveryone)),
	)
}

func (f TaskFilters) whose() Whose {
	if f.Whose == nil {
		return WhoseMine
	}

	return *f.Whose
}

func (f TaskFilters) assignee(tenant tenancy.Tenant) *uuid.UUID {
	if f.whose() == WhoseMine {
		return &tenant.UserID
	}

	return f.Assignee
}

type LocalDateTime struct {
	wall time.Time
}

var localLayouts = []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02T15", "2006-01-02"}

var ignoredOffset = regexp.MustCompile(`(?:[+-]\d{2}(?::?\d{2}(?::?\d{2})?)?)?(?:\[[^\]]*\])?$`)

func (t *LocalDateTime) UnmarshalText(text []byte) error {
	value := string(text)
	if len(value) > 10 && (value[10] == ' ' || value[10] == 't') {
		value = value[:10] + "T" + value[11:]
	}
	if len(value) > 10 && value[10] == 'T' {
		value = value[:11] + ignoredOffset.ReplaceAllString(value[11:], "")
	}

	for _, layout := range localLayouts {
		if wall, err := time.Parse(layout, value); err == nil {
			t.wall = wall
			return nil
		}
	}

	return errors.New("not a local date and time")
}

type ActivityForm struct {
	Kind           models.ActivityKind `json:"kind"`
	Subject        string              `json:"subject"`
	Body           *string             `json:"body"`
	DueAt          *LocalDateTime      `json:"due_at"`
	AssigneeID     *uuid.UUID          `json:"assignee_id"`
	DealID         *uuid.UUID          `json:"deal_id"`
	OrganizationID *uuid.UUID          `json:"organization_id"`
	ContactID      *uuid.UUID          `json:"contact_id"`
	PartnerID      *uuid.UUID          `json:"partner_id"`
	Done           bool                `json:"done"`
}

func (f *ActivityForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Kind, rule.Required, rule.In(models.ActivityKinds...)),
		rule.Field(&f.Subject, rule.Required, rule.Max(256)),
		rule.Field(&f.Body, rule.Max(20000)),
	)
}

type agenda struct {
	Overdue  []models.Activity `json:"overdue"`
	Today    []models.Activity `json:"today"`
	Upcoming []models.Activity `json:"upcoming"`
	Done     []models.Activity `json:"done"`
}

func Index(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	assignee := filters.assignee(tenant)

	var tasks agenda
	var choices lookups.Lookups
	err = tenant.Scope(r, func(ctx context.Context) error {
		zone, err := time.LoadLocation(tenant.Timezone)
		if err != nil {
			return err
		}
		today := date.Now(ctx).In(zone)
		startOfToday := startOfDay(today.Year(), today.Month(), today.Day(), zone)
		startOfTomorrow := startOfDay(today.Year(), today.Month(), today.Day()+1, zone)

		all := func() *model.Builder[models.Activity] {
			return model.Query[models.Activity]().
				With("deal", "organization", "contact", "partner", "assignee").
				WhereEq("workspace_id", tenant.WorkspaceID).
				Scope(models.LiveActivities).
				When(assignee != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
					return q.WhereEq("assignee_id", *assignee)
				})
		}
		open := func() *model.Builder[models.Activity] {
			return all().Scope(models.OpenTasks).OrderBy("due_at").OrderBy("id")
		}

		if tasks.Overdue, err = open().WhereLt("due_at", startOfToday).Get(ctx); err != nil {
			return err
		}
		if tasks.Today, err = open().WhereGe("due_at", startOfToday).WhereLt("due_at", startOfTomorrow).Get(ctx); err != nil {
			return err
		}
		if tasks.Upcoming, err = open().WhereGe("due_at", startOfTomorrow).Limit(100).Get(ctx); err != nil {
			return err
		}
		tasks.Done, err = all().
			WhereNotNull("completed_at").
			WhereNotNull("due_at").
			OrderByDesc("completed_at").
			OrderByDesc("id").
			Limit(20).
			Get(ctx)
		if err != nil {
			return err
		}

		choices, err = lookups.Load(ctx, tenant)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("activities/Index", inertia.Props{
		"agenda":  tasks,
		"lookups": choices,
		"whose":   filters.whose(),
		"filters": filters,
	})
}

func Export(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	assignee := filters.assignee(tenant)

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().
			With("deal", "organization", "contact", "partner", "assignee").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveActivities).
			When(assignee != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("assignee_id", *assignee)
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(transfer.MaxExportRows).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return transfer.Download(r, tenant, models.TransferActivities, export.Format, transfer.NewExporter(tenant).Activities(records))
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ActivityForm]()
	if err != nil {
		return web.Fail(err)
	}

	dueAt, err := dueAtOf(form, tenant)
	if err != nil {
		return web.Fail(err)
	}

	isTask := form.Kind == models.ActivityTask || dueAt != nil

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureLinks(ctx, tenant, form); err != nil {
			return err
		}

		assigneeID := form.AssigneeID
		if isTask && assigneeID == nil {
			assigneeID = &tenant.UserID
		}

		var completedAt *time.Time
		if !isTask || form.Done {
			now := date.Now(ctx)
			completedAt = &now
		}

		activity := models.Activity{
			WorkspaceID:    tenant.WorkspaceID,
			Kind:           form.Kind,
			Subject:        form.Subject,
			Body:           form.Body,
			DueAt:          dueAt,
			CompletedAt:    completedAt,
			AssigneeID:     assigneeID,
			CreatorID:      tenant.UserID,
			DealID:         form.DealID,
			OrganizationID: form.OrganizationID,
			ContactID:      form.ContactID,
			PartnerID:      form.PartnerID,
		}

		return model.Create(ctx, &activity)
	})
	if err != nil {
		return web.Fail(err)
	}

	if isTask {
		inertia.Flash(r, "toast", "Task scheduled.")
	} else {
		inertia.Flash(r, "toast", "Logged.")
	}

	return web.Back()
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ActivityForm]()
	if err != nil {
		return web.Fail(err)
	}

	dueAt, err := dueAtOf(form, tenant)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := ensureLinks(ctx, tenant, form); err != nil {
			return err
		}

		activity, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &activity, db.Values{
			"kind":            form.Kind,
			"subject":         form.Subject,
			"body":            form.Body,
			"due_at":          dueAt,
			"assignee_id":     form.AssigneeID,
			"deal_id":         form.DealID,
			"organization_id": form.OrganizationID,
			"contact_id":      form.ContactID,
			"partner_id":      form.PartnerID,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Saved.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		activity, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &activity, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Deleted.")

	return web.Back()
}

func StoreCompletion(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		activity, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		if activity.CompletedAt != nil {
			return nil
		}

		return model.Update(ctx, &activity, db.Values{"completed_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func DestroyCompletion(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		activity, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &activity, db.Values{"completed_at": nil})
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func tenantAndFilters(r *web.Request) (tenancy.Tenant, TaskFilters, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, TaskFilters{}, err
	}

	var filters TaskFilters
	err = r.QueryInto(&filters)

	return tenant, filters, err
}

func ensureLinks(ctx context.Context, tenant tenancy.Tenant, form ActivityForm) error {
	if err := lookups.EnsureMember(ctx, tenant, form.AssigneeID, "assignee_id"); err != nil {
		return err
	}
	if err := lookups.EnsureOrganization(ctx, tenant, form.OrganizationID); err != nil {
		return err
	}
	if err := lookups.EnsurePartner(ctx, tenant, form.PartnerID); err != nil {
		return err
	}

	if form.DealID != nil {
		found, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", *form.DealID).
			Scope(models.LiveDeals).
			Exists(ctx)
		if err != nil {
			return err
		}
		if !found {
			return lookups.Invalid("deal_id", "Pick a deal in this workspace.")
		}
	}

	if form.ContactID != nil {
		found, err := model.Query[models.Contact]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", *form.ContactID).
			Scope(models.LiveContacts).
			Exists(ctx)
		if err != nil {
			return err
		}
		if !found {
			return lookups.Invalid("contact_id", "Pick a contact in this workspace.")
		}
	}

	return nil
}

func dueAtOf(form ActivityForm, tenant tenancy.Tenant) (*time.Time, error) {
	if form.DueAt == nil {
		if form.Kind == models.ActivityTask {
			return nil, lookups.Invalid("due_at", "Give the task a due date.")
		}

		return nil, nil
	}

	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return nil, err
	}

	wall := form.DueAt.wall
	dueAt := inZone(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), zone)

	return &dueAt, nil
}

func startOfDay(year int, month time.Month, day int, zone *time.Location) time.Time {
	return inZone(year, month, day, 0, 0, 0, 0, zone)
}

// time.Date resolves a wall clock inside a forward shift to before the gap; this moves past it...
func inZone(year int, month time.Month, day, hour, minute, second, nanosecond int, zone *time.Location) time.Time {
	wall := time.Date(year, month, day, hour, minute, second, nanosecond, time.UTC)
	_, before := wall.Add(-24 * time.Hour).In(zone).Zone()
	_, after := wall.Add(24 * time.Hour).In(zone).Zone()

	var earliest *time.Time
	for _, offset := range []int{before, after} {
		candidate := wall.Add(-time.Duration(offset) * time.Second).In(zone)
		if !sameWallClock(candidate, wall) {
			continue
		}
		if earliest == nil || candidate.Before(*earliest) {
			earliest = &candidate
		}
	}
	if earliest != nil {
		return *earliest
	}

	return wall.Add(-time.Duration(before) * time.Second).In(zone)
}

func sameWallClock(t, wall time.Time) bool {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC).Equal(wall)
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Activity, error) {
	return model.Query[models.Activity]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveActivities).
		First(ctx)
}
