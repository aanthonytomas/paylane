package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testRouter() http.Handler {
	return NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
}

func TestReadyzReportsDependencyFailure(t *testing.T) {
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Ready: func(context.Context) error { return errors.New("db down") },
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type %q", ct)
	}
	if strings.Contains(rec.Body.String(), "db down") {
		t.Fatal("internal error text leaked to the client")
	}
}

func TestHealthzNeverCallsReady(t *testing.T) {
	called := false
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Ready: func(context.Context) error { called = true; return nil },
	})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if called {
		t.Fatal("/healthz must not check dependencies (it would wake the database)")
	}
}

func TestModuleRoutesAreMounted(t *testing.T) {
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /v1/ping", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
		},
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/ping", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestProbes(t *testing.T) {
	for _, path := range []string{"/healthz", "/readyz"} {
		rec := httptest.NewRecorder()
		testRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Fatalf("%s: content-type %q", path, ct)
		}
	}
}

func TestUnknownRouteIs404JSON(t *testing.T) {
	rec := httptest.NewRecorder()
	testRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/nope", nil))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "not_found") {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func TestRequestIDGeneratedWhenMissing(t *testing.T) {
	rec := httptest.NewRecorder()
	testRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if id := rec.Header().Get(RequestIDHeader); !strings.HasPrefix(id, "req_") || len(id) != 28 {
		t.Fatalf("unexpected generated id %q", id)
	}
}

func TestRequestIDKeptWhenValidReplacedWhenNot(t *testing.T) {
	cases := []struct {
		in   string
		keep bool
	}{
		{"client-abc-12345", true},
		{"short", false},
		{"bad id with spaces 1234", false},
		{"<script>alert(1)</script>", false},
	}
	for _, c := range cases {
		in, keep := c.in, c.keep
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		req.Header.Set(RequestIDHeader, in)
		rec := httptest.NewRecorder()
		testRouter().ServeHTTP(rec, req)
		got := rec.Header().Get(RequestIDHeader)
		if keep && got != in {
			t.Errorf("%q: should be kept, got %q", in, got)
		}
		if !keep && got == in {
			t.Errorf("%q: should be replaced", in)
		}
	}
}

func TestCORSAllowsOnlyTheWebApp(t *testing.T) {
	h := NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), Options{AllowedOrigins: []string{"https://app.example"}})
	preflight := func(origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodOptions, "/v1/me", nil)
		r.Header.Set("Origin", origin)
		r.Header.Set("Access-Control-Request-Method", "POST")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := preflight("https://app.example")
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Origin") != "https://app.example" ||
		w.Header().Get("Access-Control-Allow-Credentials") != "true" ||
		!strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Settlequill-Merchant") {
		t.Fatalf("allowed preflight: %d %v", w.Code, w.Header())
	}
	if w := preflight("https://evil.example"); w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign origin got CORS headers: %v", w.Header())
	}
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	r.Header.Set("Origin", "https://app.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Header().Get("Access-Control-Allow-Origin") != "https://app.example" || !strings.Contains(w.Header().Get("Vary"), "Origin") {
		t.Fatalf("simple request headers: %v", w.Header())
	}
}
