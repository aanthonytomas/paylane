package identity

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/httpx"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/reqid"
)

// CookieName holds the session token.
const CookieName = "sq_session"

// MerchantHeader names the merchant a member acts for.
const MerchantHeader = "Settlequill-Merchant"

// Routes mounts the sign-in endpoints and the signed-in account endpoints.
func (s *Service) Routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/auth/sign-up", s.handleSignUp)
	mux.HandleFunc("POST /v1/auth/sign-in", s.handleSignIn)
	mux.HandleFunc("POST /v1/auth/verify", s.handleVerify)
	mux.Handle("POST /v1/auth/sign-out", s.RequireAccount(http.HandlerFunc(s.handleSignOut)))
	mux.Handle("GET /v1/me", s.RequireAccount(http.HandlerFunc(s.handleMe)))

	mux.HandleFunc("POST /v1/auth/passkeys/sign-in/options", s.handlePasskeySignInOptions)
	mux.HandleFunc("POST /v1/auth/passkeys/sign-in", s.handlePasskeySignIn)
	mux.Handle("POST /v1/auth/passkeys/confirm/options", s.RequireAccount(http.HandlerFunc(s.handlePasskeyConfirmOptions)))
	mux.Handle("POST /v1/auth/passkeys/confirm", s.RequireAccount(http.HandlerFunc(s.handlePasskeyConfirm)))
	mux.Handle("GET /v1/me/passkeys", s.RequireAccount(http.HandlerFunc(s.handleListPasskeys)))
	mux.Handle("POST /v1/me/passkeys/options", s.RequireAccount(http.HandlerFunc(s.handlePasskeyOptions)))
	mux.Handle("POST /v1/me/passkeys", s.RequireAccount(http.HandlerFunc(s.handleAddPasskey)))
	mux.Handle("DELETE /v1/me/passkeys/{id}", s.RequireAccount(http.HandlerFunc(s.handleRemovePasskey)))
}

// RequireAccount admits any signed-in person. The actor has no merchant and no permissions;
// use it for endpoints about the person themselves.
func (s *Service) RequireAccount(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.signedIn(r)
		if err == nil {
			err = s.keepAlive(r.Context(), &p, "")
		}
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		a := actor.Actor{Type: actor.Member, ID: p.Account.ID}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p, a)))
	})
}

// RequireMember admits a signed-in member acting for one merchant, with that membership's
// permissions on the actor.
func (s *Service) RequireMember(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.signedIn(r)
		var a actor.Actor
		if err == nil {
			a, err = s.memberActor(r.Context(), p.Account.ID, r.Header.Get(MerchantHeader))
		}
		if err == nil {
			err = s.keepAlive(r.Context(), &p, a.MerchantID)
		}
		if err != nil {
			s.writeError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p, a)))
	})
}

// RequirePlatformAdmin admits accounts with a platform role. While auth.admin_requires_passkey
// is on, the session must also have been verified with a passkey.
func (s *Service) RequirePlatformAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := func() error {
			p, err := s.signedIn(r)
			if err != nil {
				return err
			}
			role, perms, err := s.PlatformRole(r.Context(), p.Account.ID)
			if err != nil {
				return err
			}
			if role == "" {
				return problem.Forbidden("This needs a platform admin role.")
			}
			needPasskey, _, err := s.settings.Bool(r.Context(), "auth.admin_requires_passkey", "")
			if err != nil {
				return err
			}
			if needPasskey && p.Session.PasskeyVerifiedAt == nil {
				return problem.New(http.StatusForbidden, "passkey_required", "Passkey required",
					"Platform admin pages need a session confirmed with a passkey. Sign in with your passkey and try again.")
			}
			if err := s.keepAlive(r.Context(), &p, ""); err != nil {
				return err
			}
			a := actor.Actor{Type: actor.PlatformAdmin, ID: p.Account.ID, Permissions: perms}
			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p, a)))
			return nil
		}()
		if err != nil {
			s.writeError(w, r, err)
		}
	})
}

func withPrincipal(ctx context.Context, p Principal, a actor.Actor) context.Context {
	return actor.With(context.WithValue(ctx, principalKey{}, p), a)
}

// signedIn reads the session cookie and, for requests that change state, checks they come
// from the web app (ADR-0008, request forgery).
func (s *Service) signedIn(r *http.Request) (Principal, error) {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
	default:
		if o := r.Header.Get("Origin"); o != "" && o != s.webOrigin {
			return Principal{}, problem.Forbidden("Requests that change data must come from the Settlequill web app.")
		}
		if !httpx.IsJSON(r) {
			return Principal{}, problem.New(http.StatusUnsupportedMediaType, "unsupported_media_type", "Send JSON",
				"Requests that change data must set Content-Type: application/json, even with an empty {} body.")
		}
	}
	c, err := r.Cookie(CookieName)
	if err != nil {
		return Principal{}, errSignedOut()
	}
	return s.authenticate(r.Context(), c.Value)
}

func (s *Service) handleSignUp(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email        string `json:"email"`
		BusinessName string `json:"business_name"`
	}
	if p := httpx.DecodeJSON(w, r, &body); p != nil {
		problem.Write(w, r, p)
		return
	}
	if err := s.RequestSignUp(r.Context(), body.Email, body.BusinessName); err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]string{
		"status": "sent", "message": "Check your inbox for a link to finish creating your business.",
	})
}

func (s *Service) handleSignIn(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if p := httpx.DecodeJSON(w, r, &body); p != nil {
		problem.Write(w, r, p)
		return
	}
	if err := s.RequestSignIn(r.Context(), body.Email); err != nil {
		s.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]string{
		"status": "sent", "message": "If that email has an account, a sign-in link is on its way.",
	})
}

func (s *Service) handleVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if p := httpx.DecodeJSON(w, r, &body); p != nil {
		problem.Write(w, r, p)
		return
	}
	sess, acc, raw, err := s.Verify(r.Context(), body.Token, r.UserAgent())
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	setSessionCookie(w, raw, sess)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"account": acc, "session": sess})
}

func setSessionCookie(w http.ResponseWriter, raw string, sess Session) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: raw, Path: "/", Expires: sess.ExpiresAt,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Service) handleSignOut(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	if err := s.SignOut(r.Context(), p.Session.ID); err != nil {
		s.writeError(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleMe(w http.ResponseWriter, r *http.Request) {
	p, _ := PrincipalFrom(r.Context())
	memberships, err := s.Memberships(r.Context(), p.Account.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	platformRole, _, err := s.PlatformRole(r.Context(), p.Account.ID)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	var role *string
	if platformRole != "" {
		role = &platformRole
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"account": p.Account, "session": p.Session, "memberships": memberships, "platform_role": role,
	})
}

// writeError writes problems as they are and hides everything else behind a 500.
func (s *Service) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var limited *RateLimited
	if errors.As(err, &limited) {
		w.Header().Set("Retry-After", strconv.Itoa(int(limited.RetryAfter.Seconds())))
	}
	var p *problem.Problem
	if errors.As(err, &p) {
		problem.Write(w, r, p)
		return
	}
	s.log.Error("identity request failed", "request_id", reqid.From(r.Context()), "path", r.URL.Path, "err", err)
	problem.Write(w, r, problem.Internal())
}
