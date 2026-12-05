package activities

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/pagination"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/models"
	"app/notifications"
	"app/tenancy"
	"app/transfer"
)

type Whose string

const (
	WhoseMine     Whose = "mine"
	WhoseEveryone Whose = "everyone"
)

type TaskFilters struct {
	Whose         *Whose               `json:"whose"`
	Assignee      *uuid.UUID           `json:"assignee"`
	View          *string              `json:"view"`
	Week          *string              `json:"week"`
	Q             *string              `json:"q"`
	Kind          *models.ActivityKind `json:"kind"`
	Status        *string              `json:"status"`
	lookups.Table `json:",inline"`
}

func (f *TaskFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Whose, rule.In(WhoseMine, WhoseEveryone)),
		rule.Field(&f.View, rule.In("list", "table", "week")),
		rule.Field(&f.Week, rule.Regex(`\A\d{4}-\d{2}-\d{2}\z`)),
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Kind, rule.In(models.ActivityKinds...)),
		rule.Field(&f.Status, rule.In("open", "overdue", "done", "all")),
	)
}

var taskSorting = lookups.Sorting{
	Table: "activities",
	Columns: map[string]string{
		"subject":  "lower(activities.subject)",
		"kind":     "activities.kind",
		"due":      "activities.due_at",
		"assignee": "(SELECT lower(u.name) FROM users u WHERE u.id = activities.assignee_id)",
		"done":     "activities.completed_at",
		"created":  "activities.created_at",
	},
	Fallback: "due",
}

func (f TaskFilters) tabular() bool {
	return f.View != nil && *f.View == "table"
}

func (f TaskFilters) status() string {
	if f.Status == nil {
		return "open"
	}

	return *f.Status
}

func (f TaskFilters) weekly() bool {
	return f.View != nil && *f.View == "week"
}

type calendar struct {
	Start      string            `json:"start"`
	Activities []models.Activity `json:"activities"`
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

func LocalAt(instant time.Time, timezone string) LocalDateTime {
	location, err := time.LoadLocation(timezone)
	if err != nil {
		location = time.UTC
	}
	local := instant.In(location)

	return LocalDateTime{wall: time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), local.Minute(), local.Second(), 0, time.UTC)}
}

func (t LocalDateTime) MarshalText() ([]byte, error) {
	return []byte(t.wall.Format("2006-01-02T15:04:05")), nil
}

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
	Kind          models.ActivityKind          `json:"kind"`
	Subject       string                       `json:"subject"`
	Body          *string                      `json:"body"`
	DueAt         *LocalDateTime               `json:"due_at"`
	EndsAt        *LocalDateTime               `json:"ends_at"`
	InviteContact bool                         `json:"invite_contact"`
	CallDirection *models.CallDirection        `json:"call_direction"`
	CallOutcome   *models.CallOutcome          `json:"call_outcome"`
	CallMinutes   validation.Sometimes[*int32] `json:"call_minutes,omitzero"`
	AssigneeID    *uuid.UUID                   `json:"assignee_id"`
	DealID        *uuid.UUID                   `json:"deal_id"`
	CompanyID     *uuid.UUID                   `json:"company_id"`
	ContactID     *uuid.UUID                   `json:"contact_id"`
	ObjectID      *uuid.UUID                   `json:"object_id"`
	PartnerID     *uuid.UUID                   `json:"partner_id"`
	Done          bool                         `json:"done"`

	captureID *string
}

func (f *ActivityForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Kind, rule.Required, rule.In(models.ActivityKinds...)),
		rule.Field(&f.Subject, rule.Required, rule.Max(256)),
		rule.Field(&f.Body, rule.Max(20000)),
		rule.Field(&f.CallDirection, rule.In(models.CallDirections...)).Label("direction"),
		rule.Field(&f.CallOutcome, rule.In(models.CallOutcomes...)).Label("outcome"),
		rule.Field(&f.CallMinutes, rule.Min(0), rule.Max(1440)).Label("duration"),
	)
}

type callDetails struct {
	direction *models.CallDirection
	outcome   *models.CallOutcome
	seconds   *int32
}

func callOf(form ActivityForm, dueAt *time.Time, now time.Time, seconds *int32) callDetails {
	if form.Kind != models.ActivityCall {
		return callDetails{}
	}
	direction := form.CallDirection
	if direction == nil {
		outbound := models.CallOutbound
		direction = &outbound
	}
	if dueAt != nil && dueAt.After(now) {
		return callDetails{direction: direction}
	}
	if minutes, present := form.CallMinutes.Get(); present {
		seconds = nil
		if minutes != nil {
			seconds = new(*minutes * 60)
		}
	}

	return callDetails{direction: direction, outcome: form.CallOutcome, seconds: seconds}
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
	var week *calendar
	var table *pagination.Paginator[models.Activity]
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
				With("deal", "company", "contact", "partner", "assignee").
				WhereEq("workspace_id", tenant.WorkspaceID).
				Scope(models.LiveActivities).
				When(assignee != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
					return q.WhereEq("assignee_id", *assignee)
				}).
				When(filters.Kind != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
					return q.WhereEq("kind", *filters.Kind)
				}).
				When(filters.Q != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
					return lookups.MatchingEveryWord[models.Activity](*filters.Q,
						"activities.subject", "activities.body",
						"(SELECT d.title FROM deals d WHERE d.workspace_id = activities.workspace_id AND d.id = activities.deal_id)",
						"(SELECT o.name FROM companies o WHERE o.workspace_id = activities.workspace_id AND o.id = activities.company_id)",
						"(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = activities.workspace_id AND c.id = activities.contact_id)")(q)
				})
		}

		if filters.tabular() {
			scheduled := all().WhereNotNull("due_at")
			switch filters.status() {
			case "open":
				scheduled = scheduled.WhereNull("completed_at")
			case "overdue":
				scheduled = scheduled.WhereNull("completed_at").WhereLt("due_at", startOfToday)
			case "done":
				scheduled = scheduled.WhereNotNull("completed_at")
			}
			table, err = lookups.Sorted(scheduled, filters.Table, taskSorting).Paginate(ctx, r.Page(filters.Size()))
			if err != nil {
				return err
			}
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
		if filters.weekly() {
			anchor := today
			if filters.Week != nil {
				if picked, err := time.ParseInLocation("2006-01-02", *filters.Week, zone); err == nil {
					anchor = picked
				}
			}
			offset := (int(anchor.Weekday()) + 6) % 7
			start := startOfDay(anchor.Year(), anchor.Month(), anchor.Day()-offset, zone)
			end := startOfDay(start.Year(), start.Month(), start.Day()+7, zone)
			planned, err := all().WhereGe("due_at", start).WhereLt("due_at", end).OrderBy("due_at").OrderBy("id").Get(ctx)
			if err != nil {
				return err
			}
			week = &calendar{Start: start.Format("2006-01-02"), Activities: planned}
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
		"agenda":   tasks,
		"calendar": week,
		"table":    table,
		"lookups":  choices,
		"whose":    filters.whose(),
		"filters":  filters,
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
			With("deal", "company", "contact", "partner", "assignee").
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

	activity, err := Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	if activity.DueAt != nil {
		inertia.Flash(r, "toast", "Task scheduled.")
	} else {
		inertia.Flash(r, "toast", "Logged.")
	}

	return web.Back()
}

func Create(ctx context.Context, tenant tenancy.Tenant, form ActivityForm) (models.Activity, error) {
	dueAt, err := dueAtOf(form, tenant)
	if err != nil {
		return models.Activity{}, err
	}
	endsAt, err := endsAtOf(form, tenant, dueAt)
	if err != nil {
		return models.Activity{}, err
	}

	isTask := form.Kind == models.ActivityTask || dueAt != nil

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		if err := ensureLinks(ctx, tenant, form); err != nil {
			return models.Activity{}, err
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
		if form.Kind != models.ActivityTask && dueAt != nil && completedAt == nil {
			finish := *dueAt
			if endsAt != nil {
				finish = *endsAt
			}
			if !finish.After(date.Now(ctx)) {
				completedAt = &finish
			}
		}
		call := callOf(form, dueAt, date.Now(ctx), nil)

		activity := models.Activity{
			WorkspaceID:     tenant.WorkspaceID,
			Kind:            form.Kind,
			Subject:         form.Subject,
			Body:            form.Body,
			DueAt:           dueAt,
			EndsAt:          endsAt,
			InviteContact:   form.InviteContact && form.Kind == models.ActivityMeeting,
			CallDirection:   call.direction,
			CallOutcome:     call.outcome,
			DurationSeconds: call.seconds,
			CompletedAt:     completedAt,
			AssigneeID:      assigneeID,
			CreatorID:       tenant.UserID,
			DealID:          form.DealID,
			CompanyID:       form.CompanyID,
			ContactID:       form.ContactID,
			PartnerID:       form.PartnerID,
			ObjectID:        form.ObjectID,
		}
		if form.captureID != nil {
			source := "capture"
			activity.Source, activity.ExternalID = &source, form.captureID
		}
		if err := model.Create(ctx, &activity); err != nil {
			return activity, err
		}

		return activity, announceMentions(ctx, tenant, activity, nil)
	})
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

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form ActivityForm) (models.Activity, error) {
	dueAt, err := dueAtOf(form, tenant)
	if err != nil {
		return models.Activity{}, err
	}
	endsAt, err := endsAtOf(form, tenant, dueAt)
	if err != nil {
		return models.Activity{}, err
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		if err := ensureLinks(ctx, tenant, form); err != nil {
			return models.Activity{}, err
		}

		activity, err := find(ctx, tenant, id)
		if err != nil {
			return activity, err
		}
		before := activity.Body
		call := callOf(form, dueAt, date.Now(ctx), activity.DurationSeconds)

		err = model.Update(ctx, &activity, db.Values{
			"call_direction":   call.direction,
			"call_outcome":     call.outcome,
			"duration_seconds": call.seconds,
			"kind":             form.Kind,
			"subject":          form.Subject,
			"body":             form.Body,
			"due_at":           dueAt,
			"ends_at":          endsAt,
			"invite_contact":   form.InviteContact && form.Kind == models.ActivityMeeting,
			"assignee_id":      form.AssigneeID,
			"deal_id":          form.DealID,
			"company_id":       form.CompanyID,
			"contact_id":       form.ContactID,
			"partner_id":       form.PartnerID,
			"object_id":        form.ObjectID,
		})
		if err != nil {
			return activity, err
		}

		return activity, announceMentions(ctx, tenant, activity, before)
	})
}

var mentionToken = regexp.MustCompile(`@([\p{L}\p{N}][\p{L}\p{N}._-]*)`)

func mentionedIn(text *string, members []models.Membership, author uuid.UUID) []uuid.UUID {
	if text == nil {
		return nil
	}

	handles := map[string][]uuid.UUID{}
	for _, member := range members {
		if member.User == nil || member.UserID == author {
			continue
		}
		names := handleParts(member.User.Name)
		local, _, _ := strings.Cut(strings.ToLower(member.User.Email), "@")
		for _, handle := range []string{strings.Join(names, "."), strings.Join(names, ""), local, first(names)} {
			if handle != "" && !slices.Contains(handles[handle], member.UserID) {
				handles[handle] = append(handles[handle], member.UserID)
			}
		}
	}

	var found []uuid.UUID
	for _, match := range mentionToken.FindAllStringSubmatch(*text, -1) {
		people := handles[strings.TrimRight(strings.ToLower(match[1]), ".-_")]
		if len(people) == 1 && !slices.Contains(found, people[0]) {
			found = append(found, people[0])
		}
	}

	return found
}

var outsideHandle = regexp.MustCompile(`[^\p{L}\p{N}._-]`)

func handleParts(name string) []string {
	var parts []string
	for _, part := range strings.Fields(strings.ToLower(name)) {
		if cleaned := outsideHandle.ReplaceAllString(part, ""); cleaned != "" {
			parts = append(parts, cleaned)
		}
	}

	return parts
}

func first(names []string) string {
	if len(names) == 0 {
		return ""
	}

	return names[0]
}

func announceMentions(ctx context.Context, tenant tenancy.Tenant, activity models.Activity, before *string) error {
	if activity.Body == nil || !strings.Contains(*activity.Body, "@") {
		return nil
	}

	members, err := model.Query[models.Membership]().
		With("user").
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveMemberships).
		Get(ctx)
	if err != nil {
		return err
	}

	already := mentionedIn(before, members, tenant.UserID)
	var fresh []uuid.UUID
	for _, id := range mentionedIn(activity.Body, members, tenant.UserID) {
		if !slices.Contains(already, id) {
			fresh = append(fresh, id)
		}
	}
	if len(fresh) == 0 {
		return nil
	}

	author := models.CurrentUser(ctx)
	if author == nil {
		return nil
	}
	notifications.Settle(ctx, notifications.Mentioned(ctx, tenant.WorkspaceID, activity, *author, fresh))

	return nil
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

	if err := Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityActivity, id, "Task deleted.")

	return web.Back()
}

func Remove(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		activity, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &activity, db.Values{"deleted_at": date.Now(ctx)})
	})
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

	if _, err := Complete(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func Complete(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Activity, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		activity, err := find(ctx, tenant, id)
		if err != nil || activity.CompletedAt != nil {
			return activity, err
		}

		return activity, model.Update(ctx, &activity, db.Values{"completed_at": date.Now(ctx)})
	})
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Activity, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Activity, error) {
		return find(ctx, tenant, id)
	})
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
	if err := lookups.EnsureCompany(ctx, tenant, form.CompanyID); err != nil {
		return err
	}
	if err := lookups.EnsurePartner(ctx, tenant, form.PartnerID); err != nil {
		return err
	}

	if form.ObjectID != nil {
		found, err := model.Query[models.Object]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", *form.ObjectID).Scope(models.LiveObjects).Exists(ctx)
		if err != nil {
			return err
		}
		if !found {
			return lookups.Invalid("object_id", "Pick a record in this workspace.")
		}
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

func endsAtOf(form ActivityForm, tenant tenancy.Tenant, dueAt *time.Time) (*time.Time, error) {
	if form.EndsAt == nil || form.Kind != models.ActivityMeeting {
		return nil, nil
	}
	if dueAt == nil {
		return nil, lookups.Invalid("due_at", "Give the meeting a start time.")
	}

	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return nil, err
	}
	wall := form.EndsAt.wall
	endsAt := inZone(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), zone)
	if !endsAt.After(*dueAt) {
		return nil, lookups.Invalid("ends_at", "End the meeting after it starts.")
	}

	return &endsAt, nil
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

type Captured struct {
	ID    string              `json:"id"`
	Kind  models.ActivityKind `json:"kind"`
	Text  string              `json:"text"`
	DueAt *LocalDateTime      `json:"due_at"`
}

type CaptureBatch struct {
	Items []Captured `json:"items"`
}

func (f *Captured) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.ID, rule.Required, rule.UUID),
		rule.Field(&f.Kind, rule.Required, rule.In(models.ActivityNote, models.ActivityTask)),
		rule.Field(&f.Text, rule.Required, rule.Max(20000)),
	)
}

func (f *CaptureBatch) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Items, rule.Required, rule.Max(50)))
}

func Capture(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	batch, err := r.Validate[CaptureBatch]()
	if err != nil {
		return web.Fail(err)
	}

	saved := make([]string, 0, len(batch.Items))
	for _, item := range batch.Items {
		if err := SaveCapture(r, tenant, item); err != nil {
			return web.Fail(err)
		}
		saved = append(saved, item.ID)
	}

	return web.JSON(map[string]any{"saved": saved})
}

func SaveCapture(ctx context.Context, tenant tenancy.Tenant, item Captured) error {
	exists, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (bool, error) {
		return model.Query[models.Activity]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("source", "capture").WhereEq("external_id", item.ID).Exists(ctx)
	})
	if err != nil || exists {
		return err
	}

	subject, body := splitCapture(item.Text)
	form := ActivityForm{Kind: item.Kind, Subject: subject, Body: body, DueAt: item.DueAt, captureID: &item.ID}
	if form.Kind == models.ActivityTask && form.DueAt == nil {
		zone, err := time.LoadLocation(tenant.Timezone)
		if err != nil {
			return err
		}
		local := date.Now(ctx).In(zone)
		form.DueAt = &LocalDateTime{wall: time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 0, 0, time.UTC)}
	}
	_, err = Create(ctx, tenant, form)

	return err
}

func splitCapture(text string) (string, *string) {
	text = strings.TrimSpace(text)
	subject, rest, _ := strings.Cut(text, "\n")
	subject = strings.TrimSpace(subject)
	if runes := []rune(subject); len(runes) > 120 {
		subject = string(runes[:117]) + "..."
		rest = text
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return subject, nil
	}

	return subject, &rest
}
