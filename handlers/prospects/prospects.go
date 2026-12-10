package prospects

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/handlers/messages"
	"app/handlers/records"
	"app/models"
	"app/prospecting"
	"app/services"
	"app/tenancy"
)

type QueueForm struct {
	prospecting.QueueInput
}

func (f *QueueForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.CompanyID, rule.Required),
		rule.Field(&f.Channel, rule.Required, rule.In(models.ChannelWhatsApp, models.ChannelSMS)),
		rule.Field(&f.Draft, rule.Required, rule.Max(4000)), rule.Field(&f.Segment, rule.Max(64)),
		rule.Field(&f.Priority, rule.Min(0), rule.Max(100)))
}

type SettingsForm struct {
	MonthlyLimit *int32  `json:"monthly_limit"`
	FollowUpDays int32   `json:"follow_up_days"`
	CloseDays    int32   `json:"close_days"`
	LoseDeals    bool    `json:"lose_deals"`
	NeedsConsent bool    `json:"needs_consent"`
	OptOutWords  *string `json:"opt_out_words"`
}

func (f *SettingsForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.MonthlyLimit, rule.Min(0), rule.Max(10000000)),
		rule.Field(&f.FollowUpDays, rule.Required, rule.Min(1), rule.Max(365)),
		rule.Field(&f.CloseDays, rule.Required, rule.Min(1), rule.Max(3650)),
		rule.Field(&f.OptOutWords, rule.Max(4000)))
}

type ImportChoice struct {
	ID        uuid.UUID `json:"id"`
	FileName  string    `json:"file_name"`
	CreatedAt time.Time `json:"created_at"`
	Tasks     int       `json:"tasks"`
}

const adoptableTasks = `FROM activities a JOIN imports i ON i.workspace_id = a.workspace_id AND i.id = a.import_id
    WHERE a.workspace_id = ? AND a.kind = 'task' AND a.company_id IS NOT NULL AND a.completed_at IS NULL AND a.deleted_at IS NULL
        AND (a.assignee_id = ? OR a.assignee_id IS NULL) AND i.undone_at IS NULL
        AND NOT EXISTS (SELECT 1 FROM outreach_entries e WHERE e.workspace_id = a.workspace_id AND e.company_id = a.company_id)`

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}
	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		now := date.Now(ctx)
		entries, err := model.Query[models.OutreachEntry]().With("company").
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("owner_id", tenant.UserID).
			WhereNull("finished_at").
			OrderByDesc("priority").OrderBy("due_at").OrderBy("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		ready := []models.OutreachEntry{}
		waiting := []models.OutreachEntry{}
		companyIDs := make([]uuid.UUID, 0, len(entries))
		for _, entry := range entries {
			if entry.Company == nil || entry.Company.OutreachOptedOutAt != nil {
				continue
			}
			companyIDs = append(companyIDs, entry.Company.ID)
			if !entry.DueAt.After(now) && entry.FollowedUpAt == nil {
				ready = append(ready, entry)
			} else {
				waiting = append(waiting, entry)
			}
		}
		companyTags, err := records.TagsByRecord(ctx, tenant, models.EntityCompany, companyIDs)
		if err != nil {
			return nil, err
		}
		selected, err := prospecting.Company(ctx, tenant, companyQuery(r))
		if err != nil && !db.IsNotFound(err) {
			return nil, err
		}
		stages, err := db.Select[lookups.Choice](ctx, `SELECT s.id, p.name || ' / ' || s.name AS label
            FROM pipeline_stages s JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
            WHERE s.workspace_id = ? AND s.archived_at IS NULL AND p.archived_at IS NULL ORDER BY p.position, s.position, s.id`, tenant.WorkspaceID)
		if err != nil {
			return nil, err
		}
		imports, err := db.Select[ImportChoice](ctx, `SELECT i.id, i.file_name, i.created_at, count(*)::int AS tasks `+adoptableTasks+`
            GROUP BY i.id, i.file_name, i.created_at ORDER BY i.created_at DESC, i.id`, tenant.WorkspaceID, tenant.UserID)
		if err != nil {
			return nil, err
		}
		discoveries, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("status", models.DiscoveryNew).OrderByDesc("created_at").OrderBy("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		searches, err := model.Query[models.DiscoverySearch]().WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveDiscoverySearches).OrderBy("town").OrderBy("keyword").OrderBy("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		used := workspace.PlacesUsed
		if workspace.PlacesMonth == nil || *workspace.PlacesMonth != now.UTC().Format("2006-01") {
			used = 0
		}
		return inertia.Props{"ready": ready, "waiting": waiting, "company_tags": companyTags, "company": selected, "stages": stages, "imports": imports,
			"discoveries": discoveries, "searches": searches,
			"settings": map[string]any{"monthly_limit": workspace.PlacesMonthlyLimit, "follow_up_days": workspace.OutreachFollowUpDays,
				"close_days": workspace.OutreachCloseDays, "lose_deals": workspace.OutreachLoseDeals, "needs_consent": workspace.OutreachNeedsConsent,
				"opt_out_words": strings.Join(prospecting.OptOutWords(workspace), "\n")},
			"places_configured": services.From(r).Places.Key != "", "places_used": used}, nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return inertia.Render("outreach/Index", props)
}

func companyQuery(r *web.Request) uuid.UUID {
	id, _ := uuid.Parse(r.URL.Query().Get("company"))
	return id
}

func Settings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SettingsForm]()
	if err != nil {
		return web.Fail(err)
	}
	var words *string
	if form.OptOutWords != nil {
		joined := strings.Join(prospecting.OptOutWords(models.Workspace{OutreachOptOutWords: form.OptOutWords}), "\n")
		words = &joined
	}
	if _, err := model.Query[models.Workspace]().WhereEq("id", tenant.WorkspaceID).
		Update(r, db.Values{"places_monthly_limit": form.MonthlyLimit, "outreach_follow_up_days": form.FollowUpDays,
			"outreach_close_days": form.CloseDays, "outreach_lose_deals": form.LoseDeals, "outreach_needs_consent": form.NeedsConsent,
			"outreach_opt_out_words": words}); err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

type SearchForm struct {
	Query string `json:"query"`
	Page  string `json:"page"`
}

func (f *SearchForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Query, rule.Required, rule.Max(200)), rule.Field(&f.Page, rule.Max(1024)))
}

func Search(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SearchForm]()
	if err != nil {
		return web.Fail(err)
	}
	found, err := prospecting.SearchPlaces(r, tenant, strings.TrimSpace(form.Query), form.Page)
	if err != nil {
		return web.Fail(lookups.Invalid("query", err.Error()))
	}
	return web.JSON(found)
}

type DirectoryForm struct {
	Town    string `json:"town"`
	Keyword string `json:"keyword"`
}

func (f *DirectoryForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Town, rule.Required, rule.Max(128)), rule.Field(&f.Keyword, rule.Required, rule.Max(128)))
}

func Directory(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[DirectoryForm]()
	if err != nil {
		return web.Fail(err)
	}
	found, err := prospecting.Discover(r, tenant, form.Town, form.Keyword)
	if err != nil {
		return web.Fail(lookups.Invalid("keyword", err.Error()))
	}
	return web.JSON(map[string]int{"found": len(found)})
}

type AcceptForm struct {
	Draft            string         `json:"draft"`
	Channel          models.Channel `json:"channel"`
	NeedsSiteProblem bool           `json:"needs_site_problem"`
	FirstStageID     *uuid.UUID     `json:"first_stage_id"`
	ReplyStageID     *uuid.UUID     `json:"reply_stage_id"`
}

func (f *AcceptForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Draft, rule.Max(4000)),
		rule.Field(&f.Channel, rule.In(models.ChannelWhatsApp, models.ChannelSMS)))
}

func discovery(r *web.Request) (tenancy.Tenant, models.Discovery, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, models.Discovery{}, err
	}
	id, err := lookups.RouteID(r, "discovery")
	if err != nil {
		return tenant, models.Discovery{}, err
	}
	found, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Discovery, error) {
		return model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
	})
	if db.IsNotFound(err) {
		err = &web.Error{Status: http.StatusNotFound}
	}
	return tenant, found, err
}

func AcceptFound(r *web.Request) *web.Response {
	tenant, found, err := discovery(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[AcceptForm]()
	if err != nil {
		return web.Fail(err)
	}
	company, err := prospecting.AcceptDiscovery(r, tenant, found, prospecting.Acceptance{Draft: form.Draft, Channel: form.Channel,
		RequireProblem: form.NeedsSiteProblem, FirstStageID: form.FirstStageID, ReplyStageID: form.ReplyStageID})
	if err != nil {
		return web.Fail(lookups.Invalid("draft", err.Error()))
	}
	return web.JSON(map[string]any{"id": company.ID, "name": company.Name}).WithStatus(http.StatusCreated)
}

func DismissFound(r *web.Request) *web.Response {
	tenant, found, err := discovery(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := prospecting.DismissDiscovery(r, tenant, found.ID); err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

type SearchScheduleForm struct {
	Town       string            `json:"town"`
	Keyword    string            `json:"keyword"`
	EveryDays  int32             `json:"every_days"`
	SiteFilter models.SiteFilter `json:"site_filter"`
	AutoAdd    bool              `json:"auto_add"`
	AutoQueue  bool              `json:"auto_queue"`
	Channel    models.Channel    `json:"channel"`
}

func (f *SearchScheduleForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Town, rule.Required, rule.Max(128)), rule.Field(&f.Keyword, rule.Required, rule.Max(128)),
		rule.Field(&f.EveryDays, rule.Required, rule.Min(1), rule.Max(365)),
		rule.Field(&f.SiteFilter, rule.Required, rule.In(models.SitesAny, models.SitesMissing, models.SitesBroken, models.SitesMissingOrBroken)),
		rule.Field(&f.Channel, rule.Required, rule.In(models.ChannelWhatsApp, models.ChannelSMS)))
}

func (f SearchScheduleForm) search() models.DiscoverySearch {
	return models.DiscoverySearch{Town: f.Town, Keyword: f.Keyword, EveryDays: f.EveryDays, SiteFilter: f.SiteFilter,
		AutoAdd: f.AutoAdd, AutoQueue: f.AutoQueue, Channel: f.Channel}
}

func StoreSearch(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SearchScheduleForm]()
	if err != nil {
		return web.Fail(err)
	}
	search, err := prospecting.SaveSearch(r, tenant, nil, form.search())
	if err != nil {
		return web.Fail(lookups.Invalid("town", err.Error()))
	}
	if _, err := queue.Dispatch(r, prospecting.DiscoveryJob{WorkspaceID: tenant.WorkspaceID, SearchID: search.ID}); err != nil {
		return web.Fail(err)
	}
	return web.JSON(search).WithStatus(http.StatusCreated)
}

func savedSearch(r *web.Request, tenant tenancy.Tenant) (models.DiscoverySearch, error) {
	id, err := lookups.RouteID(r, "search")
	if err != nil {
		return models.DiscoverySearch{}, err
	}
	search, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.DiscoverySearch, error) {
		return model.Query[models.DiscoverySearch]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).
			Scope(models.LiveDiscoverySearches).First(ctx)
	})
	if db.IsNotFound(err) {
		return search, &web.Error{Status: http.StatusNotFound}
	}
	if err == nil && search.OwnerID != tenant.UserID && tenant.RequireManager() != nil {
		return search, &web.Error{Status: http.StatusForbidden}
	}
	return search, err
}

func UpdateSearch(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	search, err := savedSearch(r, tenant)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SearchScheduleForm]()
	if err != nil {
		return web.Fail(err)
	}
	if _, err := prospecting.SaveSearch(r, tenant, &search.ID, form.search()); err != nil {
		return web.Fail(lookups.Invalid("town", err.Error()))
	}
	if _, err := queue.Dispatch(r, prospecting.DiscoveryJob{WorkspaceID: tenant.WorkspaceID, SearchID: search.ID}); err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func RunSearchNow(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	search, err := savedSearch(r, tenant)
	if err != nil {
		return web.Fail(err)
	}
	if _, err := queue.Dispatch(r, prospecting.DiscoveryJob{WorkspaceID: tenant.WorkspaceID, SearchID: search.ID}); err != nil {
		return web.Fail(err)
	}
	return web.NoContent().WithStatus(http.StatusAccepted)
}

func DestroySearch(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	search, err := savedSearch(r, tenant)
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		_, err := model.Query[models.DiscoverySearch]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", search.ID).
			Update(ctx, db.Values{"deleted_at": date.Now(ctx)})
		return err
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func findCompany(r *web.Request) (tenancy.Tenant, models.Company, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, models.Company{}, err
	}
	id, err := lookups.RouteID(r, "company")
	if err != nil {
		return tenant, models.Company{}, err
	}
	company, err := prospecting.Company(r, tenant, id)
	if db.IsNotFound(err) {
		err = &web.Error{Status: http.StatusNotFound}
	}
	return tenant, company, err
}

func Check(r *web.Request) *web.Response {
	tenant, company, err := findCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	if company.Website == nil {
		return web.Fail(lookups.Invalid("website", "Add a website to this company first."))
	}
	result, err := prospecting.Check(r, *company.Website)
	if err != nil {
		return web.Fail(lookups.Invalid("website", err.Error()))
	}
	if err := prospecting.SaveCheck(r, tenant, company.ID, result); err != nil {
		return web.Fail(lookups.Invalid("website", err.Error()))
	}
	return web.JSON(result)
}

func Archive(r *web.Request) *web.Response {
	_, company, err := findCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	if company.Website == nil {
		return web.Fail(lookups.Invalid("website", "Add a website to this company first."))
	}
	result, err := prospecting.Archived(r, *company.Website)
	if err != nil {
		return web.Fail(lookups.Invalid("website", err.Error()))
	}
	return web.JSON(result)
}

type ArchiveContactForm struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

func (f *ArchiveContactForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Field, rule.Required, rule.In("email", "phone")),
		rule.Field(&f.Value, rule.Required, rule.Max(256)))
}

func SaveArchiveContact(r *web.Request) *web.Response {
	tenant, company, err := findCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ArchiveContactForm]()
	if err != nil {
		return web.Fail(err)
	}
	if err := prospecting.SaveArchivedContact(r, tenant, company, form.Field, form.Value); err != nil {
		return web.Fail(lookups.Invalid("value", err.Error()))
	}
	return web.NoContent()
}

func Draft(r *web.Request) *web.Response {
	tenant, company, err := findCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	body, err := prospecting.Draft(r, tenant, company, false)
	if err != nil {
		return web.Fail(lookups.Invalid("draft", err.Error()))
	}
	return web.JSON(map[string]string{"body": body})
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[QueueForm]()
	if err != nil {
		return web.Fail(err)
	}
	entry, err := prospecting.Add(r, tenant, form.QueueInput, nil, time.Time{})
	if db.IsNotFound(err) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(lookups.Invalid("draft", err.Error()))
	}
	return web.JSON(entry).WithStatus(http.StatusCreated)
}

type ImportForm struct {
	ImportID         uuid.UUID      `json:"import_id"`
	Channel          models.Channel `json:"channel"`
	NeedsSiteProblem bool           `json:"needs_site_problem"`
	FirstStageID     *uuid.UUID     `json:"first_stage_id"`
	ReplyStageID     *uuid.UUID     `json:"reply_stage_id"`
}

func (f *ImportForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ImportID, rule.Required),
		rule.Field(&f.Channel, rule.Required, rule.In(models.ChannelWhatsApp, models.ChannelSMS)))
}

type Adopted struct {
	Added   int            `json:"added"`
	Skipped map[string]int `json:"skipped"`
}

func Adopt(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ImportForm]()
	if err != nil {
		return web.Fail(err)
	}
	tasks, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Activity, error) {
		return db.Select[models.Activity](ctx, `SELECT a.* `+adoptableTasks+` AND i.id = ? ORDER BY a.due_at NULLS LAST, a.id`,
			tenant.WorkspaceID, tenant.UserID, form.ImportID)
	})
	if err != nil {
		return web.Fail(err)
	}
	if len(tasks) == 0 {
		return web.Fail(lookups.Invalid("import_id", "This import has no open tasks left to add."))
	}
	result := Adopted{Skipped: map[string]int{}}
	for _, task := range tasks {
		company, err := prospecting.Company(r, tenant, *task.CompanyID)
		reason := ""
		switch {
		case db.IsNotFound(err):
			reason = "company_removed"
		case err != nil:
			return web.Fail(err)
		case company.OutreachOptedOutAt != nil:
			reason = "opted_out"
		case company.Phone == nil:
			reason = "no_phone"
		case task.Body == nil || strings.TrimSpace(*task.Body) == "":
			reason = "no_message"
		}
		if reason == "" {
			if _, ok := models.NormalizePhone(*company.Phone); !ok {
				reason = "invalid_phone"
			}
		}
		if reason != "" {
			result.Skipped[reason]++
			continue
		}
		due := time.Time{}
		if task.DueAt != nil {
			due = *task.DueAt
		}
		if _, err := prospecting.Add(r, tenant, prospecting.QueueInput{CompanyID: *task.CompanyID, Channel: form.Channel,
			Draft: *task.Body, FirstStageID: form.FirstStageID, ReplyStageID: form.ReplyStageID,
			NeedsSiteProblem: form.NeedsSiteProblem && company.Website != nil}, &task.ID, due); err != nil {
			return web.Fail(lookups.Invalid("import_id", err.Error()))
		}
		result.Added++
	}
	return web.JSON(result)
}

type SentForm struct {
	Body     string `json:"body"`
	FollowUp bool   `json:"follow_up"`
}

func (f *SentForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Body, rule.Required, rule.Max(4000)))
}

func Prepare(r *web.Request) *web.Response {
	tenant, id, err := target(r)
	if err != nil {
		return web.Fail(err)
	}
	entry, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.OutreachEntry, error) {
		return entryLocked(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}
	if entry.FinishedAt != nil || entry.FollowedUpAt != nil || entry.DueAt.After(date.Now(r)) {
		return web.Fail(lookups.Invalid("body", "This outreach step is no longer due."))
	}
	company, err := prospecting.Company(r, tenant, entry.CompanyID)
	if db.IsNotFound(err) {
		return web.Abort(http.StatusNotFound)
	}
	if err != nil {
		return web.Fail(err)
	}
	phone, err := prospecting.AllowPhone(r, tenant, company, entry.Channel)
	if err != nil {
		return web.Fail(lookups.Invalid("body", err.Error()))
	}
	if entry.NeedsSiteProblem {
		if company.Website == nil {
			return web.Fail(lookups.Invalid("body", "Add the company website before sending."))
		}
		result, err := prospecting.Check(r, *company.Website)
		if err != nil {
			return web.Fail(lookups.Invalid("body", err.Error()))
		}
		if err := prospecting.SaveCheck(r, tenant, company.ID, result); err != nil {
			return web.Fail(lookups.Invalid("body", err.Error()))
		}
		if result.Status == "working" {
			return web.Fail(lookups.Invalid("body", "The company website now works. Cancel the opener if it no longer applies."))
		}
	}
	return web.JSON(map[string]string{"phone": phone})
}

func MarkSent(r *web.Request) *web.Response {
	tenant, id, err := target(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SentForm]()
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		entry, err := entryLocked(ctx, tenant, id)
		if err != nil {
			return err
		}
		if (entry.SentAt != nil && !form.FollowUp) || entry.FollowedUpAt != nil {
			return nil
		}
		now := date.Now(ctx)
		if entry.FinishedAt != nil || entry.DueAt.After(now) || (form.FollowUp && entry.SentAt == nil) {
			return lookups.Invalid("body", "This outreach step is no longer due.")
		}
		company, err := prospecting.Company(ctx, tenant, entry.CompanyID)
		if err != nil {
			return err
		}
		if company.OutreachOptedOutAt != nil {
			return lookups.Invalid("body", "This company opted out of outreach.")
		}
		if entry.NeedsSiteProblem {
			if company.Website == nil || company.WebsiteCheckedAt == nil || company.WebsiteCheckedAt.Before(now.Add(-30*time.Minute)) ||
				company.WebsiteStatus == nil || company.WebsiteCheckedURL == nil {
				return lookups.Invalid("body", "Recheck the website before reaching out.")
			}
			website, err := prospecting.Website(*company.Website)
			if err != nil || website.String() != *company.WebsiteCheckedURL || *company.WebsiteStatus == "working" {
				return lookups.Invalid("body", "The current website needs to show a problem before reaching out.")
			}
		}
		phone, err := prospecting.AllowPhone(ctx, tenant, company, entry.Channel)
		if err != nil {
			return lookups.Invalid("body", err.Error())
		}
		log := messages.PhoneMessage{Channel: entry.Channel, Body: form.Body, To: &phone}
		change := db.Values{"followed_up_at": now}
		if !form.FollowUp {
			log.StageID, log.TaskID = entry.FirstStageID, entry.TaskID
			workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
			if err != nil {
				return err
			}
			change = db.Values{"sent_at": now, "due_at": now.AddDate(0, 0, int(workspace.OutreachFollowUpDays)), "draft": form.Body}
		}
		message, err := messages.LogFromPhone(ctx, tenant, models.EntityCompany, company.ID, log)
		if err != nil {
			return err
		}
		if !form.FollowUp {
			change["deal_id"] = message.DealID
		}
		change["recipient_phone"] = phone
		if err := model.Update(ctx, &entry, change); err != nil {
			return err
		}
		if !form.FollowUp {
			return prospecting.StartExpire(ctx, entry)
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

type ReplyForm struct {
	Body     string `json:"body"`
	OptedOut bool   `json:"opted_out"`
}

func (f *ReplyForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Body, rule.Required, rule.Max(8000)))
}

func RecordReply(r *web.Request) *web.Response {
	tenant, id, err := target(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ReplyForm]()
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		entry, err := entryLocked(ctx, tenant, id)
		if err != nil {
			return err
		}
		if entry.RepliedAt != nil {
			return nil
		}
		if entry.SentAt == nil {
			return lookups.Invalid("body", "Log the first message before adding its reply.")
		}
		body := strings.TrimSpace(form.Body)
		stopped, err := prospecting.IsOptOut(ctx, tenant.WorkspaceID, body)
		if err != nil {
			return err
		}
		return prospecting.ApplyReply(ctx, tenant, entry, body, form.OptedOut || stopped)
	})
	if err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func target(r *web.Request) (tenancy.Tenant, uuid.UUID, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, uuid.Nil(), err
	}
	id, err := lookups.RouteID(r, "outreach")
	return tenant, id, err
}

func entryLocked(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.OutreachEntry, error) {
	entry, err := model.Query[models.OutreachEntry]().WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).WhereEq("owner_id", tenant.UserID).LockForUpdate().First(ctx)
	if db.IsNotFound(err) {
		return entry, &web.Error{Status: http.StatusNotFound}
	}
	return entry, err
}

func Dismiss(r *web.Request) *web.Response {
	tenant, id, err := target(r)
	if err != nil {
		return web.Fail(err)
	}
	err = tenant.Scope(r, func(ctx context.Context) error {
		entry, err := entryLocked(ctx, tenant, id)
		if err != nil {
			return err
		}
		if entry.FinishedAt != nil {
			return nil
		}
		return model.Update(ctx, &entry, db.Values{"finished_at": date.Now(ctx)})
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		return web.Fail(err)
	}
	return web.NoContent()
}
