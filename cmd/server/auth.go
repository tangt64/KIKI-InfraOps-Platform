package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/scrypt"
	_ "modernc.org/sqlite"
)

type accounts struct {
	db    *sql.DB
	roles *pgxpool.Pool
}

func openAccounts(pool *pgxpool.Pool) (*accounts, error) {
	path := setting("KIKI_AGENT_DB_PATH", filepath.Join(setting("DATA_DIR", "data"), "kiki_agent.db"))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		return nil, err
	}
	if err = initializeAccounts(db); err != nil {
		db.Close()
		return nil, err
	}
	return &accounts{db: db, roles: pool}, nil
}

func enabled(key string, fallback string) bool {
	switch strings.ToLower(setting(key, fallback)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func timestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000000") }

func passwordHash(password string) (string, error) {
	salt, err := randomHex(16)
	if err != nil {
		return "", err
	}
	raw, _ := hex.DecodeString(salt)
	digest, err := scrypt.Key([]byte(password), raw, 16384, 8, 1, 64)
	return "scrypt$16384$8$1$" + salt + "$" + hex.EncodeToString(digest), err
}

func verifyPassword(password, encoded string) (bool, bool) {
	parts := strings.Split(encoded, "$")
	if len(parts) == 6 && parts[0] == "scrypt" {
		if parts[1] != "16384" || parts[2] != "8" || parts[3] != "1" {
			return false, false
		}
		salt, e1 := hex.DecodeString(parts[4])
		expected, e2 := hex.DecodeString(parts[5])
		if e1 != nil || e2 != nil || len(expected) != 64 {
			return false, false
		}
		digest, err := scrypt.Key([]byte(password), salt, 16384, 8, 1, 64)
		return err == nil && subtle.ConstantTimeCompare(digest, expected) == 1, false
	}
	digest := sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(digest[:])), []byte(encoded)) == 1, true
}

func containsUser(list, user string) bool {
	for _, name := range strings.Split(list, ",") {
		if strings.TrimSpace(name) == user {
			return true
		}
	}
	return false
}

func (a *accounts) role(ctx context.Context, user string) string {
	var role string
	if a.roles != nil {
		err := a.roles.QueryRow(ctx, "SELECT role FROM platform_user_roles WHERE username=$1", user).Scan(&role)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "viewer"
		}
	} else {
		dsn := os.Getenv("DATABASE_URL")
		path := strings.TrimPrefix(strings.TrimPrefix(dsn, "sqlite+pysqlite:///"), "sqlite:///")
		if path != "" && path != ":memory:" {
			db, err := sql.Open("sqlite", path)
			if err == nil {
				defer db.Close()
				_ = db.QueryRowContext(ctx, "SELECT role FROM platform_user_roles WHERE username=?", user).Scan(&role)
			}
		}
	}
	return effectivePlatformRole(user, role)
}

func effectivePlatformRole(user, role string) string {
	switch role {
	case "admin", "operator", "viewer":
		return role
	}
	if role != "" || strings.TrimSpace(user) == "" {
		return "viewer"
	}
	admins, operators := os.Getenv("PLATFORM_ADMIN_USERS"), os.Getenv("PLATFORM_OPERATOR_USERS")
	if containsUser(admins, user) {
		return "admin"
	}
	if containsUser(operators, user) || (!strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") && strings.Trim(admins, " ,") == "" && strings.Trim(operators, " ,") == "") {
		return "operator"
	}
	return "viewer"
}

func (a *accounts) identity(ctx context.Context, token string) (string, error) {
	var name string
	err := a.db.QueryRowContext(ctx, "SELECT u.username FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token=? AND s.revoked_at IS NULL AND (s.expires_at IS NULL OR s.expires_at>?)", token, timestamp(time.Now())).Scan(&name)
	return name, err
}

func cookieValue(r *http.Request, name string) string {
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func authError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": message, "detail": message})
}

func setSessionCookies(w http.ResponseWriter, user, token string) {
	age, err := strconv.Atoi(setting("KIKI_WEB_SESSION_SECONDS", "604800"))
	if err != nil {
		age = 604800
	}
	if token == "" {
		age = -1
	}
	for name, value := range map[string]string{"kiki_user_token": token, "kiki_username": user} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, HttpOnly: true, Secure: enabled("KIKI_WEB_COOKIE_SECURE", "false"), SameSite: http.SameSiteLaxMode})
	}
}

func (a *accounts) serve(w http.ResponseWriter, r *http.Request) bool {
	path := strings.TrimPrefix(r.URL.Path, "/console")
	browser := strings.HasPrefix(path, "/api/auth/")
	cli := strings.HasPrefix(path, "/api/v1/")
	action := filepath.Base(path)
	if !(browser && (action == "me" || action == "login" || action == "register" || action == "logout") || cli && (action == "login" || action == "register" || action == "logout")) {
		return false
	}
	if browser && path != "/api/auth/"+action || cli && path != "/api/v1/"+action {
		return false
	}
	if action == "me" && r.Method != "GET" || action != "me" && r.Method != "POST" {
		return false
	}
	token := cookieValue(r, "kiki_user_token")
	requireAuth := enabled("PLATFORM_REQUIRE_AUTH", "true")
	if requireAuth && action != "me" && token != "" && r.Header.Get("X-KIKI-USER-TOKEN") == "" && r.Header.Get("X-KIKI-INTERNAL-KEY") == "" {
		csrf := cookieValue(r, "kiki_csrf_token")
		if csrf == "" || subtle.ConstantTimeCompare([]byte(csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			authError(w, 403, "CSRF token validation failed")
			return true
		}
	}
	if cookieValue(r, "kiki_csrf_token") == "" {
		value, err := randomHex(32)
		if err != nil {
			authError(w, 500, "Session unavailable")
			return true
		}
		http.SetCookie(w, &http.Cookie{Name: "kiki_csrf_token", Value: value, Path: "/", Secure: enabled("CSRF_COOKIE_SECURE", "false"), SameSite: http.SameSiteStrictMode})
	}
	ctx := r.Context()
	if action == "me" {
		if !requireAuth {
			writeJSON(w, 200, map[string]any{"ok": true, "authenticated": true, "username": "development", "role": "admin", "development_mode": true})
			return true
		}
		user, err := a.identity(ctx, token)
		if err != nil {
			if token != "" {
				setSessionCookies(w, "", "")
			}
			writeJSON(w, 200, map[string]any{"ok": true, "authenticated": false})
			return true
		}
		writeJSON(w, 200, map[string]any{"ok": true, "authenticated": true, "username": user, "role": a.role(ctx, user)})
		return true
	}
	if action == "logout" {
		if cli {
			token = r.Header.Get("X-KIKI-USER-TOKEN")
		}
		if token != "" {
			if _, err := a.db.ExecContext(ctx, "UPDATE sessions SET revoked_at=? WHERE token=?", timestamp(time.Now()), token); err != nil {
				authError(w, 500, "Session unavailable")
				return true
			}
		}
		if browser {
			setSessionCookies(w, "", "")
			writeJSON(w, 200, map[string]any{"ok": true})
		} else {
			writeJSON(w, 200, map[string]string{"status": "ok"})
		}
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if browser {
		if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
			authError(w, 400, "Invalid form")
			return true
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		input.Username = strings.TrimSpace(r.FormValue("username"))
		input.Password = r.FormValue("password")
	} else if json.NewDecoder(r.Body).Decode(&input) != nil {
		authError(w, 422, "Invalid credentials")
		return true
	}
	if input.Username == "" || input.Password == "" {
		authError(w, 400, "Username and password are required")
		return true
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		authError(w, 500, "Session unavailable")
		return true
	}
	defer tx.Rollback()
	var id int64
	if action == "register" {
		if !enabled("KIKI_ALLOW_REGISTRATION", "true") {
			authError(w, 403, "Registration disabled")
			return true
		}
		hash, err := passwordHash(input.Password)
		if err != nil {
			authError(w, 500, "Registration failed")
			return true
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO users(username,password_hash,created_at) VALUES(?,?,?)", input.Username, hash, timestamp(time.Now()))
		if err != nil {
			authError(w, 400, "Registration failed")
			return true
		}
		id, err = result.LastInsertId()
		if err != nil {
			authError(w, 500, "Registration failed")
			return true
		}
		if cli {
			if tx.Commit() != nil {
				authError(w, 500, "Registration failed")
				return true
			}
			writeJSON(w, 200, map[string]string{"status": "ok", "username": input.Username})
			return true
		}
	} else {
		var hash string
		err := tx.QueryRowContext(ctx, "SELECT id,password_hash FROM users WHERE username=?", input.Username).Scan(&id, &hash)
		valid, legacy := verifyPassword(input.Password, hash)
		if err != nil || !valid {
			authError(w, 401, "Invalid username or password")
			return true
		}
		if legacy {
			newHash, err := passwordHash(input.Password)
			if err != nil {
				authError(w, 500, "Login failed")
				return true
			}
			if _, err = tx.ExecContext(ctx, "UPDATE users SET password_hash=? WHERE id=?", newHash, id); err != nil {
				authError(w, 500, "Login failed")
				return true
			}
		}
	}
	token, err = randomHex(32)
	if err != nil {
		authError(w, 500, "Session unavailable")
		return true
	}
	now := time.Now()
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(token,user_id,created_at,expires_at,revoked_at) VALUES(?,?,?,?,NULL)", token, id, timestamp(now), timestamp(now.Add(7*24*time.Hour))); err != nil || tx.Commit() != nil {
		authError(w, 500, "Session unavailable")
		return true
	}
	if browser {
		setSessionCookies(w, input.Username, token)
		writeJSON(w, 200, map[string]any{"ok": true, "username": input.Username})
	} else {
		writeJSON(w, 200, map[string]string{"access_token": token, "token_type": "bearer"})
	}
	return true
}
