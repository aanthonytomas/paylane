package problem

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

func TestWriteProducesRFC9457Body(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/payments", nil)
	r = r.WithContext(reqid.With(r.Context(), "req_test123"))
	w := httptest.NewRecorder()

	Write(w, r, Validation("amount must be positive", FieldError{Field: "amount", Code: "too_small", Message: "Use at least 1."}))

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content-type = %q", ct)
	}
	var got Problem
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != TypeBase+"validation_failed" || got.Code != "validation_failed" {
		t.Fatalf("type/code = %q/%q", got.Type, got.Code)
	}
	if got.RequestID != "req_test123" || got.Instance != "/v1/payments" {
		t.Fatalf("request_id/instance = %q/%q", got.RequestID, got.Instance)
	}
	if len(got.Errors) != 1 || got.Errors[0].Field != "amount" {
		t.Fatalf("errors = %+v", got.Errors)
	}
}

func TestWriteDoesNotMutateSharedProblem(t *testing.T) {
	p := NotFound("no such payment")
	r := httptest.NewRequest(http.MethodGet, "/v1/payments/x", nil)
	Write(httptest.NewRecorder(), r, p)
	if p.Instance != "" || p.RequestID != "" {
		t.Fatal("Write changed the caller's problem")
	}
}
