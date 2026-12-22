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
