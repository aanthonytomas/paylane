package identity

import (
	"encoding/json"
	"net/http"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/httpx"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
)

// passkeyAnswer is what the web app posts after a passkey prompt: the ceremony it answers and
// the browser's PublicKeyCredential serialized with toJSON().
type passkeyAnswer struct {
	CeremonyID string          `json:"ceremony_id"`
	Credential json.RawMessage `json:"credential"`
	// Name is only read when adding a passkey.
	Name string `json:"name"`
}

func (s *Service) decodeAnswer(w http.ResponseWriter, r *http.Request) (passkeyAnswer, bool) {
	var body passkeyAnswer
	if p := httpx.DecodeJSON(w, r, &body); p != nil {
		problem.Write(w, r, p)
		return body, false
	}
	if body.CeremonyID == "" || len(body.Credential) == 0 {
		problem.Write(w, r, problem.Validation("Send the ceremony_id from the prompt and the credential the browser returned.",
			problem.FieldError{Field: "credential", Code: "required", Message: "Required."}))
		return body, false
	}
	return body, true
}

// emptyBody accepts the {} that option requests send, and nothing else.
func emptyBody(w http.ResponseWriter, r *http.Request) bool {
	var body struct{}
	if p := httpx.DecodeJSON(w, r, &body); p != nil {
		problem.Write(w, r, p)
		return false
	}
	return true
}

func (s *Service) handlePasskeySignInOptions(w http.ResponseWriter, r *http.Request) {
	if !emptyBody(w, r) {
		return
	}
	prompt, err := s.BeginPasskeySignIn(r.Context())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prompt)
}

func (s *Service) handlePasskeySignIn(w http.ResponseWriter, r *http.Request) {
	body, ok := s.decodeAnswer(w, r)
	if !ok {
		return
	}
	sess, acc, raw, err := s.FinishPasskeySignIn(r.Context(), body.CeremonyID, body.Credential, r.UserAgent())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	setSessionCookie(w, raw, sess)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"account": acc, "session": sess})
}

func (s *Service) handlePasskeyConfirmOptions(w http.ResponseWriter, r *http.Request) {
	if !emptyBody(w, r) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	prompt, err := s.BeginPasskeyConfirm(r.Context(), p)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prompt)
}

func (s *Service) handlePasskeyConfirm(w http.ResponseWriter, r *http.Request) {
	body, ok := s.decodeAnswer(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	sess, err := s.FinishPasskeyConfirm(r.Context(), p, body.CeremonyID, body.Credential)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"session": sess})
}

func (s *Service) handleListPasskeys(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	list, err := s.Passkeys(r.Context(), p.Account.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": list})
}

func (s *Service) handlePasskeyOptions(w http.ResponseWriter, r *http.Request) {
	if !emptyBody(w, r) {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	prompt, err := s.BeginPasskeyRegistration(r.Context(), p)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, prompt)
}

func (s *Service) handleAddPasskey(w http.ResponseWriter, r *http.Request) {
	body, ok := s.decodeAnswer(w, r)
	if !ok {
		return
	}
	p, _ := PrincipalFrom(r.Context())
	pk, err := s.FinishPasskeyRegistration(r.Context(), p, body.CeremonyID, body.Name, body.Credential)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, pk)
}

func (s *Service) handleRemovePasskey(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if err := s.RemovePasskey(r.Context(), p, r.PathValue("id")); err != nil {
		s.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
