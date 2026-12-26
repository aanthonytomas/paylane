package gateway

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testRouter() http.Handler {
	return NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)))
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
