package logging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/httpclient"
)

type openObserveEvent struct {
	body      json.RawMessage
	stream    string
	timestamp int64
}

type openObserveWriter struct {
	client      *httpclient.Client
	endpoint    string
	group       string
	environment string
	mu          sync.Mutex
	closed      bool
	records     chan openObserveEvent
	done        chan struct{}
}

var openObserveWriters struct {
	sync.Mutex
	active []*openObserveWriter
}

func newOpenObserveWriter(env *config.Env) (*openObserveWriter, error) {
	if !slices.Contains(env.List("LOG_DESTINATIONS"), "openobserve") {
		return nil, nil
	}
	user, password := env.String("OPENOBSERVE_USER"), env.String("OPENOBSERVE_PASSWORD")
	if user == "" || password == "" {
		return nil, fmt.Errorf("OPENOBSERVE_USER and OPENOBSERVE_PASSWORD are required for OpenObserve logs")
	}
	url := strings.TrimRight(env.String("OPENOBSERVE_URL", "http://127.0.0.1:5080"), "/")
	environment := env.String("APP_ENV", "local")
	w := &openObserveWriter{
		environment: environment,
		group:       env.String("LOG_CLOUDWATCH_GROUP", "crm-"+environment),
		client: httpclient.New(httpclient.Options{}).BasicAuth(user, password).Timeout(2*time.Second).TotalTimeout(4*time.Second).
			Retry(3, 100*time.Millisecond, 300*time.Millisecond).RetryWhen(func(err error, _ int) bool {
			status, ok := errors.AsType[*httpclient.StatusError](err)
			return !ok || !status.Permanent()
		}).
			CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }),
		endpoint: url + "/api/default/applications/_json",
		records:  make(chan openObserveEvent, 256),
		done:     make(chan struct{}),
	}
	openObserveWriters.Lock()
	openObserveWriters.active = append(openObserveWriters.active, w)
	openObserveWriters.Unlock()
	go w.run()
	return w, nil
}

func (w *openObserveWriter) enqueue(stream string, ts int64, message string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		select {
		case w.records <- openObserveEvent{body: []byte(message), stream: stream, timestamp: ts}:
		default:
			fmt.Fprintln(os.Stderr, "OpenObserve queue full, record dropped")
		}
	}
}

func (w *openObserveWriter) run() {
	defer close(w.done)
	for first := range w.records {
		batch := []openObserveEvent{first}
		for range min(len(w.records), 99) {
			batch = append(batch, <-w.records)
		}
		if !w.send(batch) {
			fmt.Fprintf(os.Stderr, "OpenObserve delivery failed for %d records\n", len(batch))
		}
	}
}

func (w *openObserveWriter) send(batch []openObserveEvent) bool {
	type result struct {
		Status []struct {
			Successful int `json:"successful"`
		} `json:"status"`
	}
	records := make([]map[string]any, len(batch))
	for i, record := range batch {
		if err := json.Unmarshal(record.body, &records[i]); err != nil {
			return false
		}
		fields := records[i]
		fields["body"] = string(record.body)
		fields["log_stream"] = record.stream
		fields["_timestamp"] = record.timestamp * 1000
		fields["message"] = fields["msg"]
		fields["service"] = "crm"
		fields["environment"] = w.environment
		fields["log_group"] = w.group
	}
	raw, err := w.client.JSON(records).Post(context.Background(), w.endpoint)
	if err != nil || !raw.Successful() {
		return false
	}
	var response result
	err = json.Unmarshal(raw.Body, &response)
	return err == nil && len(response.Status) == 1 && response.Status[0].Successful == len(batch)
}

func CloseOpenObserve() {
	openObserveWriters.Lock()
	writers := openObserveWriters.active
	openObserveWriters.active = nil
	openObserveWriters.Unlock()
	for _, w := range writers {
		w.mu.Lock()
		w.closed = true
		close(w.records)
		w.mu.Unlock()
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for _, w := range writers {
		select {
		case <-w.done:
		case <-timeout.C:
			return
		}
	}
}
