// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Auth modes. There are no accounts and no external identity providers:
// either the network is trusted (VPN / LAN) or one shared password / PIN.
const (
	AuthNone     = "none"
	AuthPassword = "password"
	// AuthSetup: no access mode has been chosen yet. The first visitor of
	// the web UI sets a password or picks "no password"; until then every
	// protected endpoint answers 401, so nobody can operate the radio.
	AuthSetup = "setup"
)

// CookieName is the session cookie.
const CookieName = "hermes_session"

// SessionTTL is the cookie / token lifetime.
const SessionTTL = 30 * 24 * time.Hour

// AuthFile (in the data directory) keeps the access mode chosen in the web
// UI: {"mode":"password","password_hash":"$2a$…"} or {"mode":"none"}.
// Deleting it brings the first-start setup back.
const AuthFile = "auth.json"

// Limits for a password chosen in the web UI (ADMIN_PASSWORD is used as it
// is). bcrypt reads at most 72 bytes.
const (
	MinPasswordLen   = 8
	MaxPasswordBytes = 72
)

var (
	// ErrBadPassword: a new password does not meet the limits above.
	ErrBadPassword = errors.New("password not accepted")
	// ErrWrongPassword: the current password given for a change is wrong.
	ErrWrongPassword = errors.New("the current password is wrong")
	// ErrSetupDone: the first-start choice has already been made.
	ErrSetupDone = errors.New("access is already set up")
	// ErrSetupPending: the first-start choice has not been made yet.
	ErrSetupPending = errors.New("access is not set up yet")
	// ErrManaged: AUTH_MODE / ADMIN_PASSWORD decide, not the web UI.
	ErrManaged = errors.New("access is set by the server environment (AUTH_MODE / ADMIN_PASSWORD)")
	// ErrPasswordRequired: AUTH_MODE=password rules out "no password".
	ErrPasswordRequired = errors.New("this server requires a password (AUTH_MODE=password)")
)

// AuthConfig configures Auth.
type AuthConfig struct {
	// Mode is AUTH_MODE: "none", "password", or "" (default) for the mode
	// chosen in the web UI on the first start. A password in the
	// environment implies "password"; "password" without one lets the web
	// UI set it on the first start.
	Mode string
	// Password is a plain password / PIN (ADMIN_PASSWORD).
	Password string
	// PasswordHash is a bcrypt hash ("$2a$..." / "$2b$...") or
	// "sha256:<hex>" (ADMIN_PASSWORD_HASH). Takes precedence over Password.
	PasswordHash string
	// DataDir stores the JWT signing secret (jwt.secret, 0600, generated on
	// first start) and the access mode chosen in the web UI (auth.json,
	// 0600). Empty: both are kept in memory only.
	DataDir string
	// Secure marks the cookie Secure on every response (SECURE_COOKIE).
	// Otherwise only requests that came over HTTPS (directly or through a
	// proxy sending X-Forwarded-Proto: https) get a Secure cookie.
	Secure bool
	// BcryptCost hashes passwords set in the web UI (0 = 12).
	BcryptCost int
	Now        func() time.Time
}

// storedAuth is the content of AuthFile.
type storedAuth struct {
	Mode         string `json:"mode"`
	PasswordHash string `json:"password_hash,omitempty"`
	Updated      string `json:"updated,omitempty"`
}

// AuthStatus answers GET /api/auth/status.
type AuthStatus struct {
	Mode string `json:"mode"` // none | password | setup
	// Required: the browser must sign in (or finish the setup) first.
	Required      bool `json:"required"`
	Authenticated bool `json:"authenticated"`
	// Setup: first start, the visitor sets a password or picks none.
	Setup bool `json:"setup"`
	// AllowNone: "no password" may be chosen (setup and Settings).
	AllowNone bool `json:"allow_none"`
	// Managed: AUTH_MODE / ADMIN_PASSWORD decide; the UI cannot change it.
	Managed bool `json:"managed"`
}

// Auth issues and checks HS256 JWT session cookies.
type Auth struct {
	cfg       AuthConfig
	managed   bool // the environment sets mode and password
	allowNone bool // the web UI may choose "no password"

	mu     sync.RWMutex
	mode   string // AuthNone, AuthPassword or AuthSetup
	hash   string // bcrypt or sha256:<hex>; "" = compare with cfg.Password
	secret []byte // jwt.secret
	key    []byte // signs the tokens: derived from secret and password
}

// NewAuth validates the configuration and loads the stored access mode and
// the signing secret (created when missing). A stored mode that cannot be
// read is an error: the server must not start unprotected by accident.
func NewAuth(cfg AuthConfig) (*Auth, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.BcryptCost == 0 {
		cfg.BcryptCost = 12
	}
	if h := cfg.PasswordHash; h != "" && !strings.HasPrefix(h, "$2") && !strings.HasPrefix(h, "sha256:") {
		return nil, errors.New("auth: ADMIN_PASSWORD_HASH must be bcrypt ($2…) or sha256:<hex>")
	}
	a := &Auth{cfg: cfg}
	switch cfg.Mode {
	case AuthNone:
		a.mode, a.managed = AuthNone, true
		return a, nil
	case AuthPassword, "":
		if cfg.Password != "" || cfg.PasswordHash != "" {
			a.mode, a.hash, a.managed = AuthPassword, cfg.PasswordHash, true
			break
		}
		a.allowNone = cfg.Mode == ""
		st, err := loadStoredAuth(cfg.DataDir)
		if err != nil {
			return nil, err
		}
		if st == nil || (st.Mode == AuthNone && !a.allowNone) {
			a.mode = AuthSetup
		} else {
			a.mode, a.hash = st.Mode, st.PasswordHash
		}
	default:
		return nil, fmt.Errorf("auth: unknown AUTH_MODE %q (none, password, or empty to choose in the web UI)", cfg.Mode)
	}
	secret, err := loadOrCreateSecret(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	a.secret = secret
	a.deriveKeyLocked()
	return a, nil
}

// loadStoredAuth reads AuthFile: nil when there is none yet.
func loadStoredAuth(dir string) (*storedAuth, error) {
	if dir == "" {
		return nil, nil
	}
	p := filepath.Join(dir, AuthFile)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: %w", err)
	}
	var st storedAuth
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("auth: %s: %w (delete the file to choose the access mode again)", p, err)
	}
	switch st.Mode {
	case AuthNone:
		st.PasswordHash = ""
	case AuthPassword:
		if _, err := bcrypt.Cost([]byte(st.PasswordHash)); err != nil {
			return nil, fmt.Errorf("auth: %s: bad password hash: %w (delete the file to choose the access mode again)", p, err)
		}
	default:
		return nil, fmt.Errorf("auth: %s: unknown mode %q (delete the file to choose the access mode again)", p, st.Mode)
	}
	return &st, nil
}

func loadOrCreateSecret(dir string) ([]byte, error) {
	if dir == "" {
		s := make([]byte, 32)
		_, err := rand.Read(s)
		return s, err
	}
	p := filepath.Join(dir, "jwt.secret")
	if b, err := os.ReadFile(p); err == nil && len(b) >= 32 {
		return b, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := make([]byte, 32)
	if _, err := rand.Read(s); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(p, s, 0o600); err != nil {
		return nil, err
	}
	return s, nil
}

// deriveKeyLocked sets the token signing key from the station secret and
// the current password, so a new password ends every existing session
// (also one changed in the environment), while a restart keeps them.
func (a *Auth) deriveKeyLocked() {
	cred := a.hash
	if cred == "" {
		cred = a.cfg.Password
	}
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte("hermes-session\x00" + a.mode + "\x00" + cred))
	a.key = m.Sum(nil)
}

// Mode returns the current auth mode: AuthNone, AuthPassword or AuthSetup.
func (a *Auth) Mode() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.mode
}

// Managed reports whether AUTH_MODE / ADMIN_PASSWORD set the access mode.
func (a *Auth) Managed() bool { return a.managed }

// AllowNone reports whether the web UI may choose "no password" (fixed at start).
func (a *Auth) AllowNone() bool { return a.allowNone }

// Status describes the access mode as seen by r.
func (a *Auth) Status(r *http.Request) AuthStatus {
	mode := a.Mode()
	return AuthStatus{Mode: mode, Required: mode != AuthNone, Authenticated: a.Authenticated(r),
		Setup: mode == AuthSetup, AllowNone: a.allowNone, Managed: a.managed}
}

// CheckPassword verifies the shared password / PIN.
func (a *Auth) CheckPassword(pw string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.checkLocked(pw)
}

func (a *Auth) checkLocked(pw string) bool {
	switch a.mode {
	case AuthNone:
		return true
	case AuthSetup:
		return false
	}
	switch h := a.hash; {
	case strings.HasPrefix(h, "$2"):
		return bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil
	case strings.HasPrefix(h, "sha256:"):
		want, err := hex.DecodeString(strings.TrimPrefix(h, "sha256:"))
		sum := sha256.Sum256([]byte(pw))
		return err == nil && subtle.ConstantTimeCompare(want, sum[:]) == 1
	default:
		return a.cfg.Password != "" && subtle.ConstantTimeCompare([]byte(a.cfg.Password), []byte(pw)) == 1
	}
}

// ValidatePassword checks a password chosen in the web UI.
func ValidatePassword(pw string) error {
	switch {
	case !utf8.ValidString(pw):
		return fmt.Errorf("%w: not valid UTF-8", ErrBadPassword)
	case utf8.RuneCountInString(pw) < MinPasswordLen:
		return fmt.Errorf("%w: use at least %d characters", ErrBadPassword, MinPasswordLen)
	case len(pw) > MaxPasswordBytes:
		return fmt.Errorf("%w: use at most %d bytes", ErrBadPassword, MaxPasswordBytes)
	}
	return nil
}

// Setup stores the first-start choice: a password, or no password at all
// (noPassword). It works once; later calls get ErrSetupDone.
func (a *Auth) Setup(password string, noPassword bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mode != AuthSetup {
		return ErrSetupDone
	}
	return a.storeLocked(password, noPassword)
}

// ChangePassword sets a new password, or removes it (noPassword), from the
// web UI. While a password is set, current must match it. Every session
// signed before ends (the signing key follows the password).
func (a *Auth) ChangePassword(current, password string, noPassword bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case a.managed:
		return ErrManaged
	case a.mode == AuthSetup:
		return ErrSetupPending
	case a.mode == AuthPassword && !a.checkLocked(current):
		return ErrWrongPassword
	}
	return a.storeLocked(password, noPassword)
}

// storeLocked writes AuthFile, then switches to the new mode.
func (a *Auth) storeLocked(password string, noPassword bool) error {
	st := storedAuth{Mode: AuthNone, Updated: a.cfg.Now().UTC().Format(time.RFC3339)}
	if noPassword {
		if !a.allowNone {
			return ErrPasswordRequired
		}
	} else {
		if err := ValidatePassword(password); err != nil {
			return err
		}
		h, err := bcrypt.GenerateFromPassword([]byte(password), a.cfg.BcryptCost)
		if err != nil {
			return err
		}
		st.Mode, st.PasswordHash = AuthPassword, string(h)
	}
	if dir := a.cfg.DataDir; dir != "" {
		b, _ := json.MarshalIndent(st, "", "  ")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(dir, AuthFile), append(b, '\n'), 0o600); err != nil {
			return err
		}
	}
	a.mode, a.hash = st.Mode, st.PasswordHash
	a.deriveKeyLocked()
	return nil
}

var b64 = base64.RawURLEncoding

type claims struct {
	Sub string `json:"sub"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

// Issue returns a signed token.
func (a *Auth) Issue() (string, time.Time) {
	now := a.cfg.Now()
	exp := now.Add(SessionTTL)
	h := b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	c, _ := json.Marshal(claims{Sub: "operator", Iat: now.Unix(), Exp: exp.Unix()})
	body := h + "." + b64.EncodeToString(c)
	return body + "." + b64.EncodeToString(a.sign(body)), exp
}

func (a *Auth) sign(s string) []byte {
	a.mu.RLock()
	key := a.key
	a.mu.RUnlock()
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// Verify checks a token's signature, algorithm and expiry.
func (a *Auth) Verify(tok string) error {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return errors.New("malformed token")
	}
	hdr, err := b64.DecodeString(parts[0])
	if err != nil {
		return errors.New("malformed token")
	}
	var h struct {
		Alg string `json:"alg"`
	}
	if json.Unmarshal(hdr, &h) != nil || h.Alg != "HS256" {
		return errors.New("unsupported token algorithm")
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, a.sign(parts[0]+"."+parts[1])) {
		return errors.New("bad signature")
	}
	cb, err := b64.DecodeString(parts[1])
	if err != nil {
		return errors.New("malformed token")
	}
	var c claims
	if json.Unmarshal(cb, &c) != nil {
		return errors.New("malformed token")
	}
	if a.cfg.Now().Unix() >= c.Exp {
		return errors.New("token expired")
	}
	return nil
}

// Authenticated reports whether r carries a valid session: always true
// without a password, never while the first-start setup is pending.
func (a *Auth) Authenticated(r *http.Request) bool {
	switch a.Mode() {
	case AuthNone:
		return true
	case AuthSetup:
		return false
	}
	c, err := r.Cookie(CookieName)
	return err == nil && a.Verify(c.Value) == nil
}

// Require wraps h with a 401 for unauthenticated requests.
func (a *Auth) Require(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.Authenticated(r) {
			msg := "unauthorized"
			if a.Mode() == AuthSetup {
				msg = "access not set up yet: open the web UI to set a password"
			}
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": msg})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// secure: the cookie gets the Secure flag when SECURE_COOKIE says so or the
// request came over HTTPS. A Secure cookie set on a plain-HTTP page would
// be dropped by the browser and the login would not stick.
func (a *Auth) secure(r *http.Request) bool {
	if a.cfg.Secure || r.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// SetCookie writes the session cookie.
func (a *Auth) SetCookie(w http.ResponseWriter, r *http.Request) {
	tok, exp := a.Issue()
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: tok, Path: "/", Expires: exp, MaxAge: int(SessionTTL.Seconds()),
		HttpOnly: true, Secure: a.secure(r), SameSite: http.SameSiteLaxMode})
}

// ClearCookie removes the session cookie.
func (a *Auth) ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: a.secure(r), SameSite: http.SameSiteLaxMode})
}
