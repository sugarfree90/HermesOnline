// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/bcrypt"

	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

func do(t *testing.T, c *http.Client, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestAuthPasswordMode(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	auth, err := NewAuth(AuthConfig{Mode: AuthPassword, Password: "73-de-sp", DataDir: dir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	store, _ := NewStore(dir)
	ts := httptest.NewServer(NewServer(Options{Auth: auth, Store: store}).Handler())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}

	if code, _ := do(t, c, "GET", ts.URL+"/api/health", ""); code != 200 {
		t.Fatalf("health %d", code)
	}
	for _, p := range []string{"/api/config", "/api/presets/tx", "/api/state", "/ws/control"} {
		if code, _ := do(t, c, "GET", ts.URL+p, ""); code != http.StatusUnauthorized {
			t.Fatalf("GET %s without cookie: %d, want 401", p, code)
		}
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/webrtc/offer", `{}`); code != http.StatusUnauthorized {
		t.Fatalf("offer without cookie: %d", code)
	}
	if code, _ := do(t, c, "POST", ts.URL+"/api/auth/login", `{"password":"wrong"}`); code != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", code)
	}
	if _, body := do(t, c, "GET", ts.URL+"/api/auth/status", ""); !strings.Contains(body, `"authenticated":false`) {
		t.Fatalf("status before login: %s", body)
	}
	code, _ := do(t, c, "POST", ts.URL+"/api/auth/login", `{"password":"73-de-sp"}`)
	if code != 200 {
		t.Fatalf("login %d", code)
	}
	u, _ := http.NewRequest("GET", ts.URL, nil)
	var cookie *http.Cookie
	for _, ck := range jar.Cookies(u.URL) {
		if ck.Name == CookieName {
			cookie = ck
		}
	}
	if cookie == nil {
		t.Fatal("no session cookie")
	}
	if code, body := do(t, c, "GET", ts.URL+"/api/config", ""); code != 200 || body != "{}" {
		t.Fatalf("config after login: %d %s", code, body)
	}
	if _, body := do(t, c, "GET", ts.URL+"/api/auth/status", ""); !strings.Contains(body, `"authenticated":true`) {
		t.Fatalf("status after login: %s", body)
	}

	// Cookie attributes: HttpOnly, SameSite=Lax, ~30 days.
	resp, _ := http.Post(ts.URL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"73-de-sp"}`))
	sc := resp.Header.Get("Set-Cookie")
	resp.Body.Close()
	t.Logf("Set-Cookie: %.60s… %s", sc, sc[strings.Index(sc, "; "):])
	if !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Lax") || !strings.Contains(sc, "Max-Age=2592000") {
		t.Fatalf("cookie attributes: %s", sc)
	}

	// Tampered and expired tokens are rejected.
	tok := cookie.Value
	bad := tok[:len(tok)-2] + "xx"
	req, _ := http.NewRequest("GET", ts.URL+"/api/config", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: bad})
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 401 {
		t.Fatalf("tampered token accepted: %d", r.StatusCode)
	}
	now = now.Add(SessionTTL + time.Minute)
	if code, _ := do(t, c, "GET", ts.URL+"/api/config", ""); code != 401 {
		t.Fatalf("expired token accepted: %d", code)
	}
	now = now.Add(-SessionTTL)

	// Logout clears the cookie.
	do(t, c, "POST", ts.URL+"/api/auth/logout", "")
	if code, _ := do(t, c, "GET", ts.URL+"/api/config", ""); code != 401 {
		t.Fatalf("after logout: %d", code)
	}

	// The secret persists across restarts (cookies survive a restart).
	auth2, _ := NewAuth(AuthConfig{Mode: AuthPassword, Password: "73-de-sp", DataDir: dir, Now: func() time.Time { return now }})
	if err := auth2.Verify(tok); err != nil {
		t.Fatalf("token from before restart rejected: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dir, "jwt.secret")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("jwt.secret: %v %v", st, err)
	}
}

func TestAuthHashes(t *testing.T) {
	h, _ := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	a, err := NewAuth(AuthConfig{Mode: AuthPassword, PasswordHash: string(h), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !a.CheckPassword("secret") || a.CheckPassword("Secret") {
		t.Fatal("bcrypt check")
	}
	// sha256("1234")
	a, _ = NewAuth(AuthConfig{Mode: AuthPassword, PasswordHash: "sha256:03ac674216f3e15c761ee1a5e255f067953623c8b388b4459e13f978d7c846f4", DataDir: t.TempDir()})
	if !a.CheckPassword("1234") || a.CheckPassword("12345") {
		t.Fatal("sha256 check")
	}
	// AUTH_MODE=password without a password: the web UI sets it on the
	// first start, and "no password" is not offered.
	a, err = NewAuth(AuthConfig{Mode: AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode() != AuthSetup || a.CheckPassword("") || a.allowNone {
		t.Fatalf("password mode without a password: mode %s, allowNone %v", a.Mode(), a.allowNone)
	}
	if _, err := NewAuth(AuthConfig{Mode: "pin"}); err == nil {
		t.Fatal("unknown AUTH_MODE accepted")
	}
	if _, err := NewAuth(AuthConfig{PasswordHash: "md5:abc"}); err == nil {
		t.Fatal("unknown hash format accepted")
	}
}

func TestAuthNoneAndStore(t *testing.T) {
	dir := t.TempDir()
	store, _ := NewStore(dir)
	ts := httptest.NewServer(NewServer(Options{Store: store}).Handler())
	defer ts.Close()
	c := ts.Client()
	if code, _ := do(t, c, "GET", ts.URL+"/api/config", ""); code != 200 {
		t.Fatalf("AUTH_MODE=none config: %d", code)
	}
	if code, _ := do(t, c, "PUT", ts.URL+"/api/config", `[1,2]`); code != 400 {
		t.Fatalf("non-object config accepted: %d", code)
	}
	if code, _ := do(t, c, "PUT", ts.URL+"/api/config", `{"station":{"call":"SP0ABC"},"cal_db":-10.5}`); code != 200 {
		t.Fatalf("put config: %d", code)
	}
	if _, body := do(t, c, "GET", ts.URL+"/api/config", ""); !strings.Contains(body, "SP0ABC") {
		t.Fatalf("config round trip: %s", body)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, ".config.json.tmp-*")); len(m) != 0 {
		t.Fatalf("temp files left: %v", m)
	}
	code, body := do(t, c, "POST", ts.URL+"/api/presets/tx", `{"name":"DX","mode":"USB","drive":0.8,"tx":{"CFC":true,"CFCPreset":"dx_punch","Compressor":true,"CompressorDb":8}}`)
	if code != 200 {
		t.Fatalf("save preset %d %s", code, body)
	}
	var p TxPreset
	_ = json.Unmarshal([]byte(body), &p)
	if p.ID == "" {
		t.Fatal("no preset id")
	}
	if _, body := do(t, c, "GET", ts.URL+"/api/presets/tx", ""); !strings.Contains(body, `"dx_punch"`) {
		t.Fatalf("list presets: %s", body)
	}
	if code, _ := do(t, c, "DELETE", ts.URL+"/api/presets/tx/"+p.ID, ""); code != 200 {
		t.Fatalf("delete preset %d", code)
	}
	if code, _ := do(t, c, "DELETE", ts.URL+"/api/presets/tx/"+p.ID, ""); code != 404 {
		t.Fatalf("second delete %d", code)
	}
	if code, body := do(t, c, "GET", ts.URL+"/some/spa/route", ""); code != 200 || !strings.Contains(body, "not built") {
		t.Fatalf("static fallback: %d %s", code, body)
	}
	if code, _ := do(t, c, "GET", ts.URL+"/api/nope", ""); code != 404 {
		t.Fatalf("unknown API path: %d", code)
	}
}

// --- /ws/control against the simulator ----------------------------------------

type wsc struct {
	t       *testing.T
	conn    *websocket.Conn
	ctx     context.Context
	msgs    chan map[string]json.RawMessage
	backlog []map[string]json.RawMessage
}

func dialWS(t *testing.T, base, client string) *wsc {
	t.Helper()
	ctx := context.Background()
	u := "ws" + strings.TrimPrefix(base, "http") + "/ws/control?client=" + client
	conn, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := &wsc{t: t, conn: conn, ctx: ctx, msgs: make(chan map[string]json.RawMessage, 1024)}
	go func() {
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				close(w.msgs)
				return
			}
			var m map[string]json.RawMessage
			if json.Unmarshal(b, &m) == nil {
				w.msgs <- m
			}
		}
	}()
	return w
}

func (w *wsc) send(v any) {
	b, _ := json.Marshal(v)
	if err := w.conn.Write(w.ctx, websocket.MessageText, b); err != nil {
		w.t.Fatal(err)
	}
}

// wait returns the first message of type typ (and matching pred).
func (w *wsc) wait(typ string, d time.Duration, pred func(map[string]json.RawMessage) bool) map[string]json.RawMessage {
	w.t.Helper()
	match := func(m map[string]json.RawMessage) bool {
		var mt string
		_ = json.Unmarshal(m["type"], &mt)
		return mt == typ && (pred == nil || pred(m))
	}
	for i, m := range w.backlog {
		if match(m) {
			w.backlog = append(w.backlog[:i], w.backlog[i+1:]...)
			return m
		}
	}
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-w.msgs:
			if !ok {
				w.t.Fatalf("connection closed waiting for %s", typ)
			}
			if match(m) {
				return m
			}
			var mt string
			_ = json.Unmarshal(m["type"], &mt)
			if mt != "meters" && mt != "wideband" && len(w.backlog) < 256 {
				w.backlog = append(w.backlog, m)
			}
		case <-deadline:
			w.t.Fatalf("no %s within %v", typ, d)
		}
	}
}

func (w *wsc) cmd(id int, cmd string, data any) {
	w.t.Helper()
	w.send(map[string]any{"type": "cmd", "id": id, "cmd": cmd, "data": data})
	m := w.wait("ack", 3*time.Second, func(m map[string]json.RawMessage) bool { return string(m["id"]) == itoa(id) })
	if string(m["ok"]) != "true" {
		w.t.Fatalf("%s rejected: %s", cmd, m["error"])
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func moxPatch(want bool) func(map[string]json.RawMessage) bool {
	return func(m map[string]json.RawMessage) bool {
		var d map[string]json.RawMessage
		_ = json.Unmarshal(m["data"], &d)
		v, ok := d["mox"]
		return ok && string(v) == map[bool]string{true: "true", false: "false"}[want]
	}
}

func TestWSControlDeadman(t *testing.T) {
	st := station.New(station.Config{Sim: true, Logf: t.Logf})
	if err := st.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServer(Options{Station: st, Sim: true, Logf: t.Logf})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	code, body := do(t, ts.Client(), "GET", ts.URL+"/api/health", "")
	t.Logf("health: %d %s", code, strings.TrimSpace(body))
	if code != 200 || !strings.Contains(body, `"mode":"sim"`) || !strings.Contains(body, `"connected":true`) {
		t.Fatalf("health: %d %s", code, body)
	}

	a := dialWS(t, ts.URL, "op-a")
	a.wait("hello", 2*time.Second, nil)
	state := a.wait("state", 2*time.Second, nil)
	if !strings.Contains(string(state["data"]), `"vfo_a":7100000`) {
		t.Fatalf("initial state: %.200s", state["data"])
	}
	a.cmd(1, "set_freq", map[string]any{"hz": 14_200_000})
	a.wait("patch", time.Second, func(m map[string]json.RawMessage) bool { return strings.Contains(string(m["data"]), `"band":"20m"`) })
	a.cmd(2, "set_dsp", map[string]any{"NR": 2, "AGC": 4})
	a.wait("meters", time.Second, nil)

	// 1) Key (TUNE into the simulator), heartbeat for 1 s, then stop.
	a.cmd(3, "set_drive", map[string]any{"power": 0.1})
	a.cmd(4, "set_tune", map[string]any{"on": true})
	a.wait("patch", time.Second, moxPatch(true))
	var last time.Time
	for i := 0; i < 7; i++ {
		a.send(map[string]any{"type": "tx_heartbeat"})
		last = time.Now()
		time.Sleep(150 * time.Millisecond)
	}
	if !st.State().MOX {
		t.Fatal("TX dropped despite heartbeats")
	}
	a.wait("patch", 2*time.Second, moxPatch(false))
	el := time.Since(last)
	alert := a.wait("alert", time.Second, nil)
	t.Logf("heartbeats stopped: MOX false after %v (since last heartbeat); alert %s", el.Round(time.Millisecond), alert["data"])
	if el > 500*time.Millisecond {
		t.Errorf("deadman took %v", el)
	}

	// 2) Single active session: a second client without takeover gets 4010
	// session_busy; ?takeover=1 evicts the first (4009 kicked) and drops its TX.
	bURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/control?client=op-b"
	bConn, _, err := websocket.Dial(context.Background(), bURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, msgB, err := bConn.Read(context.Background())
	if err != nil || !strings.Contains(string(msgB), `"session_busy"`) {
		t.Fatalf("op-b expected session_busy, got %q (%v)", msgB, err)
	}
	_, _, closeErr := bConn.Read(context.Background())
	if websocket.CloseStatus(closeErr) != WSCodeBusy {
		t.Fatalf("op-b close status = %d, want %d (%v)", websocket.CloseStatus(closeErr), WSCodeBusy, closeErr)
	}
	bConn.CloseNow()

	// WebRTC offer from non-active op-b is rejected with 409 Conflict.
	if code, _ := do(t, ts.Client(), "POST", ts.URL+"/api/webrtc/offer", `{"client_id":"op-b","type":"offer","sdp":"m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n"}`); code != http.StatusConflict {
		t.Fatalf("offer from non-active client gave %d, want 409", code)
	}

	// op-a keys TX, then op-b takes over with ?takeover=1 -> op-a is kicked
	// (4009) and TX is dropped immediately.
	a.cmd(5, "set_ptt", map[string]any{"on": true})
	a.send(map[string]any{"type": "tx_heartbeat"})
	if !st.State().MOX {
		t.Fatal("op-a not keyed")
	}
	takeStart := time.Now()
	b := dialWS(t, ts.URL, "op-b&takeover=1")
	bState := b.wait("state", 2*time.Second, nil)
	if !strings.Contains(string(bState["data"]), `"mox":false`) {
		t.Fatalf("takeover initial state still has MOX: %.200s", bState["data"])
	}
	a.wait("kicked", 2*time.Second, nil)
	dl := time.Now().Add(200 * time.Millisecond)
	for st.State().MOX && time.Now().Before(dl) {
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("takeover dropped TX in %v", time.Since(takeStart).Round(time.Millisecond))
	if st.State().MOX {
		t.Fatal("TX still active after takeover")
	}

	// Verify op-b disconnect drops TX cleanly too.
	b.cmd(6, "set_ptt", map[string]any{"on": true})
	b.send(map[string]any{"type": "tx_heartbeat"})
	closed := time.Now()
	b.conn.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(500 * time.Millisecond)
	for st.State().MOX && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st.State().MOX {
		t.Fatalf("disconnect drop did not clear MOX within 500ms")
	}
	t.Logf("WS closed while transmitting: MOX false after %v", time.Since(closed).Round(time.Millisecond))
}
