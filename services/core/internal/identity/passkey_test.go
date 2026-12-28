package identity

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/fxamacker/cbor/v2"
)

// softKey is a software passkey: what a phone or security key does, in a few lines, so the
// tests exercise the real WebAuthn checks (signature, challenge, origin, RP ID, flags).
type softKey struct {
	priv       *ecdsa.PrivateKey
	credID     []byte
	userHandle []byte
	count      uint32
	rpID       string
	origin     string
}

const (
	flagUP = 0x01 // user present
	flagUV = 0x04 // user verified (PIN, fingerprint, face)
	flagBE = 0x08 // backup eligible
	flagBS = 0x10 // backed up (synced)
	flagAT = 0x40 // attested credential data included
)

var b64 = base64.RawURLEncoding

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{priv: priv, credID: id, rpID: "web.example.test", origin: origin}
}

func (k *softKey) authData(flags byte, attested bool) []byte {
	h := sha256.Sum256([]byte(k.rpID))
	b := append(h[:], flags)
	b = binary.BigEndian.AppendUint32(b, k.count)
	if attested {
		pub, _ := k.priv.PublicKey.ECDH()
		raw := pub.Bytes() // 0x04 || X || Y
		cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:]})
		b = append(b, make([]byte, 16)...) // AAGUID: none
		b = binary.BigEndian.AppendUint16(b, uint16(len(k.credID)))
		b = append(b, k.credID...)
		b = append(b, cose...)
	}
	return b
}

func (k *softKey) clientData(typ, challenge string) []byte {
	b, _ := json.Marshal(map[string]string{"type": typ, "challenge": challenge, "origin": k.origin})
	return b
}

// create answers a registration prompt.
func (k *softKey) create(t *testing.T, opts map[string]any) json.RawMessage {
	t.Helper()
	pk := opts["publicKey"].(map[string]any)
	user := pk["user"].(map[string]any)
	handle, err := b64.DecodeString(user["id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	k.userHandle = handle
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{},
		"authData": k.authData(flagUP|flagUV|flagBE|flagBS|flagAT, true)})
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(k.clientData("webauthn.create", pk["challenge"].(string))),
			"attestationObject": b64.EncodeToString(att),
			"transports":        []string{"internal"},
		},
	})
	return out
}

// get answers a sign-in or confirm prompt.
func (k *softKey) get(t *testing.T, opts map[string]any) json.RawMessage {
	t.Helper()
	pk := opts["publicKey"].(map[string]any)
	ad := k.authData(flagUP|flagUV|flagBE|flagBS, false)
	cd := k.clientData("webauthn.get", pk["challenge"].(string))
	cdHash := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), cdHash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(cd),
			"authenticatorData": b64.EncodeToString(ad),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(k.userHandle),
		},
	})
	return out
}

type prompt struct {
	CeremonyID string         `json:"ceremony_id"`
	Options    map[string]any `json:"options"`
}

func (f *fixture) prompt(t *testing.T, path string, cookie *http.Cookie, wantCode int) prompt {
	t.Helper()
	w := f.do(t, "POST", path, `{}`, cookie, nil)
	if w.Code != wantCode {
		t.Fatalf("%s = %d %s", path, w.Code, w.Body)
	}
	var p prompt
	_ = json.Unmarshal(w.Body.Bytes(), &p)
	return p
}

func answer(ceremony string, cred json.RawMessage, name string) string {
	b, _ := json.Marshal(map[string]any{"ceremony_id": ceremony, "credential": cred, "name": name})
	return string(b)
}

func (f *fixture) addPasskey(t *testing.T, k *softKey, cookie *http.Cookie, name string) string {
	t.Helper()
	p := f.prompt(t, "/v1/me/passkeys/options", cookie, http.StatusOK)
	w := f.do(t, "POST", "/v1/me/passkeys", answer(p.CeremonyID, k.create(t, p.Options), name), cookie, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add passkey = %d %s", w.Code, w.Body)
	}
	var pk Passkey
	_ = json.Unmarshal(w.Body.Bytes(), &pk)
	return pk.ID
}

func (f *fixture) me(t *testing.T, cookie *http.Cookie) map[string]any {
	t.Helper()
	w := f.do(t, "GET", "/v1/me", "", cookie, nil)
	if w.Code != 200 {
		t.Fatalf("me = %d %s", w.Code, w.Body)
	}
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return m
}

func sessionCookie(t *testing.T, res *http.Response) *http.Cookie {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == CookieName {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func TestPasskeyAddSignInConfirmAndRemove(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	emailSession := f.signUp(t, "owner@example.com", "Acme")
	k := newSoftKey(t)

	// Adding the first passkey from a fresh sign-in also confirms that session.
	id := f.addPasskey(t, k, emailSession, "Work laptop")
	if s := f.me(t, emailSession)["session"].(map[string]any); s["passkey_verified_at"] == nil {
		t.Fatal("session not confirmed after adding a passkey")
	}
	w := f.do(t, "GET", "/v1/me/passkeys", "", emailSession, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"Work laptop"`) || !strings.Contains(w.Body.String(), `"synced":true`) {
		t.Fatalf("list = %d %s", w.Code, w.Body)
	}
	if sent := f.mail.Sent(); !strings.Contains(sent[len(sent)-1].Subject, "passkey was added") {
		t.Fatalf("no added-passkey email: %q", sent[len(sent)-1].Subject)
	}

	// Sign in with the passkey alone: the new session is already confirmed.
	p := f.prompt(t, "/v1/auth/passkeys/sign-in/options", nil, http.StatusOK)
	w = f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, k.get(t, p.Options), ""), nil, nil)
	if w.Code != 200 {
		t.Fatalf("passkey sign-in = %d %s", w.Code, w.Body)
	}
	passkeySession := sessionCookie(t, w.Result())
	if f.me(t, passkeySession)["session"].(map[string]any)["passkey_verified_at"] == nil {
		t.Fatal("passkey sign-in session not confirmed")
	}
	// The prompt is used up.
	w = f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, k.get(t, p.Options), ""), nil, nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "passkey_failed") {
		t.Fatalf("reused prompt = %d %s", w.Code, w.Body)
	}

	// A later email-only session must confirm before it can remove passkeys.
	if w := f.do(t, "POST", "/v1/auth/sign-in", `{"email":"owner@example.com"}`, nil, nil); w.Code != http.StatusAccepted {
		t.Fatal(w.Code)
	}
	w = f.do(t, "POST", "/v1/auth/verify", `{"token":"`+f.lastToken(t)+`"}`, nil, nil)
	plain := sessionCookie(t, w.Result())
	if w := f.do(t, "DELETE", "/v1/me/passkeys/"+id, `{}`, plain, nil); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "passkey_required") {
		t.Fatalf("remove unconfirmed = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "POST", "/v1/me/passkeys/options", `{}`, plain, nil); w.Code != http.StatusForbidden {
		t.Fatalf("add second passkey unconfirmed = %d", w.Code)
	}
	p = f.prompt(t, "/v1/auth/passkeys/confirm/options", plain, http.StatusOK)
	if w := f.do(t, "POST", "/v1/auth/passkeys/confirm", answer(p.CeremonyID, k.get(t, p.Options), ""), plain, nil); w.Code != 200 {
		t.Fatalf("confirm = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "DELETE", "/v1/me/passkeys/"+id, `{}`, plain, nil); w.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "DELETE", "/v1/me/passkeys/"+id, `{}`, plain, nil); w.Code != http.StatusNotFound {
		t.Fatalf("remove again = %d", w.Code)
	}

	var actions []string
	rows, _ := f.auditPool.Query(ctx, "SELECT action FROM event WHERE action LIKE 'identity.passkey.%' ORDER BY occurred_at, id")
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		actions = append(actions, a)
	}
	if strings.Join(actions, ",") != "identity.passkey.added,identity.passkey.removed" {
		t.Fatalf("audit = %v", actions)
	}
}

func TestFirstPasskeyNeedsARecentSignIn(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	cookie := f.signUp(t, "late@example.com", "Late Co")
	if _, err := f.pool.Exec(ctx, "UPDATE session SET created_at = now() - interval '1 hour'"); err != nil {
		t.Fatal(err)
	}
	w := f.do(t, "POST", "/v1/me/passkeys/options", `{}`, cookie, nil)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "recent_sign_in_required") {
		t.Fatalf("stale session = %d %s", w.Code, w.Body)
	}
	if w := f.do(t, "POST", "/v1/auth/passkeys/confirm/options", `{}`, cookie, nil); w.Code != http.StatusConflict {
		t.Fatalf("confirm with no passkey = %d", w.Code)
	}
}

func TestPasskeyAnswersMustMatchTheirPrompt(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	alice := f.signUp(t, "alice@example.com", "Alice Co")
	bob := f.signUp(t, "bob@example.com", "Bob Co")
	k := newSoftKey(t)

	// A prompt opened by Alice cannot be answered in Bob's session.
	p := f.prompt(t, "/v1/me/passkeys/options", alice, http.StatusOK)
	if w := f.do(t, "POST", "/v1/me/passkeys", answer(p.CeremonyID, k.create(t, p.Options), ""), bob, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("cross-account answer = %d %s", w.Code, w.Body)
	}

	// An answer made for another site is refused.
	p = f.prompt(t, "/v1/me/passkeys/options", alice, http.StatusOK)
	phish := *k
	phish.origin = "https://evil.example"
	if w := f.do(t, "POST", "/v1/me/passkeys", answer(p.CeremonyID, phish.create(t, p.Options), ""), alice, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("wrong origin = %d %s", w.Code, w.Body)
	}

	f.addPasskey(t, k, alice, "")
	// Registering the same authenticator twice is refused by the browser via the exclude list,
	// and by the database if a client ignores it.
	p = f.prompt(t, "/v1/me/passkeys/options", alice, http.StatusOK)
	if w := f.do(t, "POST", "/v1/me/passkeys", answer(p.CeremonyID, k.create(t, p.Options), ""), alice, nil); w.Code != http.StatusConflict {
		t.Fatalf("duplicate = %d %s", w.Code, w.Body)
	}

	// A sign counter that goes backwards suggests a cloned key.
	k.count = 5
	p = f.prompt(t, "/v1/auth/passkeys/sign-in/options", nil, http.StatusOK)
	if w := f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, k.get(t, p.Options), ""), nil, nil); w.Code != 200 {
		t.Fatalf("counter 5 = %d %s", w.Code, w.Body)
	}
	k.count = 3
	p = f.prompt(t, "/v1/auth/passkeys/sign-in/options", nil, http.StatusOK)
	if w := f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, k.get(t, p.Options), ""), nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("counter went backwards = %d %s", w.Code, w.Body)
	}

	// Disabled accounts cannot sign in with a passkey.
	k.count = 9
	if _, err := f.pool.Exec(ctx, "UPDATE account SET disabled_at = now() WHERE email = 'alice@example.com'"); err != nil {
		t.Fatal(err)
	}
	p = f.prompt(t, "/v1/auth/passkeys/sign-in/options", nil, http.StatusOK)
	if w := f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, k.get(t, p.Options), ""), nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("disabled account = %d %s", w.Code, w.Body)
	}

	// Malformed bodies are validation errors, not crashes.
	if w := f.do(t, "POST", "/v1/auth/passkeys/sign-in", `{"ceremony_id":"x"}`, nil, nil); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusBadRequest {
		t.Fatalf("missing credential = %d", w.Code)
	}
	p = f.prompt(t, "/v1/auth/passkeys/sign-in/options", nil, http.StatusOK)
	if w := f.do(t, "POST", "/v1/auth/passkeys/sign-in", answer(p.CeremonyID, json.RawMessage(`{"id":"x"}`), ""), nil, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("garbage credential = %d", w.Code)
	}
}

func TestPasskeyLimitComesFromSettings(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	cookie := f.signUp(t, "max@example.com", "Max Co")
	f.addPasskey(t, newSoftKey(t), cookie, "one")
	if _, err := f.pool.Exec(ctx, "INSERT INTO passkey (id, account_id, credential_id, name, credential) SELECT 'pky_x'||g, account_id, decode(md5(g::text),'hex'), 'filler', credential FROM passkey, generate_series(2, 10) g"); err != nil {
		t.Fatal(err)
	}
	if w := f.do(t, "POST", "/v1/me/passkeys/options", `{}`, cookie, nil); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "passkey_limit") {
		t.Fatalf("over limit = %d %s", w.Code, w.Body)
	}
}

func TestFirstPlatformOwnerComesFromConfigOnce(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if ok, err := f.svc.EnsurePlatformOwner(ctx, "Founder@Example.com"); err != nil || ok {
		t.Fatalf("before sign-up = %v %v", ok, err)
	}
	f.signUp(t, "founder@example.com", "Founder Co")
	f.signUp(t, "second@example.com", "Second Co")
	if ok, err := f.svc.EnsurePlatformOwner(ctx, "Founder@Example.com"); err != nil || !ok {
		t.Fatalf("after sign-up = %v %v", ok, err)
	}
	// Once anyone is a platform admin, the setting does nothing, so changing it later cannot
	// hand the platform to someone else.
	if ok, err := f.svc.EnsurePlatformOwner(ctx, "second@example.com"); err != nil || ok {
		t.Fatalf("second grant = %v %v", ok, err)
	}
	var n int
	_ = f.pool.QueryRow(ctx, "SELECT count(*) FROM platform_member").Scan(&n)
	if n != 1 {
		t.Fatalf("platform members = %d", n)
	}
	if _, err := f.svc.EnsurePlatformOwner(ctx, "not-an-email"); err == nil {
		t.Fatal("bad email accepted")
	}
}
