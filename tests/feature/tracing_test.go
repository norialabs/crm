package feature_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"go.laravel.com/config"
	"go.laravel.com/model"
	"go.laravel.com/tracing"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"app/actions"
	"app/bootstrap"
	"app/models"
	"app/reach"
	"app/telegram"
	"app/tests"
)

func spanAttr(span tracetest.SpanStub, key string) (attribute.Value, bool) {
	for _, kv := range span.Attributes {
		if string(kv.Key) == key {
			return kv.Value, true
		}
	}
	return attribute.Value{}, false
}

func TestTracingIgnoresIncomingTraceparentAndTagsWorkspace(t *testing.T) {
	const incomingTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	const incomingParent = "00f067aa0ba902b7"

	client, exporter := tests.Traced(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	exporter.Reset()

	client.ActingAs(&owner).
		WithHeader("traceparent", "00-"+incomingTrace+"-"+incomingParent+"-01").
		Get("/deals").
		AssertOK()

	spans := exporter.GetSpans()
	var requestSpan *tracetest.SpanStub
	for i := range spans {
		if spans[i].Name == "GET /deals" {
			requestSpan = &spans[i]
			break
		}
	}
	if requestSpan == nil {
		t.Fatalf("expected GET /deals span, got %d spans", len(spans))
	}
	if got := requestSpan.SpanContext.TraceID().String(); got == incomingTrace {
		t.Fatalf("expected incoming traceparent to be ignored, but trace ID matched %s", incomingTrace)
	}
	wsID, ok := spanAttr(*requestSpan, "workspace.id")
	if !ok || wsID.AsString() != workspace.ID.String() {
		t.Fatalf("expected workspace.id=%s on request span, got %v (present=%v)", workspace.ID, wsID, ok)
	}
}

func TestTracingKeepsPIIOutOfSpanEvents(t *testing.T) {
	client, exporter := tests.Traced(t)
	operator := platformOwner(t, client)
	_, target := tests.OwnerWithWorkspace(t, client, "Globex")
	exporter.Reset()

	const (
		secretPhone   = "+254712345678"
		secretBody    = "super-secret-sms-preview-body"
		secretChat    = "9988776655"
		secretTGTitle = "secret-telegram-preview-title"
	)

	ctx, span := tracing.Start(client.Context(), "pii-check")
	if err := actions.SuspendWorkspace(ctx, operator, target.ID); err != nil {
		t.Fatal(err)
	}
	if err := reach.Deliver(ctx, reach.SMS(ctx, secretPhone, secretBody, "trace-test-sms")); err != nil {
		t.Fatal(err)
	}
	if err := telegram.DeliverDirect(ctx, secretChat, telegram.Titled("!", secretTGTitle)); err != nil {
		t.Fatal(err)
	}
	span.End()

	leaked := []string{operator.Email, secretPhone, secretBody, secretChat, secretTGTitle}
	for _, s := range exporter.GetSpans() {
		for _, ev := range s.Events {
			for _, needle := range leaked {
				if needle != "" && strings.Contains(ev.Name, needle) {
					t.Fatalf("span %q event name leaked %q: %q", s.Name, needle, ev.Name)
				}
			}
			for _, kv := range ev.Attributes {
				val := kv.Value.Emit()
				for _, needle := range leaked {
					if needle != "" && strings.Contains(val, needle) {
						t.Fatalf("span %q event %q attr %s leaked %q: %q", s.Name, ev.Name, kv.Key, needle, val)
					}
				}
			}
		}
	}
}

func TestTracingRecordsTransferCommitSpan(t *testing.T) {
	client, exporter := tests.Traced(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	review := upload(t, client, owner, workspace, "contacts", "contacts.csv",
		[]byte("First name,Last name,Email\nJane,Doe,jane@example.com\n"))
	exporter.Reset()

	assertRedirected(t, client.WithoutRedirects().ActingAs(&owner).PostJSON(review, map[string]any{
		"rows": rows(cells{"first_name": "Jane", "last_name": "Doe", "email": "jane@example.com"}),
	}))

	count := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if count != 1 {
		t.Fatalf("expected 1 imported contact, got %d", count)
	}

	var found *tracetest.SpanStub
	spans := exporter.GetSpans()
	for i := range spans {
		if spans[i].Name == "transfer.commit" {
			found = &spans[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected transfer.commit span, got %d spans", len(spans))
	}
	if wsID, ok := spanAttr(*found, "workspace.id"); !ok || wsID.AsString() != workspace.ID.String() {
		t.Fatalf("expected workspace.id=%s, got %v (present=%v)", workspace.ID, wsID, ok)
	}
	if kind, ok := spanAttr(*found, "transfer.kind"); !ok || kind.AsString() != string(models.TransferContacts) {
		t.Fatalf("expected transfer.kind=%s, got %v (present=%v)", models.TransferContacts, kind, ok)
	}
	if rowCount, ok := spanAttr(*found, "transfer.rows"); !ok || rowCount.AsInt64() != 1 {
		t.Fatalf("expected transfer.rows=1, got %v (present=%v)", rowCount, ok)
	}

	imports := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Import]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("kind", models.TransferContacts).
			Count(ctx)
	})
	if imports != 1 {
		t.Fatalf("expected 1 import record, got %d", imports)
	}
}

func TestTracingExcludesHealthChecksAndProbes(t *testing.T) {
	client, exporter := tests.Traced(t)
	exporter.Reset()

	for _, path := range []string{"/up", "/status"} {
		client.Get(path).AssertOK()
	}
	if spans := exporter.GetSpans(); len(spans) != 0 {
		t.Fatalf("expected no spans for health check endpoints, got %d (%+v)", len(spans), spans)
	}

	for _, name := range []string{"health", "status:probe"} {
		ctx, span := tracing.Start(client.Context(), name)
		_, child := tracing.Start(ctx, "child.db")
		child.End()
		span.End()
	}
	if spans := exporter.GetSpans(); len(spans) != 0 {
		t.Fatalf("expected no spans for excluded probe/health tasks or their children, got %d (%+v)", len(spans), spans)
	}

	ctx, schedSpan := tracing.Start(client.Context(), "schedule:run")
	probeCtx, probeSpan := tracing.Start(ctx, "status:probe")
	_, child := tracing.Start(probeCtx, "child.db")
	child.End()
	probeSpan.End()
	schedSpan.End()

	spans := exporter.GetSpans()
	if len(spans) != 1 || spans[0].Name != "schedule:run" {
		t.Fatalf("expected only schedule:run span, got %d (%+v)", len(spans), spans)
	}

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	configure := bootstrap.Options().Configure
	env := config.NewEnv(map[string]string{})
	const endpoint = "http://127.0.0.1:4318/v1/traces"

	os.Args = []string{"crm", "health"}
	cfgHealth := config.Config{Tracing: config.Tracing{Endpoint: endpoint}}
	configure(&cfgHealth, env)
	if cfgHealth.Tracing.Endpoint != "" {
		t.Fatalf("expected tracing endpoint cleared for health command, got %q", cfgHealth.Tracing.Endpoint)
	}

	os.Args = []string{"crm", "serve"}
	cfgServe := config.Config{Tracing: config.Tracing{Endpoint: endpoint}}
	configure(&cfgServe, env)
	if cfgServe.Tracing.Endpoint != endpoint {
		t.Fatalf("expected tracing endpoint preserved for serve command, got %q", cfgServe.Tracing.Endpoint)
	}
}
