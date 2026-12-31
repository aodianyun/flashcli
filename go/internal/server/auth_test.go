package server

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newAuthTestServer(t *testing.T) *Server {
	t.Helper()
	s := newFlowServer(t, &staticLauncher{endpoint: "http://127.0.0.1:1"})
	s.ManagementAuth = true
	s.AuthPath = filepath.Join(t.TempDir(), "auth.db")
	t.Cleanup(s.closeAuth)
	return s
}

func login(t *testing.T, h http.Handler, user, password string) (int, map[string]any) {
	t.Helper()
	rec, body := call(t, h, http.MethodPost, "/api/v1/auth/login",
		`{"username":"`+user+`","password":"`+md5Hex(password)+`"}`)
	return rec.Code, body
}

func TestAuthDefaultAccountLoginAndManagementGate(t *testing.T) {
	s := newAuthTestServer(t)
	h := s.Handler()

	if md5Hex("888888") != authDefaultPasswordMD5 {
		t.Fatalf("default password digest mismatch")
	}

	// Management routes require a token: missing -> 403, invalid -> 403.
	rec, body := call(t, h, http.MethodGet, "/api/v1/models", "")
	if rec.Code != http.StatusForbidden || body["code"] != "auth_required" {
		t.Fatalf("no token = %d: %s", rec.Code, rec.Body.String())
	}
	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/models", "", map[string]string{"Authorization": "Bearer nope"})
	if rec.Code != http.StatusForbidden || body["code"] != "invalid_token" {
		t.Fatalf("bad token = %d: %s", rec.Code, rec.Body.String())
	}

	// Unauthenticated service routes stay open.
	if rec, _ := call(t, h, http.MethodGet, "/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("health = %d", rec.Code)
	}

	// Wrong password, wrong user, and non-md5 values are rejected.
	if code, _ := login(t, h, "admin", "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", code)
	}
	if code, _ := login(t, h, "root", "888888"); code != http.StatusUnauthorized {
		t.Fatalf("wrong user = %d", code)
	}
	if rec, _ := call(t, h, http.MethodPost, "/api/v1/auth/login", `{"username":"admin","password":"888888"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("plaintext password = %d", rec.Code)
	}

	// First login with admin / md5(888888); uppercase hex is accepted.
	rec, body = call(t, h, http.MethodPost, "/api/v1/auth/login",
		`{"username":"admin","password":"`+strings.ToUpper(authDefaultPasswordMD5)+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
	token, _ := body["token"].(string)
	if len(token) != 64 || body["token_type"] != "Bearer" || body["expires_in"] != float64(86400) || body["username"] != "admin" {
		t.Fatalf("session = %v", body)
	}
	expires, err := time.Parse(time.RFC3339, body["expires_at"].(string))
	if err != nil || time.Until(expires) < 23*time.Hour || time.Until(expires) > 25*time.Hour {
		t.Fatalf("expires_at = %v (%v)", body["expires_at"], err)
	}

	// Both header forms authorize management routes.
	for _, hdr := range []map[string]string{{"Authorization": "Bearer " + token}, {"X-Flashcli-Token": token}} {
		if rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/models", "", hdr); rec.Code != http.StatusOK {
			t.Fatalf("authorized %v = %d: %s", hdr, rec.Code, rec.Body.String())
		}
	}
	auth := map[string]string{"Authorization": "Bearer " + token}
	rec, body = analyticsCall(t, h, http.MethodGet, "/api/v1/auth/account", "", auth)
	if rec.Code != http.StatusOK || body["username"] != "admin" || body["default_password"] != true {
		t.Fatalf("account = %d: %s", rec.Code, rec.Body.String())
	}

	// Account management beyond the password does not exist.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/auth/account"},
		{http.MethodDelete, "/api/v1/auth/account"},
		{http.MethodPost, "/api/v1/auth/users"},
	} {
		rec, _ := analyticsCall(t, h, tc.method, tc.path, `{}`, auth)
		if rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d", tc.method, tc.path, rec.Code)
		}
	}

	// The /v1 AI gateway does not require a login token.
	rec, _ = call(t, h, http.MethodGet, "/v1/models", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway /v1/models = %d: %s", rec.Code, rec.Body.String())
	}

	// WebSocket token query is accepted for the browser handshake only.
	rec, _ = call(t, h, http.MethodGet, "/api/v1/models?token="+token, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("query token on REST route = %d", rec.Code)
	}

	// Logout revokes the token.
	if rec, _ := analyticsCall(t, h, http.MethodPost, "/api/v1/auth/logout", "", auth); rec.Code != http.StatusOK {
		t.Fatalf("logout = %d", rec.Code)
	}
	if rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/models", "", auth); rec.Code != http.StatusForbidden {
		t.Fatalf("after logout = %d", rec.Code)
	}
}

func TestAuthPasswordChangeStorageAndLoginRecords(t *testing.T) {
	s := newAuthTestServer(t)
	h := s.Handler()

	_, first := login(t, h, "admin", "888888")
	tokenA := first["token"].(string)
	_, second := login(t, h, "admin", "888888")
	tokenB := second["token"].(string)
	authA := map[string]string{"Authorization": "Bearer " + tokenA}
	authB := map[string]string{"Authorization": "Bearer " + tokenB}

	// Wrong old password and malformed new password are rejected.
	rec, body := analyticsCall(t, h, http.MethodPut, "/api/v1/auth/password",
		`{"old_password":"`+md5Hex("bad")+`","new_password":"`+md5Hex("n3w-pass")+`"}`, authA)
	if rec.Code != http.StatusBadRequest || body["code"] != "invalid_old_password" {
		t.Fatalf("wrong old = %d: %s", rec.Code, rec.Body.String())
	}
	rec, body = analyticsCall(t, h, http.MethodPut, "/api/v1/auth/password",
		`{"old_password":"`+md5Hex("888888")+`","new_password":"plain"}`, authA)
	if rec.Code != http.StatusBadRequest || body["code"] != "invalid_password_format" {
		t.Fatalf("bad new = %d: %s", rec.Code, rec.Body.String())
	}
	// Changing the password needs a session.
	if rec, _ := call(t, h, http.MethodPut, "/api/v1/auth/password",
		`{"old_password":"`+md5Hex("888888")+`","new_password":"`+md5Hex("n3w-pass")+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("anonymous change = %d", rec.Code)
	}

	rec, _ = analyticsCall(t, h, http.MethodPut, "/api/v1/auth/password",
		`{"old_password":"`+md5Hex("888888")+`","new_password":"`+md5Hex("n3w-pass")+`"}`, authA)
	if rec.Code != http.StatusOK {
		t.Fatalf("change = %d: %s", rec.Code, rec.Body.String())
	}
	// The caller's session survives; other sessions are revoked.
	if rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/auth/account", "", authA); rec.Code != http.StatusOK {
		t.Fatalf("current session after change = %d", rec.Code)
	}
	if rec, _ := analyticsCall(t, h, http.MethodGet, "/api/v1/auth/account", "", authB); rec.Code != http.StatusForbidden {
		t.Fatalf("other session after change = %d", rec.Code)
	}
	if code, _ := login(t, h, "admin", "888888"); code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d", code)
	}
	code, _ := login(t, h, "admin", "n3w-pass")
	if code != http.StatusOK {
		t.Fatalf("new password login = %d", code)
	}

	// The account persists across restarts (new store on the same file).
	s.closeAuth()
	s2 := newFlowServer(t, &staticLauncher{endpoint: "http://127.0.0.1:1"})
	s2.ManagementAuth = true
	s2.AuthPath = s.AuthPath
	t.Cleanup(s2.closeAuth)
	if code, _ := login(t, s2.Handler(), "admin", "n3w-pass"); code != http.StatusOK {
		t.Fatalf("login after restart = %d", code)
	}
	s2.closeAuth()

	// Storage: one account row, salted derived hash, no md5/plain password,
	// and only token hashes.
	db, err := sql.Open("sqlite", s.AuthPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	var hash, salt string
	if err := db.QueryRow("SELECT COUNT(*) FROM auth_account").Scan(&count); err != nil || count != 1 {
		t.Fatalf("account rows = %d (%v)", count, err)
	}
	if err := db.QueryRow("SELECT password_hash, salt FROM auth_account").Scan(&hash, &salt); err != nil {
		t.Fatal(err)
	}
	if hash == md5Hex("n3w-pass") || strings.Contains(hash, "n3w-pass") || len(salt) != authSaltLen*2 || len(hash) != authKDFKeyLen*2 {
		t.Fatalf("stored hash=%q salt=%q", hash, salt)
	}
	var leaked int
	if err := db.QueryRow("SELECT COUNT(*) FROM auth_sessions WHERE token_hash IN (?, ?)", tokenA, tokenB).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("raw tokens stored: %d (%v)", leaked, err)
	}

	// Login records keep every attempt with time and outcome.
	s3 := newAuthTestServer(t)
	s3.AuthPath = s.AuthPath
	h3 := s3.Handler()
	_, fresh := login(t, h3, "admin", "n3w-pass")
	auth := map[string]string{"Authorization": "Bearer " + fresh["token"].(string)}
	rec, body = analyticsCall(t, h3, http.MethodGet, "/api/v1/auth/logins?limit=100", "", auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("logins = %d: %s", rec.Code, rec.Body.String())
	}
	logins, _ := body["logins"].([]any)
	if len(logins) < 5 || body["total"].(float64) < 5 {
		t.Fatalf("login records = %s", rec.Body.String())
	}
	latest := logins[0].(map[string]any)
	if latest["success"] != true || latest["username"] != "admin" || latest["time"] == "" || latest["expires_at"] == "" {
		t.Fatalf("latest record = %v", latest)
	}
	sawFailure := false
	for _, raw := range logins {
		if item := raw.(map[string]any); item["success"] == false && item["reason"] == "invalid_credentials" {
			sawFailure = true
		}
	}
	if !sawFailure {
		t.Fatalf("failed attempt not recorded: %s", rec.Body.String())
	}
	if rec, _ := analyticsCall(t, h3, http.MethodGet, "/api/v1/auth/logins?limit=0", "", auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 = %d", rec.Code)
	}
}

func TestAuthTokenExpiresAfter24Hours(t *testing.T) {
	store, err := openAuthStore(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now()
	store.now = func() time.Time { return now }
	ctx := context.Background()
	session, err := store.Login(ctx, "admin", authDefaultPasswordMD5, "127.0.0.1", "test")
	if err != nil {
		t.Fatal(err)
	}
	store.now = func() time.Time { return now.Add(authTokenTTL - time.Minute) }
	if err := store.Validate(ctx, session.Token); err != nil {
		t.Fatalf("token before expiry: %v", err)
	}
	store.now = func() time.Time { return now.Add(authTokenTTL + time.Second) }
	if err := store.Validate(ctx, session.Token); err == nil {
		t.Fatal("token valid after 24 hours")
	}
}

func TestManagementAuthIsOptIn(t *testing.T) {
	t.Setenv("FLASHCLI_HOME", t.TempDir())
	if New("127.0.0.1:0").ManagementAuth {
		t.Fatal("management auth must be off by default")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"addr":"127.0.0.1:0","management_auth":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewFromConfig(cfg)
	if !s.ManagementAuth || !s.authEnabled() {
		t.Fatal("management_auth config must enable login sessions")
	}
}
