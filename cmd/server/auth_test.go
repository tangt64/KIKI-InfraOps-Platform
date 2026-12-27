package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowserAccountLifecycle(t *testing.T) {
	t.Setenv("KIKI_AGENT_DB_PATH", filepath.Join(t.TempDir(), "accounts.db"))
	t.Setenv("DATABASE_URL", "sqlite:///:memory:")
	t.Setenv("PLATFORM_REQUIRE_AUTH", "true")
	t.Setenv("PLATFORM_ADMIN_USERS", "testadmin")
	a, err := openAccounts(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	cookies := map[string]*http.Cookie{}
	request := func(method, action string, csrf bool, values url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/console/api/auth/"+action, strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		if csrf && cookies["kiki_csrf_token"] != nil {
			r.Header.Set("X-CSRF-Token", cookies["kiki_csrf_token"].Value)
		}
		w := httptest.NewRecorder()
		if !a.serve(w, r) {
			t.Fatal("route not served")
		}
		for _, c := range w.Result().Cookies() {
			if c.MaxAge < 0 {
				delete(cookies, c.Name)
			} else {
				cookies[c.Name] = c
			}
		}
		return w
	}
	form := url.Values{"username": {"testadmin"}, "password": {"password-for-test"}}
	if w := request("POST", "register", false, form); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	token := cookies["kiki_user_token"].Value
	if w := request("GET", "me", false, nil); !strings.Contains(w.Body.String(), `"role":"admin"`) {
		t.Fatal(w.Body.String())
	}
	if w := request("POST", "logout", false, nil); w.Code != 403 {
		t.Fatal("CSRF bypass")
	}
	if w := request("POST", "logout", true, nil); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if _, err := a.identity(t.Context(), token); err == nil {
		t.Fatal("revoked session survived")
	}
	if w := request("POST", "login", false, form); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}

func TestBootstrapAdminAndClosedRegistration(t *testing.T) {
	t.Setenv("KIKI_AGENT_DB_PATH", filepath.Join(t.TempDir(), "accounts.db"))
	t.Setenv("PLATFORM_ADMIN_USERS", "opsadmin")
	t.Setenv("KIKI_ALLOW_REGISTRATION", "false")
	a, err := openAccounts(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.db.Close()
	if a.bootstrapAdmin(strings.NewReader("short")) == nil {
		t.Fatal("accepted short password")
	}
	if err = a.bootstrapAdmin(strings.NewReader("test-only-password-long")); err != nil {
		t.Fatal(err)
	}
	if a.bootstrapAdmin(strings.NewReader("test-only-replacement")) == nil {
		t.Fatal("reinitialized account store")
	}
	req := httptest.NewRequest("POST", "/api/v1/register", strings.NewReader(`{"username":"guest","password":"test-only-password-long"}`))
	w := httptest.NewRecorder()
	if !a.serve(w, req) || w.Code != 403 {
		t.Fatal(w.Code)
	}
}
