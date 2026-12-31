package status

import (
	"net/http"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/web"

	"app/services"
)

type State = services.StatusState

const (
	Operational State = services.StatusOperational
	Degraded    State = services.StatusDegraded
	Outage      State = services.StatusOutage
)

type Component = services.StatusComponent
type Sample = services.StatusSample

type RangeOption struct {
	Key    string
	Label  string
	Active bool
}

type Report struct {
	Status           State         `json:"status"`
	OK               bool          `json:"ok"`
	Headline         string        `json:"headline"`
	Summary          string        `json:"summary"`
	App              string        `json:"app"`
	CheckedAt        string        `json:"checked_at"`
	CheckedHuman     string        `json:"-"`
	OperationalCount int           `json:"-"`
	TotalCount       int           `json:"-"`
	Range            string        `json:"-"`
	RangeLabel       string        `json:"-"`
	HistoryTitle     string        `json:"-"`
	RecordedLabel    string        `json:"-"`
	HasEmptyBars     bool          `json:"-"`
	RangeOptions     []RangeOption `json:"-"`
	SampleCount      int           `json:"-"`
	UptimePercent    string        `json:"-"`
	Components       []Component   `json:"components"`
	History          []Sample      `json:"-"`
}

func Show(r *web.Request) *web.Response {
	appName := config.From(r).App.Name
	if appName == "" || appName == "Laravel" {
		appName = "Noria CRM"
	}

	requestedRange := services.ParseStatusRange(r.URL.Query().Get("range"))
	snap := services.CollectStatusForRange(r, requestedRange)

	httpStatus := http.StatusOK
	headline := "All Systems Operational"
	summary := "All core services are running normally."
	switch snap.Status {
	case Outage:
		httpStatus = http.StatusServiceUnavailable
		headline = "Service Disruption"
		summary = "One or more critical services are currently unavailable."
	case Degraded:
		headline = "Partial Service Degradation"
		summary = "Core services are up, though some components are experiencing issues."
	}

	activeRange := string(snap.History.Range)
	rangeOptions := []RangeOption{
		{Key: string(services.StatusRange1H), Label: "1h", Active: activeRange == string(services.StatusRange1H)},
		{Key: string(services.StatusRange24H), Label: "24h", Active: activeRange == string(services.StatusRange24H)},
		{Key: string(services.StatusRange7D), Label: "7d", Active: activeRange == string(services.StatusRange7D)},
		{Key: string(services.StatusRange30D), Label: "30d", Active: activeRange == string(services.StatusRange30D)},
	}

	report := Report{
		Status:           snap.Status,
		OK:               snap.Status == Operational,
		Headline:         headline,
		Summary:          summary,
		App:              appName,
		CheckedAt:        snap.CheckedAt.UTC().Format(time.RFC3339),
		CheckedHuman:     snap.CheckedAt.UTC().Format("2 Jan 2006, 15:04:05 UTC"),
		OperationalCount: snap.OperationalCount,
		TotalCount:       snap.TotalCount,
		Range:            activeRange,
		RangeLabel:       snap.History.RangeLabel,
		HistoryTitle:     snap.History.Title,
		RecordedLabel:    snap.History.RecordedLabel,
		HasEmptyBars:     snap.History.RecordedSlots < snap.History.TotalSlots,
		RangeOptions:     rangeOptions,
		SampleCount:      snap.History.SampleCount,
		UptimePercent:    snap.History.UptimePercent,
		Components:       snap.Components,
		History:          snap.History.Bars,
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
