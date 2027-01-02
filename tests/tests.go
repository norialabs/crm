package tests

import (
	"context"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"app/bootstrap"
)

func defaultOptions(with ...laraveltest.Option) []laraveltest.Option {
	return append([]laraveltest.Option{
		laraveltest.Env(map[string]string{
			"APP_ENV":                      "testing",
			"APP_DEBUG":                    "true",
			"BCRYPT_ROUNDS":                "4",
			"BROADCAST_CONNECTION":         "discard",
			"CACHE_STORE":                  "memory",
			"FEATURE_STORE":                "memory",
			"INERTIA_SSR":                  "false",
			"MAIL_MAILER":                  "log",
			"MAIL_SIGNIN_FALLBACK":         "",
			"MESSAGING_PRIMARY":            "reach",
			"OTEL_SDK_DISABLED":            "true",
			"QUEUE_CONNECTION":             "sync",
			"R2_ENDPOINT":                  "",
			"R2_ACCESS_KEY_ID":             "",
			"R2_SECRET_ACCESS_KEY":         "",
			"R2_PRIVATE_BUCKET":            "",
			"R2_PUBLIC_BUCKET":             "",
			"R2_PUBLIC_URL":                "",
			"REACH_KEY":                    "",
			"SEARCH_ENGINE":                "database",
			"SESSION_DRIVER":               "memory",
			"SMS_SENDER":                   "log",
			"TELEGRAM_BOT_TOKEN":           "",
			"TELEGRAM_PROVIDER":            "reach",
			"TELEGRAM_OPS_CHAT":            "",
			"TELEGRAM_WORKSPACE_BOT_TOKEN": "",
			"WORKFLOW_STORE":               "memory",
		}),
		laraveltest.RefreshDatabase,
	}, with...)
}

func New(t testing.TB, with ...laraveltest.Option) *laraveltest.Client {
	return laraveltest.New(t, bootstrap.Options(), defaultOptions(with...)...)
}

func Traced(t testing.TB, with ...laraveltest.Option) (*laraveltest.Client, *tracetest.InMemoryExporter) {
	exporter := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(bootstrap.TraceSampler(sdktrace.AlwaysSample())),
	)
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	withProvider := laraveltest.OptionFunc(func(_ testing.TB, opts *laravel.Options) {
		opts.TracerProvider = provider
	})
	return laraveltest.New(t, bootstrap.Options(), append(defaultOptions(with...), withProvider)...), exporter
}
