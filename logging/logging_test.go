package logging

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"go.laravel.com/config"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type fakeCloudWatch struct {
	mu     sync.Mutex
	groups []string
	stream []string
	events map[string][]string
	putErr error
}

func (f *fakeCloudWatch) CreateLogGroup(_ context.Context, in *cloudwatchlogs.CreateLogGroupInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogGroupOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups = append(f.groups, *in.LogGroupName)
	return &cloudwatchlogs.CreateLogGroupOutput{}, nil
}

func (f *fakeCloudWatch) PutRetentionPolicy(context.Context, *cloudwatchlogs.PutRetentionPolicyInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutRetentionPolicyOutput, error) {
	return &cloudwatchlogs.PutRetentionPolicyOutput{}, nil
}

func (f *fakeCloudWatch) CreateLogStream(_ context.Context, in *cloudwatchlogs.CreateLogStreamInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogStreamOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stream = append(f.stream, *in.LogStreamName)
	return &cloudwatchlogs.CreateLogStreamOutput{}, nil
}

func (f *fakeCloudWatch) PutLogEvents(_ context.Context, in *cloudwatchlogs.PutLogEventsInput, _ ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutLogEventsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.putErr != nil {
		return nil, f.putErr
	}
	if f.events == nil {
		f.events = map[string][]string{}
	}
	for _, event := range in.LogEvents {
		f.events[*in.LogStreamName] = append(f.events[*in.LogStreamName], *event.Message)
	}
	return &cloudwatchlogs.PutLogEventsOutput{}, nil
}

func TestCloudWatchWriterBatchesAndCloses(t *testing.T) {
	fake := &fakeCloudWatch{}
	writer, err := newWriter(context.Background(), fake, WriterConfig{Group: "tally", RetentionDays: 180})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = writer.Write([]byte(`{"level":"INFO","msg":"request completed"}` + "\n"))
	_, _ = writer.Write([]byte(`{"level":"ERROR","msg":"submission failed"}` + "\n"))
	if err := writer.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(fake.groups) != 1 || fake.groups[0] != "tally" {
		t.Fatalf("log group was not created: %v", fake.groups)
	}
	foundError, foundLog := false, false
	for stream, events := range fake.events {
		for _, event := range events {
			if strings.HasPrefix(stream, "errors-") && strings.Contains(event, "submission failed") {
				foundError = true
			}
			if strings.HasPrefix(stream, "logger-") && strings.Contains(event, "request completed") {
				foundLog = true
			}
		}
	}
	if !foundError || !foundLog {
		t.Fatalf("events were not sent to the expected streams: %v", fake.events)
	}
}

func TestCloudWatchWriterFallsBackWhenDeliveryFails(t *testing.T) {
	fake := &fakeCloudWatch{putErr: errors.New("denied")}
	var notices, fallback bytes.Buffer
	writer, err := newWriter(context.Background(), fake, WriterConfig{Group: "tally", Notices: &notices, Fallback: &fallback})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = writer.Write([]byte(`{"level":"ERROR","msg":"important failure"}` + "\n"))
	if err := writer.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(notices.String(), "logging.cloudwatch.delivery_failed") {
		t.Fatalf("missing delivery failure notice: %q", notices.String())
	}
	if !strings.Contains(fallback.String(), "important failure") {
		t.Fatalf("missing fallback event: %q", fallback.String())
	}
}

func TestLogHandlerValidatesCloudWatchAndRedacts(t *testing.T) {
	if _, err := Handler(slog.NewJSONHandler(io.Discard, nil), config.NewEnv(map[string]string{"LOG_DESTINATIONS": "cloudwatch"})); err == nil {
		t.Fatal("cloudwatch without a log group should fail startup")
	}
	var output bytes.Buffer
	handler, err := Handler(slog.NewJSONHandler(&output, nil), config.NewEnv(map[string]string{"LOG_DESTINATIONS": "stderr"}))
	if err != nil {
		t.Fatal(err)
	}
	slog.New(handler).Info("sign-in", "email", "agent@example.com", "token", "secret-value", "phone", "0712345678")
	logged := output.String()
	for _, leaked := range []string{"agent@example.com", "secret-value", "0712345678"} {
		if strings.Contains(logged, leaked) {
			t.Fatalf("log leaked %q: %s", leaked, logged)
		}
	}
}

func TestCloudWatchHandlerIncludesTraceIDsAndRedacts(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()
	sc := span.SpanContext()

	var cwBuf bytes.Buffer
	handler := cloudWatchHandler(slog.NewJSONHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelInfo}), CloudWatchFormat{}, func(_ string, _ int64, msg string) { cwBuf.WriteString(msg) })
	slog.New(handler).InfoContext(ctx, "sign-in", "email", "agent@example.com", "phone", "0712345678")

	logged := cwBuf.String()
	if !strings.Contains(logged, sc.TraceID().String()) {
		t.Fatalf("cloudwatch log missing trace_id %q: %s", sc.TraceID().String(), logged)
	}
	if !strings.Contains(logged, sc.SpanID().String()) {
		t.Fatalf("cloudwatch log missing span_id %q: %s", sc.SpanID().String(), logged)
	}
	for _, leaked := range []string{"agent@example.com", "0712345678"} {
		if strings.Contains(logged, leaked) {
			t.Fatalf("cloudwatch log leaked %q: %s", leaked, logged)
		}
	}
}
