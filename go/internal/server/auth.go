package server

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aodianyun/flashcli/go/internal/paths"
)

// Management API authentication: one built-in account stored in SQLite.
//
// Clients send md5(password) as a lowercase hex string. The store never keeps
// that value: it derives PBKDF2-SHA256(md5hex, per-account random salt) and
// saves the derived key plus the salt. Session tokens are random and only
// their SHA-256 is persisted, so a leaked database cannot be replayed.
const (
	authDefaultUsername = "admin"
	// authDefaultPasswordMD5 is md5("888888"), the first-login password.
	authDefaultPasswordMD5 = "21218cca77804d2ba1922c33e0151105"
	authTokenTTL           = 24 * time.Hour
	authKDFIterations      = 100000
	authKDFKeyLen          = 32
	authSaltLen            = 16
)

const authSchema = `
CREATE TABLE IF NOT EXISTS auth_account (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	username TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	salt TEXT NOT NULL,
	iterations INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	password_changed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS auth_sessions (
	token_hash TEXT PRIMARY KEY,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	remote_addr TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions(expires_at);
CREATE TABLE IF NOT EXISTS auth_login_records (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ts INTEGER NOT NULL,
	username TEXT NOT NULL,
	success INTEGER NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	remote_addr TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	expires_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_auth_login_records_ts ON auth_login_records(ts);
`

var (
	errAuthInvalidCredentials = errors.New("invalid username or password")
	errAuthInvalidPassword    = errors.New("password must be the 32-character lowercase hex md5 of the original password")
	errAuthTokenMissing       = errors.New("authentication token is required")
	errAuthTokenInvalid       = errors.New("authentication token is invalid or expired")
)

// authStore owns the single-account SQLite database.
type authStore struct {
	db   *sql.DB
	path string
	now  func() time.Time
}

// AuthSession is the login result returned to clients.
type AuthSession struct {
	Token     string `json:"token"`
	TokenType string `json:"token_type"`
	ExpiresAt string `json:"expires_at"`
	ExpiresIn int64  `json:"expires_in"`
	Username  string `json:"username"`
}

// AuthAccount is the public view of the built-in account.
type AuthAccount struct {
	Username          string `json:"username"`
	CreatedAt         string `json:"created_at"`
	PasswordChangedAt string `json:"password_changed_at,omitempty"`
	DefaultPassword   bool   `json:"default_password"`
}

// LoginRecord is one login attempt.
type LoginRecord struct {
	ID         int64  `json:"id"`
	Time       string `json:"time"`
	Username   string `json:"username"`
	Success    bool   `json:"success"`
	Reason     string `json:"reason,omitempty"`
	RemoteAddr string `json:"remote_addr"`
	UserAgent  string `json:"user_agent,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
}

func openAuthStore(path string) (*authStore, error) {
	if path == "" {
		path = filepath.Join(paths.Home(), "flashserver", "auth.db")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	for _, stmt := range []string{"PRAGMA busy_timeout = 5000", "PRAGMA journal_mode = WAL", authSchema} {
		if _, err := db.Exec(stmt); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	// The database holds credential material: owner-only where supported.
	_ = os.Chmod(path, 0o600)
	store := &authStore{db: db, path: path, now: time.Now}
	if err := store.ensureAccount(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (a *authStore) Close() error {
	if a == nil || a.db == nil {
		return nil
	}
	return a.db.Close()
}

// ensureAccount seeds the single account (admin / md5("888888")) once.
func (a *authStore) ensureAccount() error {
	var n int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM auth_account").Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	salt, hash, err := derivePassword(authDefaultPasswordMD5)
	if err != nil {
		return err
	}
	_, err = a.db.Exec(`INSERT INTO auth_account (id, username, password_hash, salt, iterations, created_at)
		VALUES (1, ?, ?, ?, ?, ?)`, authDefaultUsername, hash, salt, authKDFIterations, a.now().Unix())
	return err
}

// normalizePasswordMD5 validates the client-side md5 hex digest.
func normalizePasswordMD5(raw string) (string, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if len(value) != 32 {
		return "", errAuthInvalidPassword
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", errAuthInvalidPassword
	}
	return value, nil
}

func derivePassword(passwordMD5 string) (salt string, hash string, err error) {
	raw := make([]byte, authSaltLen)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	key, err := pbkdf2.Key(sha256.New, passwordMD5, raw, authKDFIterations, authKDFKeyLen)
	if err != nil {
		return "", "", err
	}
	return hex.EncodeToString(raw), hex.EncodeToString(key), nil
}

func verifyPassword(passwordMD5, saltHex, hashHex string, iterations int) bool {
	salt, err := hex.DecodeString(saltHex)
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(hashHex)
	if err != nil {
		return false
	}
	if iterations <= 0 {
		iterations = authKDFIterations
	}
	got, err := pbkdf2.Key(sha256.New, passwordMD5, salt, iterations, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newSessionToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

type authAccountRow struct {
	username, hash, salt string
	iterations           int
	createdAt, changedAt int64
}

func (a *authStore) account(ctx context.Context) (authAccountRow, error) {
	var row authAccountRow
	err := a.db.QueryRowContext(ctx, `SELECT username, password_hash, salt, iterations, created_at, password_changed_at
		FROM auth_account WHERE id = 1`).Scan(&row.username, &row.hash, &row.salt, &row.iterations, &row.createdAt, &row.changedAt)
	return row, err
}

func (a *authStore) recordLogin(ctx context.Context, username string, success bool, reason, remote, agent string, expires int64) {
	_, _ = a.db.ExecContext(ctx, `INSERT INTO auth_login_records (ts, username, success, reason, remote_addr, user_agent, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, a.now().UnixMilli(), truncateText(username, 128), boolInt(success), reason,
		truncateText(remote, 128), truncateText(agent, 256), expires)
}

// Login verifies the md5 password and issues a 24-hour session token. Every
// attempt (success or failure) is recorded.
func (a *authStore) Login(ctx context.Context, username, passwordMD5, remote, agent string) (AuthSession, error) {
	username = strings.TrimSpace(username)
	pw, err := normalizePasswordMD5(passwordMD5)
	if err != nil {
		a.recordLogin(ctx, username, false, "invalid_password_format", remote, agent, 0)
		return AuthSession{}, err
	}
	row, err := a.account(ctx)
	if err != nil {
		return AuthSession{}, err
	}
	if subtle.ConstantTimeCompare([]byte(username), []byte(row.username)) != 1 ||
		!verifyPassword(pw, row.salt, row.hash, row.iterations) {
		a.recordLogin(ctx, username, false, "invalid_credentials", remote, agent, 0)
		return AuthSession{}, errAuthInvalidCredentials
	}
	token, err := newSessionToken()
	if err != nil {
		return AuthSession{}, err
	}
	now := a.now()
	expires := now.Add(authTokenTTL)
	if _, err := a.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at <= ?`, now.Unix()); err != nil {
		return AuthSession{}, err
	}
	if _, err := a.db.ExecContext(ctx, `INSERT INTO auth_sessions (token_hash, created_at, expires_at, remote_addr, user_agent)
		VALUES (?, ?, ?, ?, ?)`, hashToken(token), now.Unix(), expires.Unix(), truncateText(remote, 128), truncateText(agent, 256)); err != nil {
		return AuthSession{}, err
	}
	a.recordLogin(ctx, row.username, true, "", remote, agent, expires.Unix())
	return AuthSession{
		Token: token, TokenType: "Bearer", Username: row.username,
		ExpiresAt: expires.UTC().Format(time.RFC3339),
		ExpiresIn: int64(authTokenTTL / time.Second),
	}, nil
}

// Validate reports whether token is a live session.
func (a *authStore) Validate(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return errAuthTokenMissing
	}
	var expires int64
	err := a.db.QueryRowContext(ctx, `SELECT expires_at FROM auth_sessions WHERE token_hash = ?`, hashToken(token)).Scan(&expires)
	if err != nil || expires <= a.now().Unix() {
		return errAuthTokenInvalid
	}
	return nil
}

// Logout revokes one session token.
func (a *authStore) Logout(ctx context.Context, token string) error {
	_, err := a.db.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash = ?`, hashToken(strings.TrimSpace(token)))
	return err
}

// ChangePassword replaces the password after verifying the old one and revokes
// every other session; the caller's current session stays valid.
func (a *authStore) ChangePassword(ctx context.Context, oldMD5, newMD5, currentToken string) error {
	oldPW, err := normalizePasswordMD5(oldMD5)
	if err != nil {
		return err
	}
	newPW, err := normalizePasswordMD5(newMD5)
	if err != nil {
		return err
	}
	row, err := a.account(ctx)
	if err != nil {
		return err
	}
	if !verifyPassword(oldPW, row.salt, row.hash, row.iterations) {
		return errAuthInvalidCredentials
	}
	salt, hash, err := derivePassword(newPW)
	if err != nil {
		return err
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE auth_account SET password_hash = ?, salt = ?, iterations = ?, password_changed_at = ? WHERE id = 1`,
		hash, salt, authKDFIterations, a.now().Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM auth_sessions WHERE token_hash <> ?`, hashToken(strings.TrimSpace(currentToken))); err != nil {
		return err
	}
	return tx.Commit()
}

// Account returns the public account view.
func (a *authStore) Account(ctx context.Context) (AuthAccount, error) {
	row, err := a.account(ctx)
	if err != nil {
		return AuthAccount{}, err
	}
	out := AuthAccount{
		Username:        row.username,
		CreatedAt:       time.Unix(row.createdAt, 0).UTC().Format(time.RFC3339),
		DefaultPassword: verifyPassword(authDefaultPasswordMD5, row.salt, row.hash, row.iterations),
	}
	if row.changedAt > 0 {
		out.PasswordChangedAt = time.Unix(row.changedAt, 0).UTC().Format(time.RFC3339)
	}
	return out, nil
}

// LoginRecords lists login attempts newest first.
func (a *authStore) LoginRecords(ctx context.Context, limit, offset int) ([]LoginRecord, int, error) {
	var total int
	if err := a.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM auth_login_records`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := a.db.QueryContext(ctx, `SELECT id, ts, username, success, reason, remote_addr, user_agent, expires_at
		FROM auth_login_records ORDER BY ts DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LoginRecord{}
	for rows.Next() {
		var (
			rec         LoginRecord
			ts, expires int64
			success     int
		)
		if err := rows.Scan(&rec.ID, &ts, &rec.Username, &success, &rec.Reason, &rec.RemoteAddr, &rec.UserAgent, &expires); err != nil {
			return nil, 0, err
		}
		rec.Time = time.UnixMilli(ts).UTC().Format(time.RFC3339Nano)
		rec.Success = success == 1
		if expires > 0 {
			rec.ExpiresAt = time.Unix(expires, 0).UTC().Format(time.RFC3339)
		}
		out = append(out, rec)
	}
	return out, total, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func truncateText(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// --- Server wiring ---

type authState struct {
	mu    sync.Mutex
	store *authStore
}

func (s *Server) auth() (*authStore, error) {
	s.authState.mu.Lock()
	defer s.authState.mu.Unlock()
	if s.authState.store != nil {
		return s.authState.store, nil
	}
	store, err := openAuthStore(s.AuthPath)
	if err != nil {
		return nil, err
	}
	s.authState.store = store
	return store, nil
}

func (s *Server) closeAuth() {
	s.authState.mu.Lock()
	defer s.authState.mu.Unlock()
	if s.authState.store != nil {
		_ = s.authState.store.Close()
		s.authState.store = nil
	}
}

// requestToken extracts a session token from Authorization: Bearer,
// X-Flashcli-Token, or (WebSocket only) the token query parameter.
func requestToken(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get("Authorization")); len(v) > 7 && strings.EqualFold(v[:7], "bearer ") {
		return strings.TrimSpace(v[7:])
	}
	if v := strings.TrimSpace(r.Header.Get("X-Flashcli-Token")); v != "" {
		return v
	}
	if r.URL.Path == "/api/v1/ws" {
		return strings.TrimSpace(r.URL.Query().Get("token"))
	}
	return ""
}

// managementAuthExempt lists management routes callable without a session.
func managementAuthExempt(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/login"
}

func writeAuthForbidden(w http.ResponseWriter, err error) {
	code := "invalid_token"
	if errors.Is(err, errAuthTokenMissing) {
		code = "auth_required"
	}
	writeJSON(w, http.StatusForbidden, map[string]any{"error": err.Error(), "code": code})
}

// checkManagementAuth enforces the session token on /api/v1/*. The legacy
// static --token value remains accepted as an operator credential.
func (s *Server) checkManagementAuth(w http.ResponseWriter, r *http.Request) bool {
	token := requestToken(r)
	if s.Token != "" && token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(s.Token)) == 1 {
		return true
	}
	if token == "" {
		writeAuthForbidden(w, errAuthTokenMissing)
		return false
	}
	store, err := s.auth()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "authentication store unavailable", "code": "auth_unavailable"})
		return false
	}
	if err := store.Validate(r.Context(), token); err != nil {
		writeAuthForbidden(w, err)
		return false
	}
	return true
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) authLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body", "code": "invalid_request"})
		return
	}
	store, err := s.auth()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "authentication store unavailable", "code": "auth_unavailable"})
		return
	}
	session, err := store.Login(r.Context(), req.Username, req.Password, clientAddr(r), r.UserAgent())
	switch {
	case errors.Is(err, errAuthInvalidPassword):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "invalid_password_format"})
	case errors.Is(err, errAuthInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": err.Error(), "code": "invalid_credentials"})
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, session)
	}
}

func (s *Server) authLogout(w http.ResponseWriter, r *http.Request) {
	store, err := s.auth()
	if err == nil {
		err = store.Logout(r.Context(), requestToken(r))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logged_out": true})
}

func (s *Server) authAccount(w http.ResponseWriter, r *http.Request) {
	store, err := s.auth()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	account, err := store.Account(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

type changePasswordRequest struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

func (s *Server) authChangePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid request body", "code": "invalid_request"})
		return
	}
	store, err := s.auth()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	err = store.ChangePassword(r.Context(), req.OldPassword, req.NewPassword, requestToken(r))
	switch {
	case errors.Is(err, errAuthInvalidPassword):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "invalid_password_format"})
	case errors.Is(err, errAuthInvalidCredentials):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "old password is incorrect", "code": "invalid_old_password"})
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"changed": true, "other_sessions_revoked": true})
	}
}

func (s *Server) authLogins(w http.ResponseWriter, r *http.Request) {
	limit, offset := 50, 0
	q := r.URL.Query()
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 500 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit must be an integer between 1 and 500"})
			return
		}
		limit = n
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "offset must be a non-negative integer"})
			return
		}
		offset = n
	}
	store, err := s.auth()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err)
		return
	}
	records, total, err := store.LoginRecords(r.Context(), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logins": records, "total": total, "limit": limit, "offset": offset})
}

// clientAddr returns the TCP peer host (no port).
func clientAddr(r *http.Request) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.Trim(host, "[]")
}
