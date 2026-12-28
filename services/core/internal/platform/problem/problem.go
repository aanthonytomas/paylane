// Package problem writes API errors as RFC 9457 problem details
// (Content-Type: application/problem+json).
//
// Every problem has a stable machine-readable Code that clients branch on, a short Title,
// and an optional Detail written for the developer reading it: what went wrong and how to
// fix it. The Type URI points at the error's entry in the public docs.
package problem

import (
	"encoding/json"
	"net/http"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

// TypeBase is the docs page that documents every error code.
const TypeBase = "https://settlequill.anthonytomas.com/docs/errors#"

// FieldError points at one invalid input field.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Problem is an RFC 9457 problem details object with Settlequill extensions.
type Problem struct {
	Type      string       `json:"type"`
	Title     string       `json:"title"`
	Status    int          `json:"status"`
	Detail    string       `json:"detail,omitempty"`
	Instance  string       `json:"instance,omitempty"`
	Code      string       `json:"code"`
	RequestID string       `json:"request_id,omitempty"`
	Errors    []FieldError `json:"errors,omitempty"`
}

// New builds a problem. code is a stable snake_case identifier such as "idempotency_key_reused".
func New(status int, code, title, detail string) *Problem {
	return &Problem{Type: TypeBase + code, Title: title, Status: status, Detail: detail, Code: code}
}

// Error lets a *Problem travel as an error through service layers.
func (p *Problem) Error() string { return p.Code + ": " + p.Detail }

// WithFields attaches field-level validation errors.
func (p *Problem) WithFields(errs ...FieldError) *Problem {
	p.Errors = append(p.Errors, errs...)
	return p
}

// NotFound is returned when the resource does not exist or the caller may not see it.
func NotFound(detail string) *Problem {
	return New(http.StatusNotFound, "not_found", "Not found", detail)
}

// Validation is returned when input fails validation; errs point at the fields.
func Validation(detail string, errs ...FieldError) *Problem {
	return New(http.StatusUnprocessableEntity, "validation_failed", "Request is not valid", detail).WithFields(errs...)
}

// Unauthenticated is returned when no valid session or API key was sent.
func Unauthenticated(detail string) *Problem {
	return New(http.StatusUnauthorized, "unauthenticated", "Sign-in required", detail)
}

// Forbidden is returned when the caller is known but lacks the permission.
func Forbidden(detail string) *Problem {
	return New(http.StatusForbidden, "forbidden", "Not allowed", detail)
}

// Unavailable is returned when a dependency is down or still starting.
func Unavailable(detail string) *Problem {
	return New(http.StatusServiceUnavailable, "unavailable", "Temporarily unavailable", detail)
}

// Internal is returned for unexpected failures. It never leaks internal details.
func Internal() *Problem {
	return New(http.StatusInternalServerError, "internal_error", "Something failed on our side",
		"The error was recorded. Retry with the same Idempotency-Key, or quote the request_id to support.")
}

// Write sends p as the response. The request ID and path are filled in from r.
func Write(w http.ResponseWriter, r *http.Request, p *Problem) {
	out := *p
	out.RequestID = reqid.From(r.Context())
	if out.Instance == "" {
		out.Instance = r.URL.Path
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(out.Status)
	_ = json.NewEncoder(w).Encode(out)
}
