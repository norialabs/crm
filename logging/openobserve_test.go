package logging

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.laravel.com/config"
)

func TestOpenObserveLogger(t *testing.T) {
	records := make(chan map[string]any, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != "test" || password != "secret" || r.URL.Path != "/api/default/applications/_json" {
			t.Error("unexpected OpenObserve request")
		}
		var batch []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
			return
		}
		for _, record := range batch {
			records <- record
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": []map[string]int{{"successful": len(batch)}}})
	}))
	defer server.Close()
	env := config.NewEnv(map[string]string{
		"LOG_DESTINATIONS":     "stderr,openobserve",
		"OPENOBSERVE_URL":      server.URL,
		"OPENOBSERVE_USER":     "test",
		"OPENOBSERVE_PASSWORD": "secret",
	})
	var local bytes.Buffer
	handler, err := Handler(slog.NewJSONHandler(&local, &slog.HandlerOptions{Level: slog.LevelInfo}), env)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(handler).With("token", "private-value")
	logger.Debug("filtered")
	logger.Info("test event", "request_id", "test-id", "request_id", "test-id", "path", "/api/hooks/daraja/workspace/private-token")
	logger.Error("request failed")
	CloseOpenObserve()
	if len(records) != 2 || !strings.Contains(local.String(), "test event") {
		t.Fatal("expected one record at both destinations")
	}
	record := <-records
	body, ok := record["body"].(string)
	if !ok || !strings.Contains(body, "test event") || !strings.Contains(body, "test-id") ||
		strings.Contains(body, "private-value") || strings.Contains(body, "private-token") {
		t.Fatal("missing structured body or unredacted test data")
	}
	var cloudRecord map[string]any
	if err := json.Unmarshal([]byte(body), &cloudRecord); err != nil {
		t.Fatal(err)
	}
	if record["log_stream"] == "" || record["log_group"] == "" {
		t.Fatal("missing log group or stream")
	}
	if cloudRecord["msg"] != "test event" || cloudRecord["level"] != "INFO" || cloudRecord["request_id"] != "test-id" {
		t.Fatal("expected the CloudWatch record format")
	}
	if !strings.HasPrefix(record["log_stream"].(string), "logger-") {
		t.Fatal("CRM stream mismatch")
	}
	if record["path"] != "/api/hooks/daraja/[redacted]" {
		t.Fatal("callback path leaked a secret")
	}
	failure := <-records
	if !strings.HasPrefix(failure["log_stream"].(string), "errors-") {
		t.Fatal("error stream mismatch")
	}
	if body, ok := failure["body"].(string); !ok || !strings.Contains(body, "TestOpenObserveLogger") {
		t.Fatal("error body missing its stack")
	}
	if stack, ok := failure["stack"].(string); !ok || !strings.Contains(stack, "TestOpenObserveLogger") {
		t.Fatal("missing error call stack")
	}
	if record["message"] != "test event" || record["service"] != "crm" || record["level"] != "INFO" || record["request_id"] != "test-id" || record["token"] == "private-value" {
		t.Fatalf("unexpected record %v", record)
	}
}

func TestOpenObserveMatchesCloudWatchBytes(t *testing.T) {
	records := make(chan map[string]any, 1)
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var batch []map[string]any
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
			return
		}
		records <- batch[0]
		_, _ = w.Write([]byte(`{"status":[{"successful":1}]}`))
	}))
	defer server.Close()
	observe, err := newOpenObserveWriter(config.NewEnv(map[string]string{
		"LOG_DESTINATIONS": "openobserve", "OPENOBSERVE_URL": server.URL,
		"OPENOBSERVE_USER": "test", "OPENOBSERVE_PASSWORD": "secret",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var cloud bytes.Buffer
	handler := cloudWatchHandler(slog.NewJSONHandler(io.Discard, nil), CloudWatchFormat{}, func(stream string, timestamp int64, msg string) {
		cloud.WriteString(msg)
		observe.enqueue(stream, timestamp, msg)
	})
	slog.New(handler).Info("transaction.completed", "reference", "TX-1")
	CloseOpenObserve()
	if len(records) != 1 {
		t.Fatal("missing OpenObserve record")
	}
	record := <-records
	if record["body"] != strings.TrimSpace(cloud.String()) || !strings.HasPrefix(record["log_stream"].(string), "transactions-") {
		t.Fatal("OpenObserve and CloudWatch records differ")
	}
}
