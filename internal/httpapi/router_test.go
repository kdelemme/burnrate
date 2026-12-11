package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newTestRouter(ready func(context.Context) error) http.Handler {
	return NewRouter(Deps{
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Ready:       ready,
		CORSOrigins: []string{"http://localhost:5173"},
	})
}

func do(t *testing.T, h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthz(t *testing.T) {
	rec := do(t, newTestRouter(nil), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get(RequestIDHeader) == "" {
		t.Error("missing request ID header")
	}
}

func TestReadyz(t *testing.T) {
	ok := do(t, newTestRouter(func(context.Context) error { return nil }),
		httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if ok.Code != http.StatusOK {
		t.Fatalf("ready: status = %d, want 200", ok.Code)
	}

	down := do(t, newTestRouter(func(context.Context) error { return errors.New("dial tcp: refused") }),
		httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if down.Code != http.StatusServiceUnavailable {
		t.Fatalf("not ready: status = %d, want 503", down.Code)
	}
	assertErrorCode(t, down, CodeUnavailable)
}

func TestUnknownAPIRouteReturnsJSON404(t *testing.T) {
	rec := do(t, newTestRouter(nil), httptest.NewRequest(http.MethodGet, APIPrefix+"/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	assertErrorCode(t, rec, CodeNotFound)
}

func TestRequestIDPropagated(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(RequestIDHeader, "abc-123")
	rec := do(t, newTestRouter(nil), req)
	if got := rec.Header().Get(RequestIDHeader); got != "abc-123" {
		t.Errorf("request ID = %q, want abc-123", got)
	}
}

func TestCORS(t *testing.T) {
	h := newTestRouter(nil)

	pre := httptest.NewRequest(http.MethodOptions, APIPrefix+"/slos", nil)
	pre.Header.Set("Origin", "http://localhost:5173")
	pre.Header.Set("Access-Control-Request-Method", http.MethodPost)
	rec := do(t, h, pre)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Errorf("Allow-Origin = %q", got)
	}

	other := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	other.Header.Set("Origin", "http://evil.test")
	if got := do(t, h, other).Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("unexpected Allow-Origin for disallowed origin: %q", got)
	}
}

func TestRecovererReturnsJSON500(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
		requestID, accessLog(logger), recoverer(logger))
	rec := do(t, h, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	assertErrorCode(t, rec, CodeInternal)
}

func assertErrorCode(t *testing.T, rec *httptest.ResponseRecorder, code string) {
	t.Helper()
	var body ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if body.Error.Code != code || body.Error.Message == "" {
		t.Errorf("error body = %+v, want code %q with a message", body.Error, code)
	}
}
