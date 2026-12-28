// Package httpx holds small JSON helpers shared by module HTTP handlers.
package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

// MaxBody is the largest JSON body handlers accept.
const MaxBody = 64 << 10

// DecodeJSON reads one JSON object into dst. Unknown fields are rejected so typos surface
// instead of being ignored. The returned problem is ready to write.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) *problem.Problem {
	if !IsJSON(r) {
		return problem.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "Send JSON",
			"Set Content-Type: application/json and send a JSON object.")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		var syntax *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		switch {
		case errors.As(err, &tooBig):
			return problem.New(http.StatusRequestEntityTooLarge, "body_too_large", "Body too large",
				fmt.Sprintf("Send at most %d KB.", MaxBody>>10))
		case errors.As(err, &typeErr):
			return problem.Validation("A field has the wrong type.",
				problem.FieldError{Field: typeErr.Field, Code: "wrong_type", Message: "Expected " + typeErr.Type.String() + "."})
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			field := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
			return problem.Validation("The body has a field this endpoint does not accept.",
				problem.FieldError{Field: field, Code: "unknown_field", Message: "Remove this field."})
		case errors.As(err, &syntax), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
			return problem.Validation("The body is not valid JSON.")
		default:
			return problem.Validation("The body could not be read as JSON.")
		}
	}
	if dec.More() {
		return problem.Validation("Send a single JSON object.")
	}
	return nil
}

// IsJSON reports whether the request declares a JSON body.
func IsJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// WriteJSON writes body with status. Responses that carry account data are never cached.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
