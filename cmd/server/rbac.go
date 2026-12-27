package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

func (a *accounts) authorize(w http.ResponseWriter, r *http.Request, admin bool) (string, bool) {
	if !enabled("PLATFORM_REQUIRE_AUTH", "true") {
		return "development", true
	}
	internal := setting("PLATFORM_INTERNAL_API_KEY", "")
	if internal != "" && subtle.ConstantTimeCompare([]byte(internal), []byte(r.Header.Get("X-KIKI-INTERNAL-KEY"))) == 1 {
		return "internal-service", true
	}
	token := r.Header.Get("X-KIKI-USER-TOKEN")
	cookieSession := token == ""
	if cookieSession {
		token = cookieValue(r, "kiki_user_token")
	}
	user, err := a.identity(r.Context(), token)
	if err != nil {
		authError(w, 401, "A valid KIKI OPS login is required")
		return "", false
	}
	role := a.role(r.Context(), user)
	mutation := r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS"
	textInference := r.Method == "POST" && (r.URL.Path == "/api/prompt/run" || r.URL.Path == "/api/prompt/run/stream")
	if admin && role != "admin" || mutation && !textInference && role != "admin" && role != "operator" {
		authError(w, 403, "Insufficient platform role")
		return "", false
	}
	if mutation && cookieSession {
		csrf := cookieValue(r, "kiki_csrf_token")
		if csrf == "" || subtle.ConstantTimeCompare([]byte(csrf), []byte(r.Header.Get("X-CSRF-Token"))) != 1 {
			authError(w, 403, "CSRF token validation failed")
			return "", false
		}
	}
	return user, true
}

// Role writes share the existing PostgreSQL table and transaction constraints.
func (a *accounts) serveRoles(w http.ResponseWriter, r *http.Request) bool {
	const prefix = "/api/settings/roles"
	path := r.URL.Path
	if a.roles == nil || !(path == prefix && (r.Method == "GET" || r.Method == "PUT") || strings.HasPrefix(path, prefix+"/") && r.Method == "DELETE") {
		return false
	}
	user, ok := a.authorize(w, r, true)
	if !ok {
		return true
	}
	ctx := r.Context()
	type roleItem struct {
		Username  string    `json:"username"`
		Role      string    `json:"role"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	switch r.Method {
	case "GET":
		rows, err := a.roles.Query(ctx, "SELECT username,role,updated_at FROM platform_user_roles ORDER BY username")
		if err != nil {
			authError(w, 503, "Role storage unavailable")
			return true
		}
		defer rows.Close()
		items := []roleItem{}
		for rows.Next() {
			var item roleItem
			if err = rows.Scan(&item.Username, &item.Role, &item.UpdatedAt); err != nil {
				break
			}
			items = append(items, item)
		}
		if err != nil || rows.Err() != nil {
			authError(w, 503, "Role storage unavailable")
			return true
		}
		writeJSON(w, 200, map[string]any{"items": items})
	case "PUT":
		var item roleItem
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if json.NewDecoder(r.Body).Decode(&item) != nil || strings.TrimSpace(item.Username) == "" || len([]rune(item.Username)) > 128 || !(item.Role == "admin" || item.Role == "operator" || item.Role == "viewer") {
			authError(w, 422, "Invalid role assignment")
			return true
		}
		item.Username = strings.TrimSpace(item.Username)
		err := a.roles.QueryRow(ctx, "INSERT INTO platform_user_roles(username,role) VALUES($1,$2) ON CONFLICT(username) DO UPDATE SET role=EXCLUDED.role,updated_at=now() RETURNING updated_at", item.Username, item.Role).Scan(&item.UpdatedAt)
		if err != nil {
			authError(w, 503, "Role storage unavailable")
			return true
		}
		writeJSON(w, 200, item)
	case "DELETE":
		name := strings.TrimPrefix(path, prefix+"/")
		if name == user {
			authError(w, 400, "Administrators cannot remove their own role")
			return true
		}
		result, err := a.roles.Exec(ctx, "DELETE FROM platform_user_roles WHERE username=$1", name)
		if err != nil {
			authError(w, 503, "Role storage unavailable")
			return true
		}
		if result.RowsAffected() == 0 {
			authError(w, 404, "Role assignment not found")
			return true
		}
		writeJSON(w, 200, map[string]any{"ok": true, "username": name})
	}
	return true
}
