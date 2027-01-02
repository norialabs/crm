package bootstrap

import (
	"cmp"
	"context"
	"log/slog"
	"strings"
	"sync"

	"go.laravel.com/config"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

func isExcludedHealthCommand(args []string) bool {
	if len(args) <= 1 {
		return false
	}
	return strings.ToLower(strings.TrimSpace(args[1])) == "health"
}

func isExcludedTracePath(raw string) bool {
	path := strings.TrimRight(raw, "/")
	if path == "" {
		path = "/"
	}
	switch path {
	case "/up", "/status":
		return true
	}
	return false
}

func isExcludedTraceSpan(name string) bool {
	switch name {
	case "health", "status:probe":
		return true
	}
	return false
}

type traceSampler struct {
	base sdktrace.Sampler
}

// TraceSampler wraps base so health-check routes, CLI health commands,
// internal probe tasks, and all of their child spans are dropped.
func TraceSampler(base sdktrace.Sampler) sdktrace.Sampler {
	if base == nil {
		base = sdktrace.ParentBased(sdktrace.AlwaysSample())
	}
	return traceSampler{base: base}
}

func (s traceSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	parent := trace.SpanContextFromContext(p.ParentContext)
	if parent.IsValid() && !parent.IsRemote() && !parent.IsSampled() {
		return sdktrace.SamplingResult{
			Decision:   sdktrace.Drop,
			Tracestate: parent.TraceState(),
		}
	}
	if p.Kind == trace.SpanKindServer {
		for _, kv := range p.Attributes {
			if kv.Key == "url.path" && isExcludedTracePath(kv.Value.AsString()) {
				return sdktrace.SamplingResult{
					Decision:   sdktrace.Drop,
					Tracestate: parent.TraceState(),
				}
			}
		}
	}
	if isExcludedTraceSpan(p.Name) {
		return sdktrace.SamplingResult{
			Decision:   sdktrace.Drop,
			Tracestate: parent.TraceState(),
		}
	}
	return s.base.ShouldSample(p)
}

func (s traceSampler) Description() string {
	return "TraceSampler{" + s.base.Description() + "}"
}

type otlpTracerProvider struct {
	noop.TracerProvider
	mu      sync.Mutex
	cfg     config.Tracing
	appName string
	inner   *sdktrace.TracerProvider
}

func (p *otlpTracerProvider) configure(cfg *config.Config) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = cfg.Tracing
	p.appName = cfg.App.Name
}

func (p *otlpTracerProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cfg.Endpoint == "" {
		return nil
	}
	if p.inner == nil {
		exporter, err := otlptracehttp.New(context.Background(),
			otlptracehttp.WithEndpointURL(p.cfg.Endpoint),
			otlptracehttp.WithHeaders(p.cfg.Headers),
		)
		if err != nil {
			slog.Warn("tracing exporter initialization failed", "error", err)
			return nil
		}
		p.inner = sdktrace.NewTracerProvider(
			sdktrace.WithBatcher(loggedSpanExporter{SpanExporter: exporter}),
			sdktrace.WithResource(traceResource(p.cfg, p.appName)),
			sdktrace.WithSampler(TraceSampler(traceBaseSampler(p.cfg))),
		)
	}
	return p.inner.Tracer(name, opts...)
}

func (p *otlpTracerProvider) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	inner := p.inner
	p.inner = nil
	p.mu.Unlock()
	if inner == nil {
		return nil
	}
	return inner.Shutdown(ctx)
}

type loggedSpanExporter struct {
	sdktrace.SpanExporter
}

func (e loggedSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if err := e.SpanExporter.ExportSpans(ctx, spans); err != nil {
		slog.WarnContext(ctx, "tracing spans couldn't be exported", "error", err, "spans", len(spans))
	}
	return nil
}

func traceResource(cfg config.Tracing, appName string) *resource.Resource {
	attrs := make([]attribute.KeyValue, 0, len(cfg.ResourceAttributes)+1)
	for key, value := range cfg.ResourceAttributes {
		attrs = append(attrs, attribute.String(key, value))
	}
	name := cmp.Or(cfg.ServiceName, cfg.ResourceAttributes["service.name"], appName)
	custom := resource.NewSchemaless(append(attrs, attribute.String("service.name", name))...)
	merged, err := resource.Merge(resource.Default(), custom)
	if err != nil {
		return custom
	}
	return merged
}

func traceBaseSampler(cfg config.Tracing) sdktrace.Sampler {
	ratio := sdktrace.TraceIDRatioBased(cfg.SamplerRatio)
	switch cfg.Sampler {
	case "always_on":
		return sdktrace.AlwaysSample()
	case "always_off":
		return sdktrace.NeverSample()
	case "traceidratio":
		return ratio
	case "parentbased_always_off":
		return sdktrace.ParentBased(sdktrace.NeverSample())
	case "parentbased_traceidratio":
		return sdktrace.ParentBased(ratio)
	}
	return sdktrace.ParentBased(sdktrace.AlwaysSample())
}
