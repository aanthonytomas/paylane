package httpx

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSON(t *testing.T) {
	type body struct {
		Email string `json:"email"`
		Count int    `json:"count"`
	}
	cases := []struct {
		name, contentType, body, code string
	}{
		{"valid", "application/json; charset=utf-8", `{"email":"a@b.co","count":2}`, ""},
		{"not json", "text/plain", `{}`, "unsupported_media_type"},
		{"unknown field", "application/json", `{"emial":"a@b.co"}`, "validation_failed"},
		{"wrong type", "application/json", `{"count":"two"}`, "validation_failed"},
		{"broken", "application/json", `{"email":`, "validation_failed"},
		{"two objects", "application/json", `{} {}`, "validation_failed"},
		{"too big", "application/json", `{"email":"` + strings.Repeat("a", MaxBody) + `"}`, "body_too_large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
			r.Header.Set("Content-Type", c.contentType)
			var b body
			p := DecodeJSON(httptest.NewRecorder(), r, &b)
			switch {
			case c.code == "" && p != nil:
				t.Fatalf("unexpected problem %+v", p)
			case c.code != "" && (p == nil || p.Code != c.code):
				t.Fatalf("want %s, got %+v", c.code, p)
			}
		})
	}
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"emial":1}`))
	r.Header.Set("Content-Type", "application/json")
	var b body
	if p := DecodeJSON(httptest.NewRecorder(), r, &b); len(p.Errors) != 1 || p.Errors[0].Field != "emial" {
		t.Fatalf("unknown field should be named: %+v", p)
	}
}

func TestWriteJSONIsNeverCached(t *testing.T) {
	w := httptest.NewRecorder()
	WriteJSON(w, 201, map[string]int{"n": 1})
	if w.Code != 201 || w.Header().Get("Cache-Control") != "no-store" || w.Body.String() != "{\"n\":1}\n" {
		t.Fatalf("got %d %v %q", w.Code, w.Header(), w.Body)
	}
}
