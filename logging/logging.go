package logging

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs/types"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

const (
	maxEventBytes = 64 * 1024
	maxBatchBytes = 1024 * 1024
	maxBatchCount = 100
)

type WriterConfig struct {
	Region, Group string
	RetentionDays int32
	Notices       io.Writer
	Fallback      io.Writer
}

type api interface {
	CreateLogGroup(context.Context, *cloudwatchlogs.CreateLogGroupInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogGroupOutput, error)
	PutRetentionPolicy(context.Context, *cloudwatchlogs.PutRetentionPolicyInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutRetentionPolicyOutput, error)
	CreateLogStream(context.Context, *cloudwatchlogs.CreateLogStreamInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.CreateLogStreamOutput, error)
	PutLogEvents(context.Context, *cloudwatchlogs.PutLogEventsInput, ...func(*cloudwatchlogs.Options)) (*cloudwatchlogs.PutLogEventsOutput, error)
}

type queuedEvent struct {
	stream string
	event  types.InputLogEvent
}

type pendingBatch struct {
	events []types.InputLogEvent
	bytes  int
}

type Writer struct {
	client   api
	cfg      WriterConfig
	created  map[string]bool
	backupMu sync.Mutex
	mu       sync.RWMutex
	closed   bool
	events   chan queuedEvent
	wake     chan struct{}
	done     chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
}

func NewWriter(ctx context.Context, cfg WriterConfig) (*Writer, error) {
	setup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	awsCfg, err := awsconfig.LoadDefaultConfig(setup, awsconfig.WithRegion(cfg.Region),
		awsconfig.WithHTTPClient(&http.Client{Timeout: 5 * time.Second}), awsconfig.WithRetryMaxAttempts(3))
	if err != nil {
		return nil, fmt.Errorf("load AWS configuration: %w", err)
	}
	return newWriter(setup, cloudwatchlogs.NewFromConfig(awsCfg), cfg)
}

func newWriter(ctx context.Context, client api, cfg WriterConfig) (*Writer, error) {
	cfg.Notices = cmp.Or[io.Writer](cfg.Notices, io.Discard)
	_, groupErr := client.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(cfg.Group)})
	if groupErr == nil && cfg.RetentionDays > 0 {
		if _, err := client.PutRetentionPolicy(ctx, &cloudwatchlogs.PutRetentionPolicyInput{LogGroupName: aws.String(cfg.Group), RetentionInDays: aws.Int32(cfg.RetentionDays)}); err != nil {
			return nil, fmt.Errorf("set retention of log group %q: %w", cfg.Group, err)
		}
	}
	background, cancel := context.WithCancel(context.Background())
	w := &Writer{client: client, cfg: cfg, created: map[string]bool{}, events: make(chan queuedEvent, 1024), wake: make(chan struct{}, 1), done: make(chan struct{}), ctx: background, cancel: cancel}
	if err := w.ensureStream(ctx, Stream("", time.Now().UnixMilli())); err != nil {
		cancel()
		if _, exists := errors.AsType[*types.ResourceAlreadyExistsException](groupErr); exists {
			groupErr = nil
		}
		return nil, errors.Join(groupErr, err)
	}
	go w.run()
	return w, nil
}

func (w *Writer) ensureStream(ctx context.Context, stream string) error {
	if w.created[stream] {
		return nil
	}
	_, err := w.client.CreateLogStream(ctx, &cloudwatchlogs.CreateLogStreamInput{LogGroupName: aws.String(w.cfg.Group), LogStreamName: aws.String(stream)})
	if _, exists := errors.AsType[*types.ResourceAlreadyExistsException](err); err != nil && !exists {
		return fmt.Errorf("create log stream %q: %w", stream, err)
	}
	w.created[stream] = true
	return nil
}

func Stream(message string, timestamp int64) string {
	var event struct {
		Domain string `json:"domain"`
		Level  string `json:"level"`
		Msg    string `json:"msg"`
	}
	_ = json.Unmarshal([]byte(message), &event)
	category := "logger"
	switch {
	case event.Domain != "":
		category = sanitizeLogDomain(event.Domain)
	case strings.HasPrefix(event.Level, "ERROR"):
		category = "errors"
	case strings.HasPrefix(event.Msg, "transaction."):
		category = "transactions"
	}
	return category + "-" + time.UnixMilli(timestamp).UTC().Format(time.DateOnly)
}

func (w *Writer) Write(p []byte) (int, error) {
	message := strings.TrimSuffix(string(p), "\n")
	now := time.Now().UnixMilli()
	w.enqueue(Stream(message, now), now, message)
	return len(p), nil
}

func (w *Writer) enqueue(stream string, timestamp int64, message string) {
	if len(message) > maxEventBytes {
		truncated, _ := json.Marshal(map[string]any{"level": "WARN", "msg": "oversized log event truncated", "original_bytes": len(message), "original": strings.ToValidUTF8(message[:8*1024], "")})
		message = string(truncated)
	}
	queued := queuedEvent{stream: stream, event: types.InputLogEvent{Message: aws.String(message), Timestamp: aws.Int64(timestamp)}}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		w.backup("CloudWatch logger is closed", []types.InputLogEvent{queued.event})
		return
	}
	select {
	case w.events <- queued:
		if strings.HasPrefix(queued.stream, "errors-") {
			select {
			case w.wake <- struct{}{}:
			default:
			}
		}
	default:
		w.backup("CloudWatch log buffer is full", []types.InputLogEvent{queued.event})
	}
}

func (w *Writer) backup(reason string, events []types.InputLogEvent) {
	w.backupMu.Lock()
	defer w.backupMu.Unlock()
	notice, _ := json.Marshal(map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano), "level": "ERROR", "msg": "logging.cloudwatch.delivery_failed", "error": reason, "events": len(events), "log_group": w.cfg.Group})
	_, _ = fmt.Fprintln(w.cfg.Notices, string(notice))
	if w.cfg.Fallback == nil {
		return
	}
	for _, event := range events {
		_, _ = fmt.Fprintln(w.cfg.Fallback, aws.ToString(event.Message))
	}
}

func (w *Writer) send(stream string, events []types.InputLogEvent) {
	if len(events) == 0 {
		return
	}
	slices.SortStableFunc(events, func(a, b types.InputLogEvent) int {
		return cmp.Compare(aws.ToInt64(a.Timestamp), aws.ToInt64(b.Timestamp))
	})
	ctx, cancel := context.WithTimeout(w.ctx, 5*time.Second)
	defer cancel()
	put := func() (*cloudwatchlogs.PutLogEventsOutput, error) {
		if err := w.ensureStream(ctx, stream); err != nil {
			return nil, err
		}
		return w.client.PutLogEvents(ctx, &cloudwatchlogs.PutLogEventsInput{LogGroupName: aws.String(w.cfg.Group), LogStreamName: aws.String(stream), LogEvents: events})
	}
	result, err := put()
	if _, missing := errors.AsType[*types.ResourceNotFoundException](err); missing {
		delete(w.created, stream)
		result, err = put()
	}
	if err != nil {
		w.backup(err.Error(), events)
		return
	}
	if rejected := result.RejectedLogEventsInfo; rejected != nil {
		var failed []types.InputLogEvent
		for i, event := range events {
			if rejected.TooNewLogEventStartIndex != nil && i >= int(*rejected.TooNewLogEventStartIndex) ||
				rejected.TooOldLogEventEndIndex != nil && i <= int(*rejected.TooOldLogEventEndIndex) ||
				rejected.ExpiredLogEventEndIndex != nil && i <= int(*rejected.ExpiredLogEventEndIndex) {
				failed = append(failed, event)
			}
		}
		if len(failed) > 0 {
			w.backup("CloudWatch rejected event timestamps", failed)
		}
	}
}

func (w *Writer) run() {
	defer close(w.done)
	defer w.cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	pending := map[string]*pendingBatch{}
	flush := func(stream string) {
		if batch := pending[stream]; batch != nil {
			delete(pending, stream)
			w.send(stream, batch.events)
		}
	}
	flushAll := func() {
		for _, stream := range slices.Sorted(maps.Keys(pending)) {
			flush(stream)
		}
	}
	for {
		select {
		case queued, ok := <-w.events:
			if !ok {
				flushAll()
				return
			}
			size := len(aws.ToString(queued.event.Message)) + 26
			if batch := pending[queued.stream]; batch != nil && batch.bytes+size > maxBatchBytes {
				flush(queued.stream)
			}
			batch := pending[queued.stream]
			if batch == nil {
				batch = &pendingBatch{}
				pending[queued.stream] = batch
			}
			batch.events = append(batch.events, queued.event)
			batch.bytes += size
			if len(batch.events) >= maxBatchCount {
				flush(queued.stream)
			}
		case <-w.wake:
			flushAll()
		case <-ticker.C:
			flushAll()
		}
	}
}

func (w *Writer) Close(ctx context.Context) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	close(w.events)
	w.mu.Unlock()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func Handler(next slog.Handler, env *config.Env) (slog.Handler, error) {
	destinations := env.List("LOG_DESTINATIONS")
	if len(destinations) == 0 {
		destinations = []string{"stderr"}
	}
	cloudwatch := false
	for _, destination := range destinations {
		switch strings.TrimSpace(destination) {
		case "stdout", "stderr", "openobserve":
		case "cloudwatch":
			cloudwatch = true
		default:
			return nil, fmt.Errorf("unknown LOG_DESTINATIONS value %q", destination)
		}
	}
	group := strings.TrimSpace(env.String("LOG_CLOUDWATCH_GROUP"))
	if cloudwatch && group == "" {
		return nil, errors.New("LOG_CLOUDWATCH_GROUP is required for CloudWatch logs")
	}
	observe, err := newOpenObserveWriter(env)
	if err != nil {
		return nil, err
	}
	format := CloudWatchLogFormat(env)
	if !cloudwatch {
		if observe != nil {
			return cloudWatchHandler(next, format, observe.enqueue), nil
		}
		return sanitizingHandler{next: next}, nil
	}
	region := cmp.Or(strings.TrimSpace(env.String("AWS_REGION")), strings.TrimSpace(env.String("AWS_DEFAULT_REGION")), "af-south-1")
	writer, err := NewWriter(context.Background(), WriterConfig{
		Region:        region,
		Group:         group,
		RetentionDays: int32(env.Int("LOG_CLOUDWATCH_RETENTION_DAYS", 0)),
		Notices:       os.Stderr,
	})
	if err != nil {
		sink := slog.Handler(sanitizingHandler{next: next})
		if observe != nil {
			sink = cloudWatchHandler(next, format, observe.enqueue)
		}
		slog.New(sink).Error("logging.cloudwatch.unavailable", "error", RedactError(err))
		return sink, nil
	}
	combined := cloudWatchHandler(next, format, func(stream string, timestamp int64, message string) {
		writer.enqueue(stream, timestamp, message)
		if observe != nil {
			observe.enqueue(stream, timestamp, message)
		}
	})
	slog.New(combined).Info("logging.cloudwatch.ready", "log_group", group)
	go func() {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(signals)
		<-signals
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = writer.Close(ctx)
	}()
	return combined, nil
}

func cloudWatchHandler(next slog.Handler, format CloudWatchFormat, emit func(string, int64, string)) slog.Handler {
	target := web.LogHandler(NewCloudWatchRecordHandler(format, emit))
	return sanitizingHandler{next: slog.NewMultiHandler(next, target)}
}

type sanitizingHandler struct {
	next slog.Handler
}

func (h sanitizingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func withErrorStack(record slog.Record) slog.Record {
	if record.Level < slog.LevelError {
		return record
	}
	hasStack := false
	record.Attrs(func(attr slog.Attr) bool {
		hasStack = attr.Key == "stack"
		return !hasStack
	})
	if hasStack {
		return record
	}
	var pcs [48]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
	var stack strings.Builder
	for {
		frame, more := frames.Next()
		if strings.HasPrefix(frame.Function, "go.laravel.com/") || strings.HasPrefix(frame.Function, "app/") {
			if !strings.Contains(frame.Function, "SafeLogHandler)") && !strings.Contains(frame.Function, "sanitizingHandler.") {
				fmt.Fprintf(&stack, "%s\n\t%s:%d\n", frame.Function, frame.File, frame.Line)
			}
		}
		if !more {
			break
		}
	}
	if stack.Len() > 0 {
		record.AddAttrs(slog.String("stack", stack.String()))
	}
	return record
}

func (h sanitizingHandler) Handle(ctx context.Context, record slog.Record) error {
	record = withErrorStack(record)
	clean := slog.NewRecord(record.Time, record.Level, RedactText(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		clean.AddAttrs(redactAttr(attr))
		return true
	})
	return h.next.Handle(ctx, clean)
}

func (h sanitizingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, 0, len(attrs))
	for _, attr := range attrs {
		clean = append(clean, redactAttr(attr))
	}
	return sanitizingHandler{next: h.next.WithAttrs(clean)}
}

func (h sanitizingHandler) WithGroup(name string) slog.Handler {
	return sanitizingHandler{next: h.next.WithGroup(name)}
}

var (
	phonePattern  = regexp.MustCompile(`(?:254|0)[17][0-9]{8}`)
	emailPattern  = regexp.MustCompile(`[^\s@"'<>]+@[^\s@"'<>]+\.[A-Za-z]{2,}`)
	urlQuery      = regexp.MustCompile(`(https?://[^\s?#"']+)[?#][^\s"']*`)
	urlUser       = regexp.MustCompile(`://[^/\s@"']+@`)
	bearerPattern = regexp.MustCompile(`(?i)(bearer|basic)\s+[^\s"',]+`)
	apiKeyPattern = regexp.MustCompile(`\b[a-z]+_(?:live|test)_[A-Za-z0-9_-]{16,}`)
	secretPattern = regexp.MustCompile(`[A-Za-z0-9+/_]{32,}={0,2}`)
)

var hookPath = regexp.MustCompile(`(/(?:hooks|webhooks)/(?:billing/)?[^/\s?"]+/)[^\s?"]+`)

func RedactText(text string) string {
	if strings.Contains(text, "hooks/") {
		text = hookPath.ReplaceAllString(text, "${1}[redacted]")
	}
	text = phonePattern.ReplaceAllString(text, "[phone]")
	return emailPattern.ReplaceAllString(text, "[email]")
}

func RedactError(err error) string {
	text := err.Error()
	text = urlQuery.ReplaceAllString(text, "$1?[redacted]")
	text = urlUser.ReplaceAllString(text, "://")
	text = bearerPattern.ReplaceAllString(text, "$1 [redacted]")
	text = apiKeyPattern.ReplaceAllString(text, "[api-key]")
	text = secretPattern.ReplaceAllString(text, "[secret]")
	text = RedactText(text)
	if runes := []rune(text); len(runes) > 512 {
		text = string(runes[:512]) + "..."
	}
	return text
}

func sensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	return strings.Contains(lower, "phone") || strings.Contains(lower, "email") || strings.Contains(lower, "msisdn") ||
		strings.Contains(lower, "payer") || strings.Contains(lower, "recipient") || strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") || strings.Contains(lower, "token") || strings.Contains(lower, "passkey") ||
		strings.Contains(lower, "pass_key") || strings.Contains(lower, "credential") || strings.Contains(lower, "authorization_code") ||
		lower == "partya" || lower == "partyb" || lower == "receivernumber"
}

func redactAttr(attr slog.Attr) slog.Attr {
	if sensitiveKey(attr.Key) {
		return slog.String(attr.Key, "[redacted]")
	}
	attr.Value = redactValue(attr.Value)
	return attr
}

func redactValue(value slog.Value) slog.Value {
	switch value.Kind() {
	case slog.KindString:
		return slog.StringValue(RedactText(value.String()))
	case slog.KindInt64:
		if phonePattern.MatchString(strconv.FormatInt(value.Int64(), 10)) {
			return slog.StringValue("[phone]")
		}
		return value
	case slog.KindFloat64:
		if phonePattern.MatchString(strconv.FormatFloat(value.Float64(), 'f', -1, 64)) {
			return slog.StringValue("[phone]")
		}
		return value
	case slog.KindAny:
		return slog.AnyValue(redactAny(value.Any()))
	case slog.KindGroup:
		attrs := value.Group()
		clean := make([]slog.Attr, 0, len(attrs))
		for _, attr := range attrs {
			clean = append(clean, redactAttr(attr))
		}
		return slog.GroupValue(clean...)
	default:
		return value
	}
}

func redactAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if sensitiveKey(key) {
				out[key] = "[redacted]"
			} else {
				out[key] = redactAny(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = redactAny(item)
		}
		return out
	case string:
		return RedactText(typed)
	case error:
		return RedactError(typed)
	default:
		return value
	}
}
