package prospecting

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/events"
	"app/models"
	"app/tenancy"
)

type Listing struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Website  string `json:"website"`
	Phone    string `json:"phone"`
	City     string `json:"city"`
	Source   string `json:"source"`
}

var categoryTags = []string{"shop", "amenity", "craft", "office", "healthcare", "tourism", "leisure", "cuisine"}

const overpassLimit = 32 << 20

func searchDirectory(ctx context.Context, town, keyword string) ([]Listing, error) {
	town, keyword = strings.TrimSpace(town), strings.TrimSpace(keyword)
	if town == "" || keyword == "" || len(town) > 128 || len(keyword) > 128 {
		return nil, errors.New("Provide a town and a business keyword, each up to 128 characters.")
	}
	area := strconv.Quote("^" + regexp.QuoteMeta(town) + "$")
	pattern := strconv.Quote(regexp.QuoteMeta(keyword))
	var union strings.Builder
	fmt.Fprintf(&union, `nwr(area.town)["name"~%s,i];`, pattern)
	for _, tag := range categoryTags {
		fmt.Fprintf(&union, `nwr(area.town)["%s"~%s,i]["name"];`, tag, pattern)
	}
	statement := fmt.Sprintf(`[out:json][timeout:90][maxsize:%d];area["name"~%s,i]["boundary"="administrative"]->.town;(%s);out tags;`,
		overpassLimit, area, union.String())
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	response, err := httpclient.Timeout(100*time.Second).UserAgent("Noria-CRM/1 (public business directory)").
		Form(url.Values{"data": {statement}}).Stream(ctx, http.MethodPost, "https://overpass-api.de/api/interpreter")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusTooManyRequests || response.StatusCode == http.StatusGatewayTimeout:
		return nil, errBusyDirectory
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("The public directory returned HTTP %d.", response.StatusCode)
	}
	var answer struct {
		Elements []struct {
			Type string            `json:"type"`
			ID   int64             `json:"id"`
			Tags map[string]string `json:"tags"`
		} `json:"elements"`
	}
	if err := readJSONWithin(response.Body, &answer, overpassLimit); err != nil {
		return nil, err
	}
	listings := []Listing{}
	seen := map[string]bool{}
	for _, element := range answer.Elements {
		if element.ID <= 0 || (element.Type != "node" && element.Type != "way" && element.Type != "relation") {
			continue
		}
		name := strings.TrimSpace(element.Tags["name"])
		if name == "" || len([]rune(name)) > 256 {
			continue
		}
		source := fmt.Sprintf("https://www.openstreetmap.org/%s/%d", element.Type, element.ID)
		if seen[source] {
			continue
		}
		seen[source] = true
		listing := Listing{Name: name, City: town, Source: source}
		if address, err := Website(cmpTag(element.Tags, "contact:website", "website", "url")); err == nil && len(address.String()) <= 256 {
			listing.Website = address.String()
		}
		if phone, ok := models.NormalizePhone(cmpTag(element.Tags, "contact:phone", "phone", "contact:mobile", "mobile")); ok {
			listing.Phone = phone
		}
		for _, tag := range categoryTags {
			if value := strings.TrimSpace(element.Tags[tag]); value != "" {
				listing.Category = string([]rune(strings.ReplaceAll(value, "_", " "))[:min(128, len([]rune(value)))])
				break
			}
		}
		listings = append(listings, listing)
	}
	return listings, nil
}

var errBusyDirectory = errors.New("The public directory is busy. Try again in a minute.")

func cmpTag(tags map[string]string, names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(strings.Split(tags[name], ";")[0]); value != "" {
			return value
		}
	}
	return ""
}

func Discover(ctx context.Context, tenant tenancy.Tenant, town, keyword string) ([]models.Discovery, error) {
	listings, err := searchDirectory(ctx, town, keyword)
	if err != nil {
		return nil, err
	}
	return recordListings(ctx, tenant, nil, listings, models.SitesAny)
}

func recordListings(ctx context.Context, tenant tenancy.Tenant, searchID *uuid.UUID, listings []Listing, filter models.SiteFilter) ([]models.Discovery, error) {
	fresh := make([]Listing, 0, len(listings))
	err := tenancy.Run(ctx, tenant.WorkspaceID, func(ctx context.Context) error {
		for _, listing := range listings {
			known, err := alreadyKnown(ctx, tenant.WorkspaceID, listing)
			if err != nil {
				return err
			}
			decided, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("source_url", listing.Source).WhereRaw("status <> ?", models.DiscoveryNew).Exists(ctx)
			if err != nil {
				return err
			}
			if !known && !decided {
				fresh = append(fresh, listing)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	statuses := checkSites(ctx, fresh, filter)
	found := []models.Discovery{}
	err = tenancy.Run(ctx, tenant.WorkspaceID, func(ctx context.Context) error {
		now := date.Now(ctx)
		for i, listing := range fresh {
			if !filter.Allows(listing.Website != "", statuses[i]) {
				continue
			}
			row := models.Discovery{WorkspaceID: tenant.WorkspaceID, SearchID: searchID, SourceURL: listing.Source, Name: listing.Name,
				Category: optional(listing.Category), Website: optional(listing.Website), Phone: optional(listing.Phone),
				City: optional(listing.City), WebsiteStatus: optional(statuses[i]), Status: models.DiscoveryNew, CreatedAt: now, UpdatedAt: now}
			if _, err := db.Exec(ctx, `INSERT INTO discoveries (id, workspace_id, search_id, source_url, name, category, website, website_status,
                    phone, city, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'new', ?, ?)
                ON CONFLICT (workspace_id, source_url) DO UPDATE SET name = EXCLUDED.name, category = EXCLUDED.category,
                    website = EXCLUDED.website, website_status = COALESCE(EXCLUDED.website_status, discoveries.website_status),
                    phone = EXCLUDED.phone, search_id = COALESCE(discoveries.search_id, EXCLUDED.search_id), updated_at = EXCLUDED.updated_at
                WHERE discoveries.status = 'new'`,
				uuid.NewV7(), row.WorkspaceID, row.SearchID, row.SourceURL, row.Name, row.Category, row.Website, row.WebsiteStatus,
				row.Phone, row.City, now, now); err != nil {
				return err
			}
			saved, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("source_url", listing.Source).WhereEq("status", models.DiscoveryNew).First(ctx)
			if db.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			found = append(found, saved)
		}
		return nil
	})
	return found, err
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func checkSites(ctx context.Context, listings []Listing, filter models.SiteFilter) []string {
	statuses := make([]string, len(listings))
	if filter != models.SitesBroken && filter != models.SitesMissingOrBroken {
		return statuses
	}
	var wait sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, listing := range listings {
		if listing.Website == "" {
			continue
		}
		wait.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wait.Done() }()
			if result, err := Check(ctx, listing.Website); err == nil {
				statuses[i] = result.Status
			}
		}()
	}
	wait.Wait()
	return statuses
}

func alreadyKnown(ctx context.Context, workspaceID uuid.UUID, found Listing) (bool, error) {
	host := ""
	if address, err := Website(found.Website); err == nil && found.Website != "" {
		host = siteHost(address)
	}
	return model.Query[models.Company]().WhereEq("workspace_id", workspaceID).Scope(models.LiveCompanies).
		WhereRaw(`(LOWER(name) = LOWER(?) OR (? <> '' AND regexp_replace(phone, '[^0-9]', '', 'g') = ?)
           OR (? <> '' AND regexp_replace(split_part(lower(regexp_replace(website, '^https?://', '')), '/', 1), '^www\.', '') = ?))`,
			found.Name, found.Phone, strings.TrimPrefix(found.Phone, "+"), host, host).Exists(ctx)
}

func Discovered(ctx context.Context, tenant tenancy.Tenant, source string) (models.Discovery, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Discovery, error) {
		found, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("source_url", strings.TrimSpace(source)).First(ctx)
		if db.IsNotFound(err) {
			return found, errors.New("Choose a result from the directory search.")
		}
		return found, err
	})
}

type Acceptance struct {
	Draft          string
	Channel        models.Channel
	RequireProblem bool
	FirstStageID   *uuid.UUID
	ReplyStageID   *uuid.UUID
	queueSearchID  *uuid.UUID
}

func AcceptDiscovery(ctx context.Context, tenant tenancy.Tenant, found models.Discovery, accept Acceptance) (models.Company, error) {
	if found.Status != models.DiscoveryNew {
		return models.Company{}, errors.New("This result was already handled.")
	}
	listing := Listing{Name: found.Name, Source: found.SourceURL}
	if found.Website != nil {
		listing.Website = *found.Website
	}
	if found.Phone != nil {
		listing.Phone = *found.Phone
	}
	var checked *SiteCheck
	if accept.RequireProblem && listing.Website != "" {
		result, err := Check(ctx, listing.Website)
		if err != nil {
			return models.Company{}, err
		}
		if result.Status == "working" {
			return models.Company{}, errors.New("The website already works.")
		}
		checked = &result
	}
	channel := accept.Channel
	if channel == "" {
		channel = models.ChannelWhatsApp
	}
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Company, error) {
		if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "outreach:discovery:"+tenant.WorkspaceID.String()); err != nil {
			return models.Company{}, err
		}
		current, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", found.ID).LockForUpdate().First(ctx)
		if err != nil {
			return models.Company{}, err
		}
		if current.Status != models.DiscoveryNew {
			return models.Company{}, errors.New("This result was already handled.")
		}
		exists, err := alreadyKnown(ctx, tenant.WorkspaceID, listing)
		if err != nil {
			return models.Company{}, err
		}
		if exists {
			return models.Company{}, errors.New("This company was already added to the workspace.")
		}
		now := date.Now(ctx)
		source := found.SourceURL
		company := models.Company{WorkspaceID: tenant.WorkspaceID, Name: found.Name, Website: found.Website,
			City: found.City, OwnerID: &tenant.UserID, DiscoverySourceURL: &source, DiscoveredAt: &now}
		if found.Phone != nil {
			company.Phone = found.Phone
			company.PhoneSourceURL, company.PhoneSourceAt = &source, &now
		}
		if checked != nil {
			company.WebsiteStatus, company.WebsiteCheckedAt, company.WebsiteCheckedURL = &checked.Status, &checked.CheckedAt, &checked.URL
		}
		if err := model.Create(ctx, &company); err != nil {
			return company, err
		}
		if err := events.Created(ctx, tenant.WorkspaceID, models.EntityCompany, company.ID); err != nil {
			return company, err
		}
		change := map[string]any{"status": models.DiscoveryAdded, "company_id": company.ID, "decided_by": tenant.UserID, "decided_at": now}
		if accept.queueSearchID != nil && company.Phone != nil {
			change["outreach_pending"], change["search_id"] = true, accept.queueSearchID
		}
		if err := model.Update(ctx, &current, change); err != nil {
			return company, err
		}
		if strings.TrimSpace(accept.Draft) != "" && found.Phone != nil {
			_, err = Add(ctx, tenant, QueueInput{CompanyID: company.ID, Channel: channel, Draft: accept.Draft,
				NeedsSiteProblem: accept.RequireProblem && found.Website != nil, FirstStageID: accept.FirstStageID, ReplyStageID: accept.ReplyStageID}, nil, time.Time{})
		}
		return company, err
	})
}

func DismissDiscovery(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenancy.Run(ctx, tenant.WorkspaceID, func(ctx context.Context) error {
		found, err := model.Query[models.Discovery]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if found.Status != models.DiscoveryNew {
			return nil
		}
		return model.Update(ctx, &found, map[string]any{"status": models.DiscoveryDismissed, "decided_by": tenant.UserID, "decided_at": date.Now(ctx)})
	})
}

func QueueDiscovery(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}
	var failures error
	for _, workspaceID := range workspaces {
		failures = errors.Join(failures, tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
			now := date.Now(ctx)
			due, err := model.Query[models.DiscoverySearch]().WhereEq("workspace_id", workspaceID).WhereLe("next_run_at", now).
				Scope(models.LiveDiscoverySearches).OrderBy("next_run_at").OrderBy("id").LockForUpdate().Get(ctx)
			if err != nil {
				return err
			}
			for _, search := range due {
				if err := model.Update(ctx, &search, map[string]any{"next_run_at": now.AddDate(0, 0, int(search.EveryDays))}); err != nil {
					return err
				}
				if _, err := queue.Dispatch(ctx, DiscoveryJob{WorkspaceID: workspaceID, SearchID: search.ID}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	return failures
}

type DiscoveryJob struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	SearchID    uuid.UUID `json:"search_id"`
}

func (DiscoveryJob) JobName() string { return "outreach.discover" }

func (DiscoveryJob) JobOptions() queue.Options {
	return queue.Options{Tries: 4, Timeout: 30 * time.Minute, Backoff: []time.Duration{2 * time.Minute, 10 * time.Minute, time.Hour}, UniqueFor: 30 * time.Minute}
}

func (j DiscoveryJob) UniqueID() string { return j.SearchID.String() }

func (j DiscoveryJob) Handle(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	workspace, err := model.Find[models.Workspace](ctx, j.WorkspaceID)
	if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
		return nil
	}
	if err != nil {
		return err
	}
	search, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.DiscoverySearch, error) {
		return model.Query[models.DiscoverySearch]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.SearchID).
			Scope(models.LiveDiscoverySearches).First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	tenant, _, err := tenancy.Member(ctx, j.WorkspaceID, search.OwnerID)
	if err != nil {
		return nil
	}
	found, err := RunSearch(ctx, tenant, search)
	if errors.Is(err, errBusyDirectory) {
		return err
	}
	return tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		change := map[string]any{"last_run_at": date.Now(ctx), "last_found": len(found), "last_error": nil}
		if err != nil {
			change["last_error"] = clipText(err.Error(), 1024)
		}
		_, err := model.Query[models.DiscoverySearch]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", search.ID).Update(ctx, change)
		return err
	})
}

func RunSearch(ctx context.Context, tenant tenancy.Tenant, search models.DiscoverySearch) ([]models.Discovery, error) {
	listings, err := searchDirectory(ctx, search.Town, search.Keyword)
	if err != nil {
		return nil, errors.Join(err, queueDiscoveredOutreach(ctx, search))
	}
	found, err := recordListings(ctx, tenant, &search.ID, listings, search.SiteFilter)
	if err != nil || !search.AutoAdd {
		return found, err
	}
	var failures []string
	accept := Acceptance{Channel: search.Channel, RequireProblem: search.SiteFilter == models.SitesBroken || search.SiteFilter == models.SitesMissingOrBroken}
	if search.AutoQueue {
		accept.queueSearchID = &search.ID
	}
	for _, discovery := range found {
		_, err := AcceptDiscovery(ctx, tenant, discovery, accept)
		if err != nil {
			failures = append(failures, discovery.Name+": "+err.Error())
		}
	}
	err = queueDiscoveredOutreach(ctx, search)
	if len(failures) > 0 {
		err = errors.Join(err, errors.New(strings.Join(failures[:min(len(failures), 10)], "; ")))
	}
	return found, err
}

func queueDiscoveredOutreach(ctx context.Context, search models.DiscoverySearch) error {
	if !search.AutoAdd || !search.AutoQueue {
		return nil
	}
	ids, err := tenancy.RunValue(ctx, search.WorkspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx, `SELECT id FROM discoveries WHERE workspace_id = ? AND search_id = ? AND outreach_pending ORDER BY id`, search.WorkspaceID, search.ID)
	})
	if err != nil {
		return err
	}
	var failures error
	for _, id := range ids {
		_, err := queue.Dispatch(ctx, DiscoveryOutreachJob{WorkspaceID: search.WorkspaceID, SearchID: search.ID, DiscoveryID: id})
		failures = errors.Join(failures, err)
	}
	return failures
}

type DiscoveryOutreachJob struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	SearchID    uuid.UUID `json:"search_id"`
	DiscoveryID uuid.UUID `json:"discovery_id"`
}

func (DiscoveryOutreachJob) JobName() string { return "outreach.discovery-draft" }

func (DiscoveryOutreachJob) JobOptions() queue.Options {
	return queue.Options{Tries: 4, Timeout: 5 * time.Minute, Backoff: []time.Duration{2 * time.Minute, 10 * time.Minute, time.Hour}, UniqueFor: 15 * time.Minute}
}

func (j DiscoveryOutreachJob) UniqueID() string { return j.DiscoveryID.String() }

func (j DiscoveryOutreachJob) Handle(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	workspace, err := model.Find[models.Workspace](ctx, j.WorkspaceID)
	if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
		return nil
	}
	if err != nil {
		return err
	}
	search, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.DiscoverySearch, error) {
		return model.Query[models.DiscoverySearch]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.SearchID).
			WhereEq("auto_add", true).WhereEq("auto_queue", true).Scope(models.LiveDiscoverySearches).First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	tenant, _, err := tenancy.Member(ctx, j.WorkspaceID, search.OwnerID)
	if err != nil {
		return err
	}
	return tenant.Scope(ctx, func(ctx context.Context) error {
		pending, err := model.Query[models.Discovery]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.DiscoveryID).
			WhereEq("search_id", j.SearchID).WhereEq("outreach_pending", true).LockForUpdate().First(ctx)
		if db.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if pending.CompanyID != nil {
			if err := draftDiscoveredOutreach(ctx, tenant, search, *pending.CompanyID); err != nil {
				return fmt.Errorf("%s: %w", pending.Name, err)
			}
		}
		return model.Update(ctx, &pending, db.Values{"outreach_pending": false})
	})
}

func (j DiscoveryOutreachJob) Failed(ctx context.Context, failure error) error {
	return tenancy.Run(tenancy.Without(ctx), j.WorkspaceID, func(ctx context.Context) error {
		_, err := db.Exec(ctx, `UPDATE discovery_searches SET last_error = ?
            WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL AND auto_add AND auto_queue
                AND EXISTS (SELECT 1 FROM discoveries WHERE workspace_id = ? AND search_id = ? AND id = ? AND outreach_pending)`,
			clipText("Outreach draft: "+failure.Error(), 1024), j.WorkspaceID, j.SearchID, j.WorkspaceID, j.SearchID, j.DiscoveryID)
		return err
	})
}

func draftDiscoveredOutreach(ctx context.Context, tenant tenancy.Tenant, search models.DiscoverySearch, companyID uuid.UUID) error {
	company, err := companyLocked(ctx, tenant.WorkspaceID, companyID, false)
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if company.Phone == nil || company.OutreachOptedOutAt != nil {
		return nil
	}
	if _, ok := models.NormalizePhone(*company.Phone); !ok {
		return nil
	}
	queued, err := model.Query[models.OutreachEntry]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("company_id", companyID).Exists(ctx)
	if err != nil || queued {
		return err
	}
	draft, err := Draft(ctx, tenant, company, false)
	if err != nil {
		return err
	}
	if draft == "" {
		return errors.New("The assistant did not return an outreach draft.")
	}
	requireProblem := search.SiteFilter == models.SitesBroken || search.SiteFilter == models.SitesMissingOrBroken
	_, err = Add(ctx, tenant, QueueInput{CompanyID: companyID, Channel: search.Channel, Draft: draft,
		NeedsSiteProblem: requireProblem && company.Website != nil}, nil, time.Time{})
	return err
}

func clipText(text string, limit int) string {
	runes := []rune(text)
	return string(runes[:min(limit, len(runes))])
}

func SaveSearch(ctx context.Context, tenant tenancy.Tenant, id *uuid.UUID, input models.DiscoverySearch) (models.DiscoverySearch, error) {
	input.Town, input.Keyword = strings.TrimSpace(input.Town), strings.TrimSpace(input.Keyword)
	if input.Town == "" || input.Keyword == "" {
		return input, errors.New("Provide a town and a business keyword.")
	}
	if !slices.Contains(models.SiteFilters, input.SiteFilter) {
		input.SiteFilter = models.SitesAny
	}
	if input.Channel != models.ChannelSMS {
		input.Channel = models.ChannelWhatsApp
	}
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.DiscoverySearch, error) {
		now := date.Now(ctx)
		values := map[string]any{"town": input.Town, "keyword": input.Keyword, "every_days": input.EveryDays, "site_filter": input.SiteFilter,
			"auto_add": input.AutoAdd, "auto_queue": input.AutoAdd && input.AutoQueue, "channel": input.Channel}
		if id == nil {
			search := models.DiscoverySearch{WorkspaceID: tenant.WorkspaceID, OwnerID: tenant.UserID, Town: input.Town, Keyword: input.Keyword,
				EveryDays: input.EveryDays, SiteFilter: input.SiteFilter, AutoAdd: input.AutoAdd, AutoQueue: input.AutoAdd && input.AutoQueue,
				Channel: input.Channel, NextRunAt: now.AddDate(0, 0, int(input.EveryDays))}
			return search, model.Create(ctx, &search)
		}
		search, err := model.Query[models.DiscoverySearch]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", *id).
			Scope(models.LiveDiscoverySearches).LockForUpdate().First(ctx)
		if err != nil {
			return search, err
		}
		if search.OwnerID != tenant.UserID && tenant.RequireManager() != nil {
			return search, errors.New("Only the person who saved this search or a manager can change it.")
		}
		values["next_run_at"] = now.AddDate(0, 0, int(input.EveryDays))
		return search, model.Update(ctx, &search, values)
	})
}
