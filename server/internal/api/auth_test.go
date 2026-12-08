// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func newTestAuth(t *testing.T, cfg AuthConfig) *Auth {
	t.Helper()
	cfg.BcryptCost = bcrypt.MinCost
	a, err := NewAuth(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// authServer serves a with a store in dir; the client keeps cookies.
func authServer(t *testing.T, a *Auth, dir string) (*httptest.Server, *http.Client) {
	t.Helper()
	store, _ := NewStore(dir)
	ts := httptest.NewServer(NewServer(Options{Auth: a, Store: store}).Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return ts, &http.Client{Jar: jar}
}

func authStatus(t *testing.T, c *http.Client, base string) AuthStatus {
	t.Helper()
	_, body := do(t, c, "GET", base+"/api/auth/status", "")
	var st AuthStatus
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatalf("status %q: %v", body, err)
	}
	return st
}

func sessionCookie(t *testing.T, c *http.Client, base string) string {
	t.Helper()
	u, _ := url.Parse(base)
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == CookieName {
			return ck.Value
		}
	}
	t.Fatal("no session cookie")
	return ""
}

func TestAuthFirstStartPassword(t *testing.T) {
	dir := t.TempDir()
	ts, c := authServer(t, newTestAuth(t, AuthConfig{DataDir: dir}), dir)

	if st := authStatus(t, c, ts.URL); st != (AuthStatus{Mode: AuthSetup, Required: true, Setup: true, AllowNone: true}) {
		t.Fatalf("fresh station: %+v", st)
	}
	// Locked until somebody makes the choice.
	for _, p := range []string{"/api/config", "/api/state", "/api/presets/tx", "/ws/control"} {
		if code, body := do(t, c, "GET", ts.URL+p, ""); code != http.StatusUnauthorized || !strings.Contains(body, "not set up") {
			t.Fatalf("GET %s before setup: %d %s", p, code, body)
		}
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/login", `{"password":""}`); code != http.StatusConflict {
		t.Fatalf("login before setup: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/password", `{"password":"new-password"}`); code != http.StatusUnauthorized {
		t.Fatalf("password change before setup: %d", code)
	}
	for _, bad := range []string{`{"password":"short"}`, `{"password":""}`, `{}`, `nope`, `{"password":"` + strings.Repeat("x", MaxPasswordBytes+1) + `"}`} {
		if code, _ := do(t, c, "POST", ts.URL+"/api/auth/setup", bad); code != http.StatusBadRequest {
			t.Fatalf("setup %.40s: %d, want 400", bad, code)
		}
	}
	if code, body := do(t, c, "POST", ts.URL+"/api/auth/setup", `{"password":"73 de station"}`); code != 200 || !strings.Contains(body, `"mode":"password"`) {
		t.Fatalf("setup: %d %s", code, body)
	}

	// The browser that chose is signed in; nobody can choose again.
	if st := authStatus(t, c, ts.URL); st != (AuthStatus{Mode: AuthPassword, Required: true, Authenticated: true, AllowNone: true}) {
		t.Fatalf("after setup: %+v", st)
	}
	if code, _ := do(t, c, "GET", ts.URL+"/api/config", ""); code != 200 {
		t.Fatalf("config after setup: %d", code)
	}
	if code, _ := do(t, http.DefaultClient, "POST", ts.URL+"/api/auth/setup", `{"no_password":true}`); code != http.StatusConflict {
		t.Fatalf("second setup: %d", code)
	}
	if code, _ := do(t, http.DefaultClient, "GET", ts.URL+"/api/config", ""); code != http.StatusUnauthorized {
		t.Fatalf("another browser without login: %d", code)
	}

	// Stored as a bcrypt hash that only the server user can read, and kept
	// across restarts, sessions included.
	p := filepath.Join(dir, AuthFile)
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v %v", AuthFile, fi, err)
	}
	if b, _ := os.ReadFile(p); strings.Contains(string(b), "73 de station") || !strings.Contains(string(b), `"password_hash": "$2`) {
		t.Fatalf("%s: %s", AuthFile, b)
	}
	a2 := newTestAuth(t, AuthConfig{DataDir: dir})
	if a2.Mode() != AuthPassword || a2.Managed() || !a2.CheckPassword("73 de station") || a2.CheckPassword("73 de statio") {
		t.Fatal("stored password after a restart")
	}
	if err := a2.Verify(sessionCookie(t, c, ts.URL)); err != nil {
		t.Fatalf("session after a restart: %v", err)
	}
}

func TestAuthFirstStartNoPassword(t *testing.T) {
	dir := t.TempDir()
	ts, c := authServer(t, newTestAuth(t, AuthConfig{DataDir: dir}), dir)
	if code, body := do(t, c, "POST", ts.URL+"/api/auth/setup", `{"no_password":true,"password":"ignored"}`); code != 200 || !strings.Contains(body, `"mode":"none"`) {
		t.Fatalf("setup without a password: %d %s", code, body)
	}
	if st := authStatus(t, c, ts.URL); st != (AuthStatus{Mode: AuthNone, Authenticated: true, AllowNone: true}) {
		t.Fatalf("after setup: %+v", st)
	}
	if code, _ := do(t, http.DefaultClient, "GET", ts.URL+"/api/config", ""); code != 200 {
		t.Fatalf("open station: %d", code)
	}
	if a := newTestAuth(t, AuthConfig{DataDir: dir}); a.Mode() != AuthNone {
		t.Fatalf("after a restart: %s", a.Mode())
	}
	// AUTH_MODE=password set later: the stored "no password" does not
	// count any more and the web UI asks for a password.
	if a := newTestAuth(t, AuthConfig{Mode: AuthPassword, DataDir: dir}); a.Mode() != AuthSetup || a.allowNone {
		t.Fatalf("AUTH_MODE=password over a stored none: %s", a.Mode())
	}
}

func TestAuthSetupPasswordRequired(t *testing.T) {
	dir := t.TempDir()
	ts, c := authServer(t, newTestAuth(t, AuthConfig{Mode: AuthPassword, DataDir: dir}), dir)
	if st := authStatus(t, c, ts.URL); !st.Setup || st.AllowNone || st.Managed {
		t.Fatalf("status: %+v", st)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/setup", `{"no_password":true}`); code != http.StatusBadRequest {
		t.Fatalf("no password under AUTH_MODE=password: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/setup", `{"password":"long enough"}`); code != 200 {
		t.Fatalf("setup: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"long enough","no_password":true}`); code != http.StatusBadRequest {
		t.Fatalf("removing the password under AUTH_MODE=password: %d", code)
	}
}

func TestAuthChangePassword(t *testing.T) {
	dir := t.TempDir()
	ts, c := authServer(t, newTestAuth(t, AuthConfig{DataDir: dir}), dir)
	do(t, c, "POST", ts.URL+"/api/auth/setup", `{"password":"first-password"}`)
	first := sessionCookie(t, c, ts.URL)
	jar2, _ := cookiejar.New(nil)
	c2 := &http.Client{Jar: jar2} // a second browser
	if code, _ := do(t, c2, "POST", ts.URL+"/api/auth/login", `{"password":"first-password"}`); code != 200 {
		t.Fatalf("login: %d", code)
	}

	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"wrong-password","password":"second-password"}`); code != http.StatusForbidden {
		t.Fatalf("wrong current password: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"first-password","password":"short"}`); code != http.StatusBadRequest {
		t.Fatalf("short new password: %d", code)
	}
	if code, body := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"first-password","password":"second-password"}`); code != 200 {
		t.Fatalf("change: %d %s", code, body)
	}
	// This browser has a new session; the other one has to sign in again,
	// with the new password.
	if sessionCookie(t, c, ts.URL) == first {
		t.Fatal("no new session cookie")
	}
	if code, _ := do(t, c, "GET", ts.URL+"/api/config", ""); code != 200 {
		t.Fatalf("own session after the change: %d", code)
	}
	if code, _ := do(t, c2, "GET", ts.URL+"/api/config", ""); code != http.StatusUnauthorized {
		t.Fatalf("other session after the change: %d", code)
	}
	if code, _ := do(t, c2, "POST", ts.URL+"/api/auth/login", `{"password":"first-password"}`); code != http.StatusUnauthorized {
		t.Fatalf("old password: %d", code)
	}
	if code, _ := do(t, c2, "POST", ts.URL+"/api/auth/login", `{"password":"second-password"}`); code != 200 {
		t.Fatalf("new password: %d", code)
	}

	// Remove the password, then set one again: an open station needs no
	// current password, and sessions from before do not come back.
	if code, body := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"second-password","no_password":true}`); code != 200 || !strings.Contains(body, `"mode":"none"`) {
		t.Fatalf("remove the password: %d %s", code, body)
	}
	if code, _ := do(t, http.DefaultClient, "GET", ts.URL+"/api/config", ""); code != 200 {
		t.Fatalf("open after removing the password: %d", code)
	}
	if code, _ := do(t, http.DefaultClient, "POST", ts.URL+"/api/auth/password", `{"password":"third-password"}`); code != 200 {
		t.Fatalf("set a password on an open station: %d", code)
	}
	if code, _ := do(t, c2, "GET", ts.URL+"/api/config", ""); code != http.StatusUnauthorized {
		t.Fatalf("session from an earlier password: %d", code)
	}
	if a := newTestAuth(t, AuthConfig{DataDir: dir}); !a.CheckPassword("third-password") {
		t.Fatal("changed password not stored")
	}
}

func TestAuthManagedByEnvironment(t *testing.T) {
	dir := t.TempDir()
	// A choice stored earlier does not count while the environment sets
	// the password.
	if err := os.WriteFile(filepath.Join(dir, AuthFile), []byte(`{"mode":"none"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ts, c := authServer(t, newTestAuth(t, AuthConfig{Password: "env-secret", DataDir: dir}), dir)
	if st := authStatus(t, c, ts.URL); st != (AuthStatus{Mode: AuthPassword, Required: true, Managed: true}) {
		t.Fatalf("status: %+v", st)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/login", `{"password":"env-secret"}`); code != 200 {
		t.Fatalf("login: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/password", `{"current":"env-secret","password":"changed-password"}`); code != http.StatusConflict {
		t.Fatalf("changing an environment password: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/setup", `{"password":"changed-password"}`); code != http.StatusConflict {
		t.Fatalf("setup with an environment password: %d", code)
	}
	// Sessions survive a restart, but not a new ADMIN_PASSWORD.
	tok := sessionCookie(t, c, ts.URL)
	if err := newTestAuth(t, AuthConfig{Password: "env-secret", DataDir: dir}).Verify(tok); err != nil {
		t.Fatalf("same password after a restart: %v", err)
	}
	if err := newTestAuth(t, AuthConfig{Password: "new-env-secret", DataDir: dir}).Verify(tok); err == nil {
		t.Fatal("session survived a new ADMIN_PASSWORD")
	}
	if a := newTestAuth(t, AuthConfig{Mode: AuthNone, DataDir: dir}); a.Mode() != AuthNone || !a.Managed() {
		t.Fatal("AUTH_MODE=none")
	}
}

func TestAuthStoredFileBroken(t *testing.T) {
	// The server must not start open (or in setup) by accident.
	for _, content := range []string{`{`, `{"mode":"open"}`, `{"mode":"password"}`, `{"mode":"password","password_hash":"plain"}`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, AuthFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewAuth(AuthConfig{DataDir: dir}); err == nil || !strings.Contains(err.Error(), "delete the file") {
			t.Fatalf("%s: %v", content, err)
		}
	}
}

func TestAuthCookieSecureFlag(t *testing.T) {
	secure := func(a *Auth, r *http.Request) bool {
		w := httptest.NewRecorder()
		a.SetCookie(w, r)
		return strings.Contains(w.Header().Get("Set-Cookie"), "; Secure")
	}
	a := newTestAuth(t, AuthConfig{Password: "x", DataDir: t.TempDir()})
	plain := httptest.NewRequest("POST", "http://radio.example:8090/api/auth/login", nil)
	if secure(a, plain) {
		t.Fatal("Secure cookie on plain HTTP: the browser would drop it")
	}
	if !secure(a, httptest.NewRequest("POST", "https://radio.example:8091/api/auth/login", nil)) {
		t.Fatal("no Secure flag over HTTPS")
	}
	proxied := httptest.NewRequest("POST", "http://127.0.0.1:8090/api/auth/login", nil)
	proxied.Header.Set("X-Forwarded-Proto", "https")
	if !secure(a, proxied) {
		t.Fatal("no Secure flag behind an HTTPS proxy")
	}
	if !secure(newTestAuth(t, AuthConfig{Password: "x", Secure: true, DataDir: t.TempDir()}), plain) {
		t.Fatal("SECURE_COOKIE ignored")
	}
}

func TestCrossOriginRequestsRefused(t *testing.T) {
	post := func(base string, hdr map[string]string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", base+"/api/auth/setup", strings.NewReader(`{"no_password":true}`))
		req.Header.Set("Content-Type", "text/plain") // what a plain HTML form can send
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	dir := t.TempDir()
	ts, c := authServer(t, newTestAuth(t, AuthConfig{DataDir: dir}), dir)
	if code := post(ts.URL, map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://elsewhere.example"}); code != http.StatusForbidden {
		t.Fatalf("cross-site setup: %d", code)
	}
	if code := post(ts.URL, map[string]string{"Origin": "https://elsewhere.example"}); code != http.StatusForbidden {
		t.Fatalf("cross-origin setup from an old browser: %d", code)
	}
	if st := authStatus(t, c, ts.URL); !st.Setup {
		t.Fatalf("a refused request changed the access: %+v", st)
	}
	if code := post(ts.URL, map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": ts.URL}); code != 200 {
		t.Fatalf("same-origin setup: %d", code)
	}

	// The Vite dev server is trusted with dev CORS.
	dev := httptest.NewServer(NewServer(Options{Auth: newTestAuth(t, AuthConfig{}), DevCORS: true}).Handler())
	defer dev.Close()
	if code := post(dev.URL, map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "http://localhost:5173"}); code != 200 {
		t.Fatalf("dev server setup: %d", code)
	}
}
