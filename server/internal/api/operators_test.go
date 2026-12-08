// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

// knockOnce opens /ws/control as a second operator and returns the
// session_busy message (who holds the session) and the close code.
func knockOnce(t *testing.T, base, query string) (map[string]json.RawMessage, websocket.StatusCode) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(base, "http") + "/ws/control?" + query
	c, _, err := websocket.Dial(context.Background(), u, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, b, err := c.Read(context.Background())
	if err != nil {
		t.Fatalf("knock: %v", err)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	_, _, err = c.Read(context.Background())
	return m, websocket.CloseStatus(err)
}

// TestSessionKnockAndHandOver: B knocks while A holds the session; B is told
// who A is, A is shown who B is; A keeps it once (B's knocks stop popping up
// and B is told), then hands it over: A is disconnected and only B gets in.
func TestSessionKnockAndHandOver(t *testing.T) {
	st := station.New(station.Config{Sim: true, Logf: t.Logf})
	if err := st.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServer(Options{Station: st, Sim: true, Logf: t.Logf})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	a := dialWS(t, ts.URL, "op-a&call=sp5abc&name="+url.QueryEscape("Shack PC")+"&desc="+url.QueryEscape("main station"))
	a.wait("state", 2*time.Second, nil)

	bq := "client=op-b&call=SQ5XYZ&name=" + url.QueryEscape("Laptop") + "&desc=" + url.QueryEscape("garden")
	m, code := knockOnce(t, ts.URL, bq)
	if code != WSCodeBusy {
		t.Fatalf("knock close code %d, want %d", code, WSCodeBusy)
	}
	var busy busyInfo
	_ = json.Unmarshal(m["data"], &busy)
	if busy.Owner.Call != "SP5ABC" || busy.Owner.Name != "Shack PC" || busy.Owner.Desc != "main station" || busy.Owner.IP == "" || busy.Owner.SinceMs == 0 {
		t.Fatalf("busy owner = %+v", busy.Owner)
	}
	if !strings.Contains(string(m["error"]), "SP5ABC · Shack PC") {
		t.Fatalf("busy message %s", m["error"])
	}
	k := a.wait("session_knock", 2*time.Second, nil)
	var who Operator
	_ = json.Unmarshal(k["data"], &who)
	if who.ClientID != "op-b" || who.Call != "SQ5XYZ" || who.Name != "Laptop" || who.IP == "" {
		t.Fatalf("knock shows %+v", who)
	}

	// A keeps it: B is told on its next knock
	a.cmd(1, "session_decline", map[string]any{"to": "op-b"})
	m, _ = knockOnce(t, ts.URL, bq)
	_ = json.Unmarshal(m["data"], &busy)
	if !busy.Declined {
		t.Fatalf("declined not reported: %s", m["data"])
	}
	// B asks once more: A is shown the knock again
	m, _ = knockOnce(t, ts.URL, bq+"&again=1")
	busy = busyInfo{}
	_ = json.Unmarshal(m["data"], &busy)
	if busy.Declined {
		t.Fatalf("asking again still declined: %s", m["data"])
	}
	a.wait("session_knock", 2*time.Second, nil)

	// A hands it over: A is kicked with who got it, a third operator is
	// refused while it is reserved, B gets in
	a.cmd(2, "session_handover", map[string]any{"to": "op-b"})
	kk := a.wait("kicked", 2*time.Second, nil)
	if !strings.Contains(string(kk["error"]), "handed the session over to SQ5XYZ") {
		t.Fatalf("kicked message %s", kk["error"])
	}
	time.Sleep(200 * time.Millisecond)
	m, code = knockOnce(t, ts.URL, "client=op-c&call=SP9CCC")
	if code != WSCodeBusy || !strings.Contains(string(m["error"]), "handed over to SQ5XYZ") {
		t.Fatalf("third operator during the hand-over: %d %s", code, m["error"])
	}
	b := dialWS(t, ts.URL, "op-b&call=SQ5XYZ")
	b.wait("state", 2*time.Second, nil)
	if srv.ActiveOperator() != "op-b" {
		t.Fatalf("active = %q", srv.ActiveOperator())
	}
	// only the owner may hand over
	b.send(map[string]any{"type": "cmd", "id": 9, "cmd": "session_handover", "data": map[string]any{"to": "op-x"}})
	ack := b.wait("ack", 2*time.Second, nil)
	if string(ack["ok"]) == "true" {
		t.Fatal("hand-over to an operator who did not knock was accepted")
	}

	// a forced take-over tells B who took it
	c := dialWS(t, ts.URL, "op-c&takeover=1&call=SP9CCC&name=tablet")
	c.wait("state", 2*time.Second, nil)
	kk = b.wait("kicked", 2*time.Second, nil)
	if !strings.Contains(string(kk["error"]), "taken over by SP9CCC · tablet") {
		t.Fatalf("forced take-over message %s", kk["error"])
	}
}

func TestClientIP(t *testing.T) {
	for _, c := range []struct{ remote, xri, xff, want string }{
		{"192.0.2.7:5000", "", "", "192.0.2.7"},
		{"192.0.2.7:5000", "198.51.100.1", "", "192.0.2.7"},     // a LAN peer cannot claim another address
		{"172.17.0.2:5000", "198.51.100.1", "", "198.51.100.1"}, // the HTTPS proxy in Docker
		{"127.0.0.1:5000", "", "198.51.100.2, 172.17.0.2", "198.51.100.2"},
	} {
		r := httptest.NewRequest("GET", "/ws/control", nil)
		r.RemoteAddr = c.remote
		if c.xri != "" {
			r.Header.Set("X-Real-IP", c.xri)
		}
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r); got != c.want {
			t.Errorf("clientIP(%s, %q, %q) = %q, want %q", c.remote, c.xri, c.xff, got, c.want)
		}
	}
	if got := closeReason(strings.Repeat("é", 100)); len(got) > 123 {
		t.Errorf("close reason %d bytes", len(got))
	}
}
