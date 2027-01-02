package bootstrap

import (
	"errors"
	"net/http"
	"testing"
)

type sqlStateErr string

func (e sqlStateErr) Error() string    { return string(e) }
func (e sqlStateErr) SQLState() string { return string(e) }

func TestRenderReadOnlyError(t *testing.T) {
	res := renderReadOnlyError(nil, sqlStateErr("25006"))
	if res == nil {
		t.Fatal("expected non-nil response for SQLSTATE 25006")
	}
	if res.Status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.Status, http.StatusServiceUnavailable)
	}
	if got := res.Header.Get("Retry-After"); got != "5" {
		t.Fatalf("Retry-After = %q, want 5", got)
	}
	if got := renderReadOnlyError(nil, errors.New("other error")); got != nil {
		t.Fatalf("expected nil response for non-25006 error, got %+v", got)
	}
	if got := renderReadOnlyError(nil, sqlStateErr("23505")); got != nil {
		t.Fatalf("expected nil response for SQLSTATE 23505, got %+v", got)
	}
}
