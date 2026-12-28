// Package gateway is the public HTTP edge of Settlequill core: probes, request IDs,
// access logs, and (in later phases) auth, rate limiting and routing to modules.
package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

// RequestIDHeader is echoed back on every response so callers can quote it in support tickets.
const RequestIDHeader = reqid.Header

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

// ReadyFunc reports whether the service can do useful work (database reachable,
// migrations applied). It must be fast; /readyz gives it two seconds.
type ReadyFunc func(ctx context.Context) error

// Options configures the router.
type Options struct {
	// Ready backs /readyz. Nil means the service has no dependencies to check yet.
	Ready ReadyFunc
	// Routes lets modules register their handlers on the shared mux.
	Routes func(mux *http.ServeMux)
	// AllowedOrigins may call the API from a browser with cookies (the web app's origin).
	AllowedOrigins []string
}

// NewRouter returns the HTTP handler for the core service.
//
// /healthz answers from memory only: Upptime polls it every 30 minutes, and touching the
// database there would wake Neon and spend its compute hours (ADR-0002). /readyz checks
// dependencies and is what deploys and operators use.
func NewRouter(logger *slog.Logger, opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if opts.Ready != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := opts.Ready(ctx); err != nil {
				logger.Warn("not ready", "request_id", reqid.From(r.Context()), "err", err)
				problem.Write(w, r, problem.Unavailable("A dependency is not reachable yet. Retry in a few seconds."))
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	if opts.Routes != nil {
		opts.Routes(mux)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		problem.Write(w, r, problem.NotFound("No endpoint matches "+r.Method+" "+r.URL.Path+". Check the API reference for available paths."))
	})
	return withRequestID(withAccessLog(logger, withCORS(opts.AllowedOrigins, mux)))
}

// withCORS lets the listed origins call the API with credentials. Preflights from other
// origins get no CORS headers, so browsers block them.
func withCORS(allowed []string, next http.Handler) http.Handler {
	ok := make(map[string]bool, len(allowed))
	for _, o := range allowed {
		ok[o] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		h := w.Header()
		h.Add("Vary", "Origin")
		if origin != "" && ok[origin] {
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Expose-Headers", RequestIDHeader+", Retry-After")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if ok[origin] {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Idempotency-Key, Settlequill-Merchant, "+RequestIDHeader)
				h.Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withRequestID keeps a well-formed inbound X-Request-Id or generates a new one.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !validRequestID.MatchString(id) {
			id = newRequestID()
		}
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r.WithContext(reqid.With(r.Context(), id)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func withAccessLog(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			return
		}
		logger.Info("request",
			"request_id", reqid.From(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func newRequestID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "req_" + hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
