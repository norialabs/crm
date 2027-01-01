package logging

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"go.laravel.com/config"
)

const (
	LogDomainLogger       = "logger"
	LogDomainErrors       = "errors"
	LogDomainTransactions = "transactions"
)

var (
	cwDomainSanitizer = regexp.MustCompile(`[^a-z0-9_-]+`)
	cwTxEventPrefixes = []string{
		"transaction.",
		"payment.",
		"callback.",
		"settlement.",
		"payout.",
		"disbursement.",
		"paybill.",
		"stk.",
		"billing.post",
		"charge.",
		"refund.",
	}
)

type CloudWatchFormat struct {
	LogStream        string
	Level            slog.Level
	ErrorLevel       slog.Level
	TransactionLevel slog.Level
}

func CloudWatchLogFormat(env *config.Env) CloudWatchFormat {
	level := cmp.Or(strings.TrimSpace(env.String("CLOUDWATCH_LOG_LEVEL", "")), strings.TrimSpace(env.String("LOG_LEVEL", "")), "info")
	return CloudWatchFormat{
		LogStream:        strings.TrimSpace(env.String("CLOUDWATCH_LOG_STREAM", "")),
		Level:            parseSlogLevel(level),
		ErrorLevel:       parseSlogLevel(env.String("ERROR_LOG_LEVEL", "warning")),
		TransactionLevel: parseSlogLevel(env.String("TRANSACTION_LOG_LEVEL", "info")),
	}
}

func parseSlogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error", "err", "critical", "alert", "emergency":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// CloudWatchHandler routes slog records into on-demand CloudWatch domain streams
// (logger-{date}, errors-{date}, transactions-{date}, or custom <domain>-{date})
// with independent minimum levels.
type CloudWatchHandler struct {
	emit     func(string, int64, string)
	cfg      CloudWatchFormat
	minLevel slog.Level
	attrs    []slog.Attr
	groups   []string
}

func NewCloudWatchRecordHandler(cfg CloudWatchFormat, emit func(string, int64, string)) *CloudWatchHandler {
	return &CloudWatchHandler{
		emit:     emit,
		cfg:      cfg,
		minLevel: min(cfg.Level, cfg.ErrorLevel, cfg.TransactionLevel),
	}
}

func (h *CloudWatchHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.minLevel
}

func (h *CloudWatchHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	next := make([]slog.Attr, len(h.attrs), len(h.attrs)+len(attrs))
	copy(next, h.attrs)
	next = append(next, attrs...)
	return &CloudWatchHandler{
		emit:     h.emit,
		cfg:      h.cfg,
		minLevel: h.minLevel,
		attrs:    next,
		groups:   h.groups,
	}
}

func (h *CloudWatchHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	next := make([]string, len(h.groups), len(h.groups)+1)
	copy(next, h.groups)
	next = append(next, name)
	return &CloudWatchHandler{
		emit:     h.emit,
		cfg:      h.cfg,
		minLevel: h.minLevel,
		attrs:    h.attrs,
		groups:   next,
	}
}

func (h *CloudWatchHandler) Handle(_ context.Context, record slog.Record) error {
	ts := record.Time.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	payload := make(map[string]any, len(h.attrs)+record.NumAttrs()+4)
	payload["time"] = ts.Format(time.RFC3339Nano)
	payload["level"] = record.Level.String()
	payload["msg"] = RedactText(record.Message)

	target := payload
	for _, g := range h.groups {
		child := map[string]any{}
		target[g] = child
		target = child
	}

	var explicitDomain, eventName string
	recordAttr := func(a slog.Attr) {
		a = redactAttr(a)
		if a.Equal(slog.Attr{}) {
			return
		}
		switch a.Key {
		case "log_domain", "log_stream", "channel":
			if explicitDomain == "" {
				explicitDomain = strings.TrimSpace(a.Value.String())
			}
			return
		case "event":
			if eventName == "" {
				eventName = strings.TrimSpace(a.Value.String())
			}
		}
		target[a.Key] = attrValue(a.Value)
	}
	for _, a := range h.attrs {
		recordAttr(a)
	}
	record.Attrs(func(a slog.Attr) bool {
		recordAttr(a)
		return true
	})

	if eventName == "" && strings.HasPrefix(record.Message, "transaction.") {
		eventName = record.Message
	}
	domain, threshold := h.resolveDomainAndLevel(explicitDomain, eventName, record.Level)
	if record.Level < threshold {
		return nil
	}
	payload["domain"] = domain

	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	h.emit(h.cfg.streamNameFor(domain, ts), ts.UnixMilli(), string(encoded))
	return nil
}

func (h *CloudWatchHandler) resolveDomainAndLevel(explicit, eventName string, level slog.Level) (string, slog.Level) {
	if explicit != "" {
		clean := sanitizeLogDomain(explicit)
		switch clean {
		case LogDomainTransactions:
			return LogDomainTransactions, h.cfg.TransactionLevel
		case LogDomainErrors:
			return LogDomainErrors, h.cfg.ErrorLevel
		default:
			return clean, h.cfg.Level
		}
	}
	if eventName != "" {
		lower := strings.ToLower(eventName)
		for _, prefix := range cwTxEventPrefixes {
			if strings.HasPrefix(lower, prefix) {
				return LogDomainTransactions, h.cfg.TransactionLevel
			}
		}
	}
	if level >= slog.LevelWarn {
		return LogDomainErrors, h.cfg.ErrorLevel
	}
	return LogDomainLogger, h.cfg.Level
}

func sanitizeLogDomain(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = cwDomainSanitizer.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		return LogDomainLogger
	}
	return s
}

func attrValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindGroup:
		out := map[string]any{}
		for _, a := range v.Group() {
			a.Value = a.Value.Resolve()
			if !a.Equal(slog.Attr{}) {
				out[a.Key] = attrValue(a.Value)
			}
		}
		return out
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	case slog.KindBool:
		return v.Bool()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindString:
		return v.String()
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return err.Error()
		}
		return v.Any()
	default:
		return v.String()
	}
}

func (cfg CloudWatchFormat) streamNameFor(domain string, now time.Time) string {
	clean := sanitizeLogDomain(domain)
	day := now.UTC().Format("2006-01-02")
	tmpl := strings.TrimSpace(cfg.LogStream)
	if tmpl == "" {
		return clean + "-" + day
	}
	out := strings.ReplaceAll(tmpl, "{date}", day)
	out = strings.ReplaceAll(out, "{domain}", clean)
	return out
}
