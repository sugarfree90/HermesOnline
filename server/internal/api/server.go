// SPDX-License-Identifier: GPL-2.0-or-later

// Package api is the HTTP layer: REST endpoints, the /ws/control
// WebSocket, optional single-password auth and the embedded frontend.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/rtc"
	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

// Options wires the API to the rest of the server. Station and RTC may be
// nil (endpoints that need them answer 503).
type Options struct {
	Station *station.Station
	RTC     *rtc.Server
	Auth    *Auth
	Store   *Store
	Version string
	Sim     bool
	// DevCORS allows the Vite dev server (http://localhost:5173) with
	// credentials.
	DevCORS bool
	// Web is the frontend (web/dist) file system; nil = no UI.
	Web  fs.FS
	Logf func(format string, args ...any)
	// ExtraRoutes lets other modules (e.g. the amplifier push endpoint) mount
	// handlers; they are wrapped with auth unless the path is listed in
	// PublicRoutes.
	ExtraRoutes  map[string]http.Handler
	PublicRoutes map[string]bool
	// OnConfigChange is called after PUT /api/config stored a new config.
	OnConfigChange func(cfg json.RawMessage)
	// HealthExtra adds module status (e.g. the amplifier link) to
	// GET /api/health.
	HealthExtra func() map[string]any
}

// Server is the HTTP API.
type Server struct {
	opts    Options
	st      *station.Station
	auth    *Auth
	mux     *http.ServeMux
	started time.Time
	wsCount atomic.Int64
	ops     operators
}

// NewServer builds the routes.
func NewServer(o Options) *Server {
	if o.Auth == nil {
		o.Auth, _ = NewAuth(AuthConfig{Mode: AuthNone})
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	s := &Server{opts: o, st: o.Station, auth: o.Auth, mux: http.NewServeMux(), started: time.Now()}
	req := s.auth.Require
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleSetup)
	s.mux.Handle("POST /api/auth/password", req(http.HandlerFunc(s.handleChangePassword)))
	s.mux.Handle("GET /api/state", req(http.HandlerFunc(s.handleState)))
	s.mux.Handle("POST /api/webrtc/offer", req(http.HandlerFunc(s.handleOffer)))
	s.mux.Handle("GET /api/config", req(http.HandlerFunc(s.handleGetConfig)))
	s.mux.Handle("PUT /api/config", req(http.HandlerFunc(s.handlePutConfig)))
	s.mux.Handle("GET /api/presets/tx", req(http.HandlerFunc(s.handleListPresets)))
	s.mux.Handle("POST /api/presets/tx", req(http.HandlerFunc(s.handleSavePreset)))
	s.mux.Handle("DELETE /api/presets/tx/{id}", req(http.HandlerFunc(s.handleDeletePreset)))
	s.mux.Handle("GET /api/txlog", req(http.HandlerFunc(s.handleTxLogs)))
	s.mux.Handle("GET /api/txlog/{name}", req(http.HandlerFunc(s.handleTxLog)))
	s.mux.Handle("GET /ws/control", req(http.HandlerFunc(s.handleWS)))
	for p, h := range o.ExtraRoutes {
		if o.PublicRoutes[p] {
			s.mux.Handle(p, h)
		} else {
			s.mux.Handle(p, req(h))
		}
	}
	s.mux.HandleFunc("/", s.handleStatic)
	return s
}

func (s *Server) logf(f string, a ...any) { s.opts.Logf(f, a...) }

// Handler returns the root handler. Browsers may not send state-changing
// requests from other origins (a page elsewhere must not drive the radio,
// or claim the first-start setup, through the operator's browser);
// programs that send no Origin / Sec-Fetch-Site header are not affected.
// With dev CORS the Vite dev server origin is trusted.
func (s *Server) Handler() http.Handler {
	cop := http.NewCrossOriginProtection()
	if !s.opts.DevCORS {
		return cop.Handler(s.mux)
	}
	for _, o := range []string{"http://localhost:5173", "http://127.0.0.1:5173"} {
		_ = cop.AddTrustedOrigin(o)
	}
	return cop.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o == "http://localhost:5173" || o == "http://127.0.0.1:5173" {
			w.Header().Set("Access-Control-Allow-Origin", o)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	}))
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errJSON(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func readBody(r *http.Request, max int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r.Body, max))
}

// RSSBytes reads the resident set size from /proc (0 elsewhere).
func RSSBytes() int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) < 2 {
		return 0
	}
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	mode := "real"
	if s.opts.Sim {
		mode = "sim"
	}
	h := map[string]any{
		"status":       "ok",
		"version":      s.opts.Version,
		"wdsp_version": dsp.FormatWDSPVersion(dsp.WDSPVersion()),
		"mode":         mode,
		"uptime_s":     int(time.Since(s.started).Seconds()),
		"rss_mib":      float64(RSSBytes()*10/(1<<20)) / 10,
		"goroutines":   runtime.NumGoroutine(),
		"auth_mode":    s.auth.Mode(),
		"sessions":     map[string]int64{"webrtc": int64(s.rtcSessions()), "ws": s.wsCount.Load()},
	}
	if s.st != nil {
		st := s.st.State()
		h["radio"] = st.Radio
		h["mox"] = st.MOX
		if !st.Radio.Connected && st.Radio.Stream != "sleeping" {
			h["status"] = "degraded" // asleep is fine: the next client wakes it
		}
		h["sleep_after_s"] = s.st.SleepAfter().Seconds()
		ls := s.st.LinkStats()
		h["link"] = map[string]any{"ep6_packets": ls.EP6Packets, "ep6_lost": ls.EP6Lost, "ep6_out_of_order": ls.EP6OutOfOrder,
			"ep6_bad": ls.EP6Bad, "ep2_packets": ls.EP2Packets, "tx_underruns": ls.TxUnderruns, "restarts": ls.Restarts,
			"sleeps": ls.Sleeps, "rx_dropped": ls.RxDropped[0], "tx_dropped": ls.TxDropped}
		if sim := s.st.Simulator(); sim != nil {
			ss := sim.Stats()
			h["simulator"] = map[string]any{"running": sim.State().Running, "ep6_sent": ss.EP6Sent, "ep2_received": ss.EP2Packets}
		}
	} else {
		h["status"] = "degraded"
		h["radio"] = map[string]any{"connected": false}
	}
	if s.opts.HealthExtra != nil {
		for k, v := range s.opts.HealthExtra() {
			h[k] = v
		}
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) rtcSessions() int {
	if s.opts.RTC == nil {
		return 0
	}
	return s.opts.RTC.Sessions()
}

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.auth.Status(r))
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch s.auth.Mode() {
	case AuthNone:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": AuthNone})
		return
	case AuthSetup:
		errJSON(w, http.StatusConflict, ErrSetupPending)
		return
	}
	b, _ := readBody(r, 4096)
	var req struct {
		Password string `json:"password"`
	}
	if json.Unmarshal(b, &req) != nil || !s.auth.CheckPassword(req.Password) {
		time.Sleep(400 * time.Millisecond) // slow down guessing
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "wrong password"})
		return
	}
	s.auth.SetCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// authErrStatus maps the errors of Auth.Setup / Auth.ChangePassword.
func authErrStatus(err error) int {
	switch {
	case errors.Is(err, ErrBadPassword), errors.Is(err, ErrPasswordRequired):
		return http.StatusBadRequest
	case errors.Is(err, ErrWrongPassword):
		return http.StatusForbidden
	case errors.Is(err, ErrSetupDone), errors.Is(err, ErrSetupPending), errors.Is(err, ErrManaged):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

func accessText(mode string) string {
	if mode == AuthNone {
		return "no password (anyone who reaches the server can operate the station)"
	}
	return "password"
}

// handleSetup stores the first-start choice, {"password":"…"} or
// {"no_password":true}. It works once: whoever opens the web UI of a new
// station first decides, and until then the station stays locked.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password   string `json:"password"`
		NoPassword bool   `json:"no_password"`
	}
	if b, err := readBody(r, 4096); err != nil || json.Unmarshal(b, &req) != nil {
		errJSON(w, http.StatusBadRequest, errors.New(`expected {"password":"…"} or {"no_password":true}`))
		return
	}
	if err := s.auth.Setup(req.Password, req.NoPassword); err != nil {
		errJSON(w, authErrStatus(err), err)
		return
	}
	mode := s.auth.Mode()
	if mode == AuthPassword {
		s.auth.SetCookie(w, r)
	}
	s.logf("access set up from %s: %s", clientIP(r), accessText(mode))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": mode})
}

// handleChangePassword changes the access chosen in the web UI:
// {"current":"…","password":"…"} or {"current":"…","no_password":true}
// ("current" only while a password is set). The browser that asked gets a
// new session; every other browser has to sign in again.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current    string `json:"current"`
		Password   string `json:"password"`
		NoPassword bool   `json:"no_password"`
	}
	if b, err := readBody(r, 4096); err != nil || json.Unmarshal(b, &req) != nil {
		errJSON(w, http.StatusBadRequest, errors.New(`expected {"current":"…","password":"…"} or {"current":"…","no_password":true}`))
		return
	}
	if err := s.auth.ChangePassword(req.Current, req.Password, req.NoPassword); err != nil {
		if errors.Is(err, ErrWrongPassword) {
			time.Sleep(400 * time.Millisecond) // slow down guessing
		}
		errJSON(w, authErrStatus(err), err)
		return
	}
	mode := s.auth.Mode()
	if mode == AuthPassword {
		s.auth.SetCookie(w, r)
	} else {
		s.auth.ClearCookie(w, r)
	}
	s.logf("access changed from %s: %s", clientIP(r), accessText(mode))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "mode": mode})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if s.st == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("station not running"))
		return
	}
	writeJSON(w, http.StatusOK, s.st.State())
}

func (s *Server) handleOffer(w http.ResponseWriter, r *http.Request) {
	b, err := readBody(r, 64<<10)
	if err != nil {
		errJSON(w, http.StatusBadRequest, err)
		return
	}
	var req rtc.OfferRequest
	if err := json.Unmarshal(b, &req); err != nil {
		errJSON(w, http.StatusBadRequest, err)
		return
	}
	if req.ClientID == "" {
		errJSON(w, http.StatusBadRequest, errors.New("client_id required"))
		return
	}
	if s.st != nil && !s.ops.isActive(req.ClientID) {
		errJSON(w, http.StatusConflict, errors.New("session not active (connect /ws/control first or take over)"))
		return
	}
	if s.opts.RTC == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("WebRTC not running"))
		return
	}
	_, answer, err := s.opts.RTC.Offer(r.Context(), req)
	if err != nil {
		errJSON(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": answer.Type.String(), "sdp": answer.SDP})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("no data directory"))
		return
	}
	b, err := s.opts.Store.Config()
	if err != nil {
		errJSON(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("no data directory"))
		return
	}
	b, err := readBody(r, 1<<20)
	if err == nil {
		err = s.opts.Store.PutConfig(b)
	}
	if err != nil {
		errJSON(w, http.StatusBadRequest, err)
		return
	}
	if s.opts.OnConfigChange != nil {
		s.opts.OnConfigChange(b)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListPresets(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("no data directory"))
		return
	}
	p, err := s.opts.Store.Presets()
	if err != nil {
		errJSON(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleSavePreset(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("no data directory"))
		return
	}
	b, err := readBody(r, 256<<10)
	var p TxPreset
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err == nil {
		p, err = s.opts.Store.SavePreset(p)
	}
	if err != nil {
		errJSON(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeletePreset(w http.ResponseWriter, r *http.Request) {
	if s.opts.Store == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("no data directory"))
		return
	}
	ok, err := s.opts.Store.DeletePreset(r.PathValue("id"))
	switch {
	case err != nil:
		errJSON(w, http.StatusInternalServerError, err)
	case !ok:
		errJSON(w, http.StatusNotFound, errors.New("no such preset"))
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

// handleTxLogs lists the TX log: one entry per transmission, newest first,
// with its summary (station/txsession.go).
func (s *Server) handleTxLogs(w http.ResponseWriter, r *http.Request) {
	if s.st == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("station not running"))
		return
	}
	l, err := s.st.TxLogs()
	switch {
	case errors.Is(err, station.ErrNoTxLog):
		errJSON(w, http.StatusNotFound, err)
	case err != nil:
		errJSON(w, http.StatusInternalServerError, err)
	default:
		writeJSON(w, http.StatusOK, l)
	}
}

// handleTxLog sends one TX log file as JSON Lines: the head, then a sample
// per meter tick.
func (s *Server) handleTxLog(w http.ResponseWriter, r *http.Request) {
	if s.st == nil {
		errJSON(w, http.StatusServiceUnavailable, errors.New("station not running"))
		return
	}
	f, err := s.st.OpenTxLog(r.PathValue("name"))
	switch {
	case errors.Is(err, station.ErrTxLogName):
		errJSON(w, http.StatusBadRequest, err)
		return
	case errors.Is(err, station.ErrNoTxLog), errors.Is(err, fs.ErrNotExist):
		errJSON(w, http.StatusNotFound, errors.New("no such TX log"))
		return
	case err != nil:
		errJSON(w, http.StatusInternalServerError, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, f)
}

// handleStatic serves the embedded frontend with an SPA fallback to
// index.html for unknown non-API paths.
func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws/") {
		errJSON(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	if s.opts.Web == nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "HermesOnline API is running; the web UI is not built into this binary.\n")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" {
		p = "index.html"
	}
	if st, err := fs.Stat(s.opts.Web, p); err != nil || st.IsDir() {
		p = "index.html" // SPA route
	}
	switch {
	case p == "index.html" || p == "sw.js":
		// the service worker must be revalidated so new builds roll out
		w.Header().Set("Cache-Control", "no-cache")
	case strings.HasSuffix(p, ".webmanifest"):
		// not in Go's builtin MIME table; slim images have no mime.types
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
	case strings.HasPrefix(p, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, s.opts.Web, p)
}
