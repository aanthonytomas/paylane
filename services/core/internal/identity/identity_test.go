package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aanthonytomas/settlequill/services/core/internal/audit"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/actor"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/dbtest"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/mail"
	"github.com/aanthonytomas/settlequill/services/core/internal/platform/problem"
	"github.com/aanthonytomas/settlequill/services/core/internal/settings"
)

const origin = "https://web.example.test"

type fixture struct {
	svc       *Service
	pool      *pgxpool.Pool
	auditPool *pgxpool.Pool
	mail      *mail.Recorder
	handler   http.Handler
}

func setup(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	auditPool := d.Module("audit", audit.Migrations())
	st := settings.New(d.Module("settings", settings.Migrations()))
	if err := st.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	pool := d.Module("identity", Migrations())
	rec := &mail.Recorder{}
	svc, err := New(pool, st, Config{WebOrigin: origin, Mailer: rec})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	svc.Routes(mux)
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a, _ := actor.From(r.Context())
		_ = json.NewEncoder(w).Encode(a)
	})
	mux.Handle("GET /test/member", svc.RequireMember(echo))
	mux.Handle("GET /test/admin", svc.RequirePlatformAdmin(echo))
	return &fixture{svc: svc, pool: pool, auditPool: auditPool, mail: rec, handler: mux}
}

var tokenRe = regexp.MustCompile(`#token=([A-Za-z0-9_-]+)`)

func (f *fixture) lastToken(t *testing.T) string {
	t.Helper()
	sent := f.mail.Sent()
	if len(sent) == 0 {
		t.Fatal("no email sent")
	}
	m := tokenRe.FindStringSubmatch(sent[len(sent)-1].Text)
	if m == nil {
		t.Fatalf("last email has no link: %q", sent[len(sent)-1].Text)
	}
	return m[1]
}

func (f *fixture) do(t *testing.T, method, path, body string, cookie *http.Cookie, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

// signUp runs the whole browser flow and returns the session cookie.
func (f *fixture) signUp(t *testing.T, email, business string) *http.Cookie {
	t.Helper()
	if w := f.do(t, "POST", "/v1/auth/sign-up", `{"email":"`+email+`","business_name":"`+business+`"}`, nil, nil); w.Code != http.StatusAccepted {
		t.Fatalf("sign-up: %d %s", w.Code, w.Body)
	}
	w := f.do(t, "POST", "/v1/auth/verify", `{"token":"`+f.lastToken(t)+`"}`, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == CookieName {
			if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("cookie flags: %+v", c)
			}
			return c
		}
	}
	t.Fatal("verify set no session cookie")
	return nil
}

func problemCode(t *testing.T, err error) string {
	t.Helper()
	var p *problem.Problem
	if !errors.As(err, &p) {
		t.Fatalf("want a problem, got %v", err)
	}
	return p.Code
}

func TestSignUpCreatesBusinessOwnerAndSession(t *testing.T) {
	f := setup(t)
	cookie := f.signUp(t, " Ana@Example.com ", "Ana's  Bakery")

	if subj := f.mail.Sent()[0].Subject; subj != "Finish creating Ana's Bakery on Settlequill" {
		t.Fatalf("subject = %q", subj)
	}
	w := f.do(t, "GET", "/v1/me", "", cookie, nil)
	var me struct {
		Account     Account      `json:"account"`
		Memberships []Membership `json:"memberships"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &me)
	if w.Code != 200 || me.Account.Email != "ana@example.com" || len(me.Memberships) != 1 || me.Memberships[0].RoleKey != "owner" {
		t.Fatalf("me = %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("account responses must not be cached")
	}

	events, err := audit.NewReader(f.auditPool).List(context.Background(), audit.Query{MerchantID: me.Memberships[0].MerchantID, Limit: 5})
	if err != nil || len(events) != 1 || events[0].Action != "identity.merchant.created" || events[0].ActorID != me.Account.ID {
		t.Fatalf("audit = %+v, %v", events, err)
	}

	// The link worked once.
	_, _, _, err = f.svc.Verify(context.Background(), f.lastToken(t), "")
	if problemCode(t, err) != "link_invalid" {
		t.Fatal("a used link must be rejected")
	}
}

func TestSignInNeverRevealsWhetherAnAccountExists(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.svc.RequestSignIn(ctx, "nobody@example.com"); err != nil {
		t.Fatal(err)
	}
	notice := f.mail.Sent()[0]
	if notice.Subject != "Sign-in attempt on Settlequill" || tokenRe.MatchString(notice.Text) {
		t.Fatalf("unknown email got %+v", notice)
	}

	f.signUp(t, "ana@example.com", "Bakery")
	if err := f.svc.RequestSignIn(ctx, "ana@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := f.svc.Verify(ctx, f.lastToken(t), ""); err != nil {
		t.Fatalf("sign-in link: %v", err)
	}

	// Signing up again with a known email sends a sign-in link and creates nothing.
	if err := f.svc.RequestSignUp(ctx, "ana@example.com", "Second shop"); err != nil {
		t.Fatal(err)
	}
	if subj := f.mail.Sent()[len(f.mail.Sent())-1].Subject; subj != "You already have a Settlequill account" {
		t.Fatalf("subject = %q", subj)
	}
	_, acc, _, err := f.svc.Verify(ctx, f.lastToken(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.svc.Memberships(ctx, acc.ID); len(ms) != 1 {
		t.Fatalf("memberships = %d, want 1", len(ms))
	}
	if err := f.svc.RequestSignIn(ctx, "not-an-email"); problemCode(t, err) != "validation_failed" {
		t.Fatal("a malformed email must be rejected")
	}
}

func TestLinksAreRateLimitedAndExpire(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ { // auth.magic_link.max_per_hour defaults to 5
		if err := f.svc.RequestSignUp(ctx, "ana@example.com", "Bakery"); err != nil {
			t.Fatal(err)
		}
	}
	err := f.svc.RequestSignUp(ctx, "ana@example.com", "Bakery")
	var limited *RateLimited
	if !errors.As(err, &limited) || limited.Status != http.StatusTooManyRequests || limited.RetryAfter <= 0 {
		t.Fatalf("sixth request: %v", err)
	}
	if len(f.mail.Sent()) != 5 {
		t.Fatalf("sent %d emails, want 5", len(f.mail.Sent()))
	}

	token := f.lastToken(t)
	f.svc.now = func() time.Time { return time.Now().Add(16 * time.Minute) } // ttl is 15 minutes
	if _, _, _, err := f.svc.Verify(ctx, token, ""); problemCode(t, err) != "link_invalid" {
		t.Fatal("an expired link must be rejected")
	}
}

func TestNoEmailServerMeansNoPretending(t *testing.T) {
	f := setup(t)
	svc, err := New(f.pool, f.svc.settings, Config{WebOrigin: origin, Mailer: mail.Disabled{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RequestSignIn(context.Background(), "ana@example.com"); problemCode(t, err) != "unavailable" {
		t.Fatal("sign-in without a mailer must answer unavailable")
	}
}

func TestSessionsEndOnSignOutAndWhenIdle(t *testing.T) {
	f := setup(t)
	cookie := f.signUp(t, "ana@example.com", "Bakery")

	// Request forgery guards on state-changing requests.
	r := httptest.NewRequest("POST", "/v1/auth/sign-out", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "text/plain")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain sign-out = %d", w.Code)
	}
	if w := f.do(t, "POST", "/v1/auth/sign-out", "{}", cookie, map[string]string{"Origin": "https://evil.example"}); w.Code != http.StatusForbidden {
		t.Fatalf("foreign origin sign-out = %d", w.Code)
	}

	// Activity after the touch interval is recorded; a long silence ends the session.
	f.svc.now = func() time.Time { return time.Now().Add(6 * time.Minute) }
	if w := f.do(t, "GET", "/v1/me", "", cookie, nil); w.Code != 200 {
		t.Fatalf("me after 6 min = %d", w.Code)
	}
	f.svc.now = func() time.Time { return time.Now().Add(6*time.Minute + 12*time.Hour + time.Minute) }
	if w := f.do(t, "GET", "/v1/me", "", cookie, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("me after 12h idle = %d", w.Code)
	}

	f.svc.now = time.Now
	cookie = f.signUp(t, "ben@example.com", "Cafe")
	if w := f.do(t, "POST", "/v1/auth/sign-out", "{}", cookie, map[string]string{"Origin": origin}); w.Code != http.StatusNoContent {
		t.Fatalf("sign-out = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "GET", "/v1/me", "", cookie, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("me after sign-out = %d", w.Code)
	}
	if w := f.do(t, "GET", "/v1/me", "", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("me without cookie = %d", w.Code)
	}
}

func TestMemberActsForOneMerchantWithItsRolePermissions(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	cookie := f.signUp(t, "ana@example.com", "Bakery")

	var a actor.Actor
	w := f.do(t, "GET", "/test/member", "", cookie, nil)
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	if w.Code != 200 || a.Type != actor.Member || a.MerchantID == "" || !a.Can("settings.merchant.edit") || a.Can("settings.platform.edit") {
		t.Fatalf("owner actor = %d %+v", w.Code, a)
	}
	first := a.MerchantID

	// A second business as viewer: the merchant must now be named.
	var accountID string
	_ = f.pool.QueryRow(ctx, "SELECT id FROM account WHERE email = 'ana@example.com'").Scan(&accountID)
	if _, err := f.pool.Exec(ctx, `WITH m AS (INSERT INTO merchant (id, name) VALUES ('mer_second', 'Cafe') RETURNING id)
		INSERT INTO membership (account_id, merchant_id, role_id) SELECT $1, id, 'rol_viewer' FROM m`, accountID); err != nil {
		t.Fatal(err)
	}
	if w := f.do(t, "GET", "/test/member", "", cookie, nil); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "merchant_required") {
		t.Fatalf("two merchants, no header = %d %s", w.Code, w.Body)
	}
	w = f.do(t, "GET", "/test/member", "", cookie, map[string]string{MerchantHeader: "mer_second"})
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	if w.Code != 200 || a.MerchantID != "mer_second" || a.Can("settings.merchant.edit") || !a.Can("payments.read") {
		t.Fatalf("viewer actor = %d %+v", w.Code, a)
	}
	if w := f.do(t, "GET", "/test/member", "", cookie, map[string]string{MerchantHeader: "mer_unknown"}); w.Code != http.StatusForbidden {
		t.Fatalf("unknown merchant = %d", w.Code)
	}
	if w := f.do(t, "GET", "/test/member", "", cookie, map[string]string{MerchantHeader: first}); w.Code != 200 {
		t.Fatalf("first merchant = %d", w.Code)
	}
}

func TestPlatformAdminNeedsRoleAndPasskey(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	cookie := f.signUp(t, "ops@example.com", "Ops")
	if w := f.do(t, "GET", "/test/admin", "", cookie, nil); w.Code != http.StatusForbidden {
		t.Fatalf("no platform role = %d", w.Code)
	}
	var accountID string
	_ = f.pool.QueryRow(ctx, "SELECT id FROM account WHERE email = 'ops@example.com'").Scan(&accountID)
	if _, err := f.pool.Exec(ctx, "INSERT INTO platform_member (account_id, role_id) VALUES ($1, 'rol_platform_owner')", accountID); err != nil {
		t.Fatal(err)
	}
	if w := f.do(t, "GET", "/test/admin", "", cookie, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "passkey_required") {
		t.Fatalf("no passkey = %d %s", w.Code, w.Body)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE session SET passkey_verified_at = now() WHERE account_id = $1", accountID); err != nil {
		t.Fatal(err)
	}
	var a actor.Actor
	w := f.do(t, "GET", "/test/admin", "", cookie, nil)
	_ = json.Unmarshal(w.Body.Bytes(), &a)
	if w.Code != 200 || a.Type != actor.PlatformAdmin || !a.Can("settings.platform.edit") || a.MerchantID != "" {
		t.Fatalf("admin actor = %d %+v", w.Code, a)
	}
}

func TestDatabaseKeepsRoleScopesApart(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.signUp(t, "ana@example.com", "Bakery")
	var accountID, merchantID string
	_ = f.pool.QueryRow(ctx, "SELECT account_id, merchant_id FROM membership").Scan(&accountID, &merchantID)

	cases := map[string]string{
		"platform role in a merchant":          "UPDATE membership SET role_id = 'rol_platform_owner'",
		"merchant role on platform":            "INSERT INTO platform_member (account_id, role_id) VALUES ('" + accountID + "', 'rol_owner')",
		"platform permission on merchant role": "INSERT INTO role_permission VALUES ('rol_viewer', 'settings.platform.edit')",
	}
	for name, stmt := range cases {
		_, err := f.pool.Exec(ctx, stmt)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Errorf("%s: want check_violation, got %v", name, err)
		}
	}
	// Another merchant's custom role cannot be used here.
	if _, err := f.pool.Exec(ctx, "INSERT INTO merchant (id, name) VALUES ('mer_other', 'Other')"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "INSERT INTO role (id, merchant_id, scope, key, name) VALUES ('rol_custom', 'mer_other', 'merchant', 'clerk', 'Clerk')"); err != nil {
		t.Fatal(err)
	}
	_, err := f.pool.Exec(ctx, "UPDATE membership SET role_id = 'rol_custom' WHERE merchant_id = $1", merchantID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("foreign custom role: %v", err)
	}
}
