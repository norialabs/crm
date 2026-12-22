package status

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

type State string

const (
	Operational State = "operational"
	Degraded    State = "degraded"
	Outage      State = "outage"
)

const (
	maxHistory    = 48
	probeTimeout  = 2 * time.Second
	queueLagLimit = 15 * time.Minute
	historyKey    = "status:history"
	historyTTL    = 2 * time.Hour
)

type Component struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      State  `json:"status"`
	Label       string `json:"label"`
	Detail      string `json:"detail,omitempty"`
}

type Sample struct {
	At     string
	Status State
	Label  string
	Empty  bool
}

type Report struct {
	Status           State       `json:"status"`
	OK               bool        `json:"ok"`
	Headline         string      `json:"headline"`
	Summary          string      `json:"summary"`
	App              string      `json:"app"`
	CheckedAt        string      `json:"checked_at"`
	CheckedHuman     string      `json:"-"`
	OperationalCount int         `json:"-"`
	TotalCount       int         `json:"-"`
	SampleCount      int         `json:"-"`
	UptimePercent    string      `json:"-"`
	Components       []Component `json:"components"`
	History          []Sample    `json:"-"`
}

type recordedSample struct {
	Minute time.Time `json:"minute"`
	Status State     `json:"status"`
}

var (
	histMu  sync.Mutex
	history []recordedSample
)

func Show(r *web.Request) *web.Response {
	now := date.Now(r).UTC()
	appName := config.From(r).App.Name
	if appName == "" || appName == "Laravel" {
		appName = "Noria CRM"
	}

	components := make([]Component, 5)
	components[0] = Component{
		ID:          "web",
		Name:        "Web application & API",
		Description: "App interface, API, and integrations",
		Status:      Operational,
		Label:       labelFor(Operational),
	}

	var wg sync.WaitGroup
	wg.Add(3)

	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(r, probeTimeout)
		defer cancel()

		_, err := db.SelectOne[int](ctx, "SELECT 1")
		if err != nil {
			components[1] = Component{
				ID:          "data",
				Name:        "Core data",
				Description: "Workspaces, records, and accounts",
				Status:      Outage,
				Label:       labelFor(Outage),
				Detail:      "Core data services are temporarily unavailable",
			}
			components[3] = Component{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      Outage,
				Label:       labelFor(Outage),
				Detail:      "Temporarily unavailable",
			}
			return
		}

		components[1] = Component{
			ID:          "data",
			Name:        "Core data",
			Description: "Workspaces, records, and accounts",
			Status:      Operational,
			Label:       labelFor(Operational),
		}

		qCtx, qCancel := context.WithTimeout(r, probeTimeout)
		defer qCancel()

		delayed, qErr := db.SelectOne[int64](qCtx,
			"SELECT count(*)::bigint FROM jobs WHERE reserved_at IS NULL AND available_at < ?",
			now.Add(-queueLagLimit),
		)
		switch {
		case qErr != nil:
			components[3] = Component{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      Degraded,
				Label:       labelFor(Degraded),
				Detail:      "Unable to verify background task status",
			}
		case delayed > 0:
			components[3] = Component{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      Degraded,
				Label:       labelFor(Degraded),
				Detail:      "Background tasks are experiencing delays",
			}
		default:
			components[3] = Component{
				ID:          "jobs",
				Name:        "Automations & background tasks",
				Description: "Scheduled tasks, imports, and notifications",
				Status:      Operational,
				Label:       labelFor(Operational),
			}
		}
	}()

	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(r, probeTimeout)
		defer cancel()

		_, err := cache.Has(ctx, "status:probe")
		if err != nil {
			components[2] = Component{
				ID:          "cache",
				Name:        "Platform performance",
				Description: "Caching and fast lookups",
				Status:      Degraded,
				Label:       labelFor(Degraded),
				Detail:      "Some requests may be slower than usual",
			}
			return
		}
		components[2] = Component{
			ID:          "cache",
			Name:        "Platform performance",
			Description: "Caching and fast lookups",
			Status:      Operational,
			Label:       labelFor(Operational),
		}
	}()

	go func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(r, probeTimeout)
		defer cancel()

		_, err := storage.Exists(ctx, ".status-probe")
		if err != nil {
			components[4] = Component{
				ID:          "files",
				Name:        "Files & documents",
				Description: "Attachments, quotes, and logos",
				Status:      Degraded,
				Label:       labelFor(Degraded),
				Detail:      "File access is temporarily degraded",
			}
			return
		}
		components[4] = Component{
			ID:          "files",
			Name:        "Files & documents",
			Description: "Attachments, quotes, and logos",
			Status:      Operational,
			Label:       labelFor(Operational),
		}
	}()

	wg.Wait()

	overall := Operational
	operationalCount := 0
	for _, component := range components {
		if component.Status == Operational {
			operationalCount++
		}
		if component.Status == Outage {
			overall = Outage
			continue
		}
		if component.Status == Degraded && overall != Outage {
			overall = Degraded
		}
	}

	httpStatus := http.StatusOK
	headline := "All Systems Operational"
	summary := "All core services are running normally."
	switch overall {
	case Outage:
		httpStatus = http.StatusServiceUnavailable
		headline = "Service Disruption"
		summary = "One or more critical services are currently unavailable."
	case Degraded:
		headline = "Partial Service Degradation"
		summary = "Core services are up, though some components are experiencing issues."
	}

	samples, sampleCount, uptimePct := recordSample(r, now, overall)

	report := Report{
		Status:           overall,
		OK:               overall == Operational,
		Headline:         headline,
		Summary:          summary,
		App:              appName,
		CheckedAt:        now.Format(time.RFC3339),
		CheckedHuman:     now.Format("2 Jan 2006, 15:04:05 UTC"),
		OperationalCount: operationalCount,
		TotalCount:       len(components),
		SampleCount:      sampleCount,
		UptimePercent:    uptimePct,
		Components:       components,
		History:          samples,
	}

	var res *web.Response
	if r.WantsJSON() || r.URL.Query().Get("format") == "json" {
		res = web.JSON(report)
	} else {
		res = web.View("status", report)
	}

	return res.
		WithStatus(httpStatus).
		WithHeader("Cache-Control", "no-store, no-cache, must-revalidate").
		WithHeader("X-Content-Type-Options", "nosniff")
}

func recordSample(ctx context.Context, now time.Time, status State) ([]Sample, int, string) {
	minute := now.UTC().Truncate(time.Minute)

	histMu.Lock()
	defer histMu.Unlock()

	cacheCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	current := history
	if shared, found, err := cache.Get[[]recordedSample](cacheCtx, historyKey); err == nil && found && len(shared) > 0 {
		current = shared
	}

	if n := len(current); n > 0 && current[n-1].Minute.Equal(minute) {
		if severity(status) >= severity(current[n-1].Status) {
			current[n-1].Status = status
		}
	} else {
		current = append(current, recordedSample{Minute: minute, Status: status})
		if len(current) > maxHistory {
			current = current[len(current)-maxHistory:]
		}
	}

	history = current
	_ = cache.Put(cacheCtx, historyKey, current, historyTTL)

	recorded := len(current)
	healthy := 0
	for _, entry := range current {
		if entry.Status != Outage {
			healthy++
		}
	}
	pct := "100.0%"
	if recorded > 0 {
		pct = fmt.Sprintf("%.1f%%", float64(healthy)*100/float64(recorded))
	}

	out := make([]Sample, maxHistory)
	pad := maxHistory - recorded
	for i := range pad {
		slotTime := minute.Add(-time.Duration(maxHistory-1-i) * time.Minute)
		out[i] = Sample{
			At:    slotTime.Format("15:04 UTC"),
			Label: "No data yet",
			Empty: true,
		}
	}
	for i, entry := range current {
		out[pad+i] = Sample{
			At:     entry.Minute.Format("15:04 UTC"),
			Status: entry.Status,
			Label:  labelFor(entry.Status),
		}
	}

	return out, recorded, pct
}

func severity(s State) int {
	switch s {
	case Outage:
		return 2
	case Degraded:
		return 1
	default:
		return 0
	}
}

func labelFor(s State) string {
	switch s {
	case Outage:
		return "Service disruption"
	case Degraded:
		return "Degraded performance"
	default:
		return "Operational"
	}
}
