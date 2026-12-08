// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// All against the built-in simulator: no RF anywhere.

func startSleepy(t *testing.T, afterS float64) *Station {
	t.Helper()
	s := New(Config{Sim: true, Logf: t.Logf, HL2: hl2.HardwareConfig{SleepAfterS: &afterS}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func waitUntil(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// radioPatches records the radio.stream values subscribers receive.
func radioPatches(t *testing.T, s *Station) func() []string {
	events, cancel := s.Subscribe()
	t.Cleanup(cancel)
	var mu sync.Mutex
	var streams []string
	go func() {
		for ev := range events {
			p, ok := ev.Data.(map[string]json.RawMessage)
			if !ok || ev.Type != EventPatch || p["radio"] == nil {
				continue
			}
			var ri RadioInfo
			_ = json.Unmarshal(p["radio"], &ri)
			mu.Lock()
			streams = append(streams, ri.Stream)
			mu.Unlock()
		}
	}()
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), streams...) }
}

// inOrder reports whether want appears in got as a subsequence.
func inOrder(got []string, want ...string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

func TestSleepAfterFrom(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		in   *float64
		want time.Duration
	}{{nil, DefaultSleepAfter}, {f(0), 0}, {f(-5), 0}, {f(90), 90 * time.Second}, {f(0.5), 500 * time.Millisecond}} {
		if got := sleepAfterFrom(hl2.HardwareConfig{SleepAfterS: c.in}); got != c.want {
			t.Errorf("sleep_after_s %v: %v, want %v", c.in, got, c.want)
		}
	}
}

// With nobody connected the radio falls asleep after hl2.sleep_after_s: the
// simulator stops streaming and open clients get a `radio` patch. A client
// (Hold) wakes it at once and keeps it awake; the idle time counts from its
// release.
func TestSleepWhenIdle(t *testing.T) {
	s := startSleepy(t, 0.4)
	sim := s.Simulator()
	streams := radioPatches(t, s)
	if s.Asleep() {
		t.Fatal("asleep right after start: the idle time counts from when the station is up")
	}

	waitUntil(t, "asleep", 3*time.Second, func() bool {
		return s.Asleep() && s.State().Radio.Stream == "sleeping" && !sim.State().Running
	})
	time.Sleep(50 * time.Millisecond)
	ep6, ep2 := sim.Stats().EP6Sent, sim.Stats().EP2Packets
	time.Sleep(400 * time.Millisecond)
	if sim.Stats().EP6Sent != ep6 || sim.Stats().EP2Packets != ep2 {
		t.Fatal("traffic between the station and the radio while asleep")
	}
	if st := s.State(); st.Radio.Connected {
		t.Fatalf("radio %+v reported connected while asleep", st.Radio)
	}

	t0 := time.Now()
	release := s.Hold()
	waitUntil(t, "awake", 2*time.Second, func() bool { return s.State().Radio.Connected && sim.State().Running })
	t.Logf("stream back %v after the client connected", time.Since(t0).Round(time.Millisecond))
	if a := listen(t, s, 400*time.Millisecond); len(a) < 10000 {
		t.Fatalf("only %d audio samples after waking", len(a))
	}
	frames := s.Engine().Spectrum()
	for len(frames) > 0 {
		<-frames
	}
	select {
	case <-frames:
	case <-time.After(time.Second):
		t.Fatal("no spectrum frame after waking")
	}
	time.Sleep(600 * time.Millisecond) // longer than sleep_after_s, but a client is connected
	if s.Asleep() || !s.State().Radio.Connected {
		t.Fatal("asleep while a client is connected")
	}

	release()
	release() // a second call does nothing
	t1 := time.Now()
	waitUntil(t, "asleep again", 3*time.Second, s.Asleep)
	if d := time.Since(t1); d < 350*time.Millisecond {
		t.Fatalf("asleep %v after the client left, want sleep_after_s = 0.4 s", d)
	}
	deadline := time.Now().Add(2 * time.Second)
	for !inOrder(streams(), "sleeping", "running", "sleeping") {
		if time.Now().After(deadline) {
			t.Fatalf("radio patches %v, want sleeping … running … sleeping", streams())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ls := s.LinkStats(); ls.Restarts != 0 || ls.Sleeps != 2 {
		t.Fatalf("restarts %d sleeps %d, want 0 and 2", ls.Restarts, ls.Sleeps)
	}
	t.Logf("radio patches: %v", streams())
}

// Two clients: the radio sleeps only when both have left.
func TestSleepWaitsForAllClients(t *testing.T) {
	s := startSleepy(t, 0.3)
	a, b := s.Hold(), s.Hold()
	a()
	time.Sleep(600 * time.Millisecond)
	if s.Asleep() {
		t.Fatal("asleep with one client still connected")
	}
	b()
	waitUntil(t, "asleep", 3*time.Second, s.Asleep)
}

// The transmitter keeps the radio awake even when its client is gone (TX is
// then dropped by the deadman; here the heartbeat is fed), and the idle time
// starts when TX ends. TUNE is keyed on the simulator only.
func TestNoSleepWhileTransmitting(t *testing.T) {
	s := startSleepy(t, 0.3)
	release := s.Hold()
	if err := s.SetPTT("op", true, true); err != nil {
		t.Fatal(err)
	}
	release()
	for end := time.Now().Add(900 * time.Millisecond); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		s.TxHeartbeat("op")
		if s.Asleep() {
			t.Fatal("asleep while transmitting")
		}
	}
	if err := s.SetPTT("op", false, false); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "asleep after TX", 3*time.Second, s.Asleep)
}

// hl2.sleep_after_s applies live: 0 wakes a sleeping radio and keeps it
// streaming; no value means the default.
func TestSleepConfigLive(t *testing.T) {
	s := startSleepy(t, 0.3)
	waitUntil(t, "asleep", 3*time.Second, s.Asleep)
	off := 0.0
	s.ApplyHL2Config(hl2.HardwareConfig{SleepAfterS: &off}, dsp.DefaultSimCalOffsetDb)
	waitUntil(t, "awake with sleep off", 2*time.Second, func() bool { return !s.Asleep() && s.State().Radio.Connected })
	time.Sleep(600 * time.Millisecond)
	if s.Asleep() || s.SleepAfter() != 0 {
		t.Fatalf("asleep %v, sleep after %v with sleep_after_s = 0", s.Asleep(), s.SleepAfter())
	}
	s.ApplyHL2Config(hl2.HardwareConfig{}, dsp.DefaultSimCalOffsetDb)
	if s.SleepAfter() != DefaultSleepAfter {
		t.Fatalf("sleep after %v without the setting, want %v", s.SleepAfter(), DefaultSleepAfter)
	}
}
