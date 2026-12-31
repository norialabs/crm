package feature_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"app/handlers/status"
	"app/services"
	"app/tests"
)

func TestStatusPageServesHTMLAndJSONOnUpAndStatus(t *testing.T) {
	client := tests.New(t)

	for _, path := range []string{"/up", "/status"} {
		res := client.Get(path).AssertOK()
		if !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
			t.Errorf("%s Cache-Control = %q, want no-store", path, res.Header.Get("Cache-Control"))
		}
		if !strings.Contains(res.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s Content-Type = %q, want text/html", path, res.Header.Get("Content-Type"))
		}
		for _, want := range []string{
			"All Systems Operational",
			"Noria CRM",
			"Web application &amp; API",
			"Core data",
			"Platform performance",
			"Automations &amp; background tasks",
			"Files &amp; documents",
		} {
			if !strings.Contains(res.Body, want) {
				t.Errorf("%s HTML missing %q", path, want)
			}
		}
		for _, secret := range []string{"PostgreSQL", "rate limiting", "MCP", "uptime_seconds", "latency_ms", "Instance uptime"} {
			if strings.Contains(res.Body, secret) {
				t.Errorf("%s HTML must not disclose %q", path, secret)
			}
		}

		client.Head(path).AssertOK()

		jsonRes := client.GetJSON(path).AssertOK()
		for _, secret := range []string{"PostgreSQL", "rate limiting", "MCP", "uptime_seconds", "latency_ms", "duration_ms", "history"} {
			if strings.Contains(jsonRes.Body, secret) {
				t.Errorf("%s JSON must not disclose %q", path, secret)
			}
		}
		report := jsonRes.JSON[status.Report]()
		if report.Status != status.Operational || !report.OK {
			t.Errorf("%s JSON status = %q (ok=%v), want operational/true", path, report.Status, report.OK)
		}
		if len(report.Components) != 5 {
			t.Errorf("%s JSON components = %d, want 5", path, len(report.Components))
		}

		queryReport := client.Get(path + "?format=json").AssertOK().JSON[status.Report]()
		if queryReport.Status != status.Operational || !queryReport.OK {
			t.Errorf("%s?format=json status = %q (ok=%v), want operational/true", path, queryReport.Status, queryReport.OK)
		}
	}
}

func TestStatusReportsDegradedWhenJobsAreDelayed(t *testing.T) {
	client := tests.New(t)
	now := date.Now(client.Context()).UTC()

	err := db.Table("jobs").Insert(client.Context(), db.Values{
		"queue":        "default",
		"payload":      "{}",
		"attempts":     0,
		"available_at": now.Add(-30 * time.Minute),
		"created_at":   now.Add(-30 * time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/up", "/status"} {
		res := client.Get(path).AssertOK()
		for _, want := range []string{
			"Partial Service Degradation",
			"Background tasks are experiencing delays",
		} {
			if !strings.Contains(res.Body, want) {
				t.Errorf("%s HTML missing %q", path, want)
			}
		}

		report := client.GetJSON(path).AssertOK().JSON[status.Report]()
		if report.Status != status.Degraded || report.OK {
			t.Errorf("%s JSON status = %q (ok=%v), want degraded/false", path, report.Status, report.OK)
		}
		var found bool
		for _, component := range report.Components {
			if component.ID == "jobs" {
				found = true
				if component.Status != status.Degraded || component.Detail != "Background tasks are experiencing delays" {
					t.Errorf("%s jobs component = %+v, want degraded delay message", path, component)
				}
			}
		}
		if !found {
			t.Errorf("%s missing jobs component", path)
		}
	}
}

func TestStatusAllowsLocalProxyHealthChecksInProduction(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"APP_ENV": "production",
		"APP_URL": "https://crm.noria.co.ke",
	}))

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/up"},
		{http.MethodHead, "/up"},
		{http.MethodGet, "/status"},
	} {
		client.Do(httptest.NewRequest(tc.method, "http://127.0.0.1:8700"+tc.path, nil)).AssertOK()
	}

	client.Do(httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8700/login", nil)).AssertStatus(http.StatusBadRequest)
}

func seedStatusSample(t *testing.T, client *laraveltest.Client, at time.Time, status services.StatusState) {
	t.Helper()
	if err := services.UpsertStatusSample(client.Context(), at, status, []services.StatusComponent{
		{ID: "web", Name: "Web application & API", Status: status, Label: string(status)},
	}); err != nil {
		t.Fatalf("insert status sample at %s: %v", at, err)
	}
}

func TestStatusHistoryDefaultsToLastHourWithMinuteResolution(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	now := date.Now(ctx).UTC()
	endMin := now.Truncate(time.Minute)

	seedStatusSample(t, client, endMin.AddDate(0, 0, -20), services.StatusOutage)
	seedStatusSample(t, client, endMin.Add(-10*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endMin.Add(-9*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endMin.Add(-5*time.Minute), services.StatusDegraded)
	seedStatusSample(t, client, endMin.Add(-2*time.Minute), services.StatusOutage)

	for _, path := range []string{"/status", "/status?range=bogus"} {
		res := client.Get(path).AssertOK()
		for _, want := range []string{
			"bars bars-1h",
			"href=\"?range=1h\" aria-current=\"true\"",
			"Last 60 minutes (1 bar per minute, UTC)",
			"5 / 60 minutes recorded",
			"80.0%",
			"Last 60m - 5 checks",
			"Operational (1 check)",
			"Degraded performance (1/1 check degraded)",
			"Service disruption (1/1 check disrupted)",
			">No data</span>",
		} {
			if !strings.Contains(res.Body, want) {
				t.Errorf("GET %s HTML missing %q", path, want)
			}
		}
	}

	snap := services.CollectStatus(ctx)
	if snap.History.Range != services.StatusRange1H {
		t.Fatalf("default range = %q, want %q", snap.History.Range, services.StatusRange1H)
	}
	if len(snap.History.Bars) != 60 {
		t.Fatalf("history bars = %d, want 60", len(snap.History.Bars))
	}
	if snap.History.Bars[49].Status != services.StatusOperational || snap.History.Bars[49].Empty {
		t.Errorf("bar[49] (-10m) = %+v, want operational", snap.History.Bars[49])
	}
	if snap.History.Bars[54].Status != services.StatusDegraded || snap.History.Bars[54].Empty {
		t.Errorf("bar[54] (-5m) = %+v, want degraded", snap.History.Bars[54])
	}
	if snap.History.Bars[57].Status != services.StatusOutage || snap.History.Bars[57].Empty {
		t.Errorf("bar[57] (-2m) = %+v, want outage", snap.History.Bars[57])
	}
	if !snap.History.Bars[58].Empty {
		t.Errorf("bar[58] (-1m) = %+v, want empty gap", snap.History.Bars[58])
	}
	if snap.History.RecordedSlots != 5 || snap.History.SampleCount != 5 {
		t.Errorf("recorded=%d samples=%d, want 5/5", snap.History.RecordedSlots, snap.History.SampleCount)
	}
}

func TestStatusHistoryRangeSwitcherSupports24H7DAnd30D(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	now := date.Now(ctx).UTC()
	endHour := now.Truncate(time.Hour)

	seedStatusSample(t, client, endHour.AddDate(0, 0, -32), services.StatusOutage)
	seedStatusSample(t, client, endHour.Add(-10*time.Hour).Add(5*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endHour.Add(-10*time.Hour).Add(6*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endHour.Add(-5*time.Hour).Add(1*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endHour.Add(-5*time.Hour).Add(2*time.Minute), services.StatusDegraded)
	seedStatusSample(t, client, endHour.Add(-2*time.Hour).Add(10*time.Minute), services.StatusOperational)
	seedStatusSample(t, client, endHour.Add(-2*time.Hour).Add(11*time.Minute), services.StatusOutage)

	if got := services.CollectStatus(ctx).History.Range; got != services.StatusRange1H {
		t.Fatalf("default range = %q, want 1h", got)
	}

	res24 := client.Get("/status?range=24h").AssertOK()
	for _, want := range []string{
		"bars bars-24h",
		"href=\"?range=24h\" aria-current=\"true\"",
		"Last 24 hours (1 bar per hour, UTC)",
		"4 / 24 hours recorded",
		"85.7%",
		"Last 24h - 7 checks",
		"Operational (2 checks)",
		"Degraded performance (1/2 checks degraded)",
		"Service disruption (1/2 checks disrupted)",
		">No data</span>",
	} {
		if !strings.Contains(res24.Body, want) {
			t.Errorf("GET /status?range=24h HTML missing %q", want)
		}
	}

	snap24 := services.CollectStatusForRange(ctx, services.StatusRange24H)
	if len(snap24.History.Bars) != 24 {
		t.Fatalf("24h bars = %d, want 24", len(snap24.History.Bars))
	}
	if snap24.History.Bars[13].Status != services.StatusOperational || snap24.History.Bars[13].Empty {
		t.Errorf("bar[13] (-10h) = %+v, want operational", snap24.History.Bars[13])
	}
	if snap24.History.Bars[18].Status != services.StatusDegraded || snap24.History.Bars[18].Empty {
		t.Errorf("bar[18] (-5h) = %+v, want degraded", snap24.History.Bars[18])
	}
	if snap24.History.Bars[21].Status != services.StatusOutage || snap24.History.Bars[21].Empty {
		t.Errorf("bar[21] (-2h) = %+v, want outage", snap24.History.Bars[21])
	}
	if !snap24.History.Bars[22].Empty {
		t.Errorf("bar[22] (-1h) = %+v, want empty gap", snap24.History.Bars[22])
	}
	if snap24.History.SampleCount != 7 {
		t.Errorf("SampleCount = %d, want 7", snap24.History.SampleCount)
	}

	res7 := client.Get("/status?range=7d").AssertOK()
	if !strings.Contains(res7.Body, "bars bars-7d") || !strings.Contains(res7.Body, "href=\"?range=7d\" aria-current=\"true\"") {
		t.Errorf("GET /status?range=7d missing active 7d view markers")
	}
	snap7 := services.CollectStatusForRange(ctx, services.StatusRange7D)
	if len(snap7.History.Bars) != 28 {
		t.Errorf("7d bars = %d, want 28", len(snap7.History.Bars))
	}
	snap30 := services.CollectStatusForRange(ctx, services.StatusRange30D)
	if len(snap30.History.Bars) != 30 || snap30.History.SampleCount != 7 {
		t.Errorf("30d bars=%d samples=%d, want 30/7 (32d-old outage excluded)", len(snap30.History.Bars), snap30.History.SampleCount)
	}

	jsonRes := client.Get("/status?range=24h&format=json").AssertOK()
	for _, secret := range []string{"history", "bars", "range_options", "recorded_label"} {
		if strings.Contains(jsonRes.Body, secret) {
			t.Errorf("JSON response must not disclose %q", secret)
		}
	}
}

func TestStatusHistoryHidesNoDataLegendWhenFullyPopulated(t *testing.T) {
	client := tests.New(t)
	now := date.Now(client.Context()).UTC()
	endHour := now.Truncate(time.Hour)

	for i := range 24 {
		seedStatusSample(t, client, endHour.Add(-time.Duration(i)*time.Hour).Add(5*time.Minute), services.StatusOperational)
	}

	res := client.Get("/status?range=24h").AssertOK()
	if !strings.Contains(res.Body, "24 / 24 hours recorded") {
		t.Errorf("GET /status?range=24h missing 24 / 24 hours recorded")
	}
	if strings.Contains(res.Body, ">No data</span>") {
		t.Errorf("GET /status?range=24h must hide No data legend when all slots are recorded")
	}
}

func TestRecordStatusSampleUpsertsWorstSeverityInSameMinute(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	now := date.Now(ctx).UTC()
	bucket := now.Truncate(time.Minute)

	if err := services.UpsertStatusSample(ctx, bucket.Add(5*time.Second), services.StatusDegraded, []services.StatusComponent{
		{ID: "cache", Name: "Platform performance", Status: services.StatusDegraded, Label: "Degraded performance"},
	}); err != nil {
		t.Fatalf("seed degraded sample: %v", err)
	}
	if err := services.RecordStatusSample(ctx); err != nil {
		t.Fatalf("RecordStatusSample: %v", err)
	}

	got, err := db.SelectOne[string](ctx, `SELECT status FROM status_samples WHERE bucket_at = ?`, bucket)
	if err != nil {
		t.Fatalf("read status sample: %v", err)
	}
	if got != string(services.StatusDegraded) {
		t.Fatalf("status after operational probe in same minute = %q, want degraded", got)
	}

	if err := services.UpsertStatusSample(ctx, bucket.Add(30*time.Second), services.StatusOutage, []services.StatusComponent{
		{ID: "data", Name: "Core data", Status: services.StatusOutage, Label: "Service disruption"},
	}); err != nil {
		t.Fatalf("upsert outage sample: %v", err)
	}
	got, err = db.SelectOne[string](ctx, `SELECT status FROM status_samples WHERE bucket_at = ?`, bucket)
	if err != nil {
		t.Fatalf("read escalated status sample: %v", err)
	}
	if got != string(services.StatusOutage) {
		t.Fatalf("status after outage upsert in same minute = %q, want outage", got)
	}

	count, err := db.SelectOne[int64](ctx, `SELECT count(*) FROM status_samples WHERE bucket_at = ?`, bucket)
	if err != nil {
		t.Fatalf("count status samples: %v", err)
	}
	if count != 1 {
		t.Fatalf("row count for minute bucket = %d, want 1", count)
	}
}

func TestPruneStatusSamplesRemovesOldRows(t *testing.T) {
	client := tests.New(t)
	ctx := client.Context()
	now := date.Now(ctx).UTC()

	oldAt := now.AddDate(0, 0, -31).Truncate(time.Minute)
	recentAt := now.AddDate(0, 0, -5).Truncate(time.Minute)

	for _, at := range []time.Time{oldAt, recentAt} {
		if err := services.UpsertStatusSample(ctx, at, services.StatusOperational, []services.StatusComponent{
			{ID: "web", Name: "Web application & API", Status: services.StatusOperational, Label: "Operational"},
		}); err != nil {
			t.Fatalf("seed sample at %s: %v", at, err)
		}
	}

	if err := services.PruneStatusSamples(ctx); err != nil {
		t.Fatalf("PruneStatusSamples: %v", err)
	}

	oldCount, err := db.SelectOne[int64](ctx, `SELECT count(*) FROM status_samples WHERE bucket_at = ?`, oldAt)
	if err != nil {
		t.Fatalf("count old sample: %v", err)
	}
	if oldCount != 0 {
		t.Fatalf("expected old status sample to be pruned, got %d", oldCount)
	}
	recentCount, err := db.SelectOne[int64](ctx, `SELECT count(*) FROM status_samples WHERE bucket_at = ?`, recentAt)
	if err != nil {
		t.Fatalf("count recent sample: %v", err)
	}
	if recentCount != 1 {
		t.Fatalf("expected recent status sample to remain, got %d", recentCount)
	}
}
