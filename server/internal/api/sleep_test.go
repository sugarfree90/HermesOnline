// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

func waitTrue(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type healthDoc struct {
	Status      string            `json:"status"`
	SleepAfterS float64           `json:"sleep_after_s"`
	Radio       station.RadioInfo `json:"radio"`
	Link        struct {
		Sleeps   uint64 `json:"sleeps"`
		Restarts uint64 `json:"restarts"`
	} `json:"link"`
}

// A browser control socket wakes the sleeping radio, keeps it awake and sees
// the stream state live (radio patches); /api/health stays "ok" while the
// radio sleeps (simulator only).
func TestWSWakesSleepingRadio(t *testing.T) {
	after := 0.3
	st := station.New(station.Config{Sim: true, Logf: t.Logf, HL2: hl2.HardwareConfig{SleepAfterS: &after}})
	if err := st.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := httptest.NewServer(NewServer(Options{Station: st, Sim: true, Logf: t.Logf}).Handler())
	defer ts.Close()
	health := func() healthDoc {
		code, body := do(t, ts.Client(), "GET", ts.URL+"/api/health", "")
		var h healthDoc
		if code != 200 || json.Unmarshal([]byte(body), &h) != nil {
			t.Fatalf("health: %d %s", code, body)
		}
		return h
	}

	waitTrue(t, "asleep", 3*time.Second, st.Asleep)
	if h := health(); h.Status != "ok" || h.Radio.Stream != "sleeping" || h.Radio.Connected || h.Link.Sleeps != 1 || h.SleepAfterS != 0.3 {
		t.Fatalf("health while asleep: %+v", h)
	}

	// The page learns the stream is up either from the initial state (the
	// stream is usually back before it is sent) or from a later radio patch.
	running := func(m map[string]json.RawMessage) bool {
		var d struct {
			Radio *station.RadioInfo `json:"radio"`
		}
		_ = json.Unmarshal(m["data"], &d)
		return d.Radio != nil && d.Radio.Connected && d.Radio.Stream == "running"
	}
	w := dialWS(t, ts.URL, "op-a")
	if first := w.wait("state", 2*time.Second, nil); running(first) {
		t.Log("initial state already shows the stream running")
	} else {
		var d struct {
			Radio station.RadioInfo `json:"radio"`
		}
		_ = json.Unmarshal(first["data"], &d)
		t.Logf("initial state: stream %q, waiting for the radio patch", d.Radio.Stream)
		w.wait("patch", 2*time.Second, running)
	}
	w.wait("meters", time.Second, nil)
	time.Sleep(600 * time.Millisecond) // twice sleep_after_s with the page open
	if st.Asleep() {
		t.Fatal("asleep with a browser connected")
	}
	if h := health(); h.Status != "ok" || h.Radio.Stream != "running" || !h.Radio.Connected || h.Link.Restarts != 0 {
		t.Fatalf("health with a browser: %+v", h)
	}

	w.conn.Close(websocket.StatusNormalClosure, "")
	waitTrue(t, "asleep after the browser left", 3*time.Second, st.Asleep)
	if h := health(); h.Status != "ok" || h.Link.Sleeps != 2 {
		t.Fatalf("health after the browser left: %+v", h)
	}
}
