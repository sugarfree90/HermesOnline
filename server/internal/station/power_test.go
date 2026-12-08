// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// fakeRelay records what the station asked the power switch for.
type fakeRelay struct {
	mu  sync.Mutex
	got []bool
}

func (f *fakeRelay) Set(on bool) { f.mu.Lock(); f.got = append(f.got, on); f.mu.Unlock() }
func (f *fakeRelay) calls() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.got...)
}

// TestPowerSwitch (simulator, no RF): ON at start, OFF holdOn after the last
// client left, a client arriving within minOff waits (and is told when), ON
// once minOff has passed, the stream sleeping while the supply is off.
func TestPowerSwitch(t *testing.T) {
	never := 0.0
	s := New(Config{Sim: true, Logf: t.Logf, HL2: hl2.HardwareConfig{SleepAfterS: &never}})
	relay := &fakeRelay{}
	s.SetPowerSwitch(relay, 300*time.Millisecond, 1200*time.Millisecond)
	if c := relay.calls(); len(c) != 1 || !c[0] {
		t.Fatalf("enabling the switch: %v, want [true]", c)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	radio := func() RadioInfo { return s.State().Radio }
	if r := radio(); r.Power != PowerOn {
		t.Fatalf("power %q after start", r.Power)
	}

	// nobody connected: off after holdOn, the stream sleeps
	waitUntil(t, "power off", 3*time.Second, func() bool { return radio().Power == PowerOff })
	offAt := time.Now()
	if c := relay.calls(); len(c) != 2 || c[1] {
		t.Fatalf("relay calls %v, want [true false]", c)
	}
	waitUntil(t, "stream asleep", 2*time.Second, func() bool { return radio().Stream == "sleeping" })

	// a client right away waits for the minimum off time
	release := s.Hold()
	r := radio()
	if r.Power != PowerWaiting || r.PowerOnAtMs < offAt.Add(800*time.Millisecond).UnixMilli() {
		t.Fatalf("client within min off: power %q on at %d (off at %d)", r.Power, r.PowerOnAtMs, offAt.UnixMilli())
	}
	if len(relay.calls()) != 2 {
		t.Fatalf("relay flapped: %v", relay.calls())
	}
	waitUntil(t, "power on after min off", 3*time.Second, func() bool { return radio().Power == PowerOn })
	if d := time.Since(offAt); d < 1100*time.Millisecond {
		t.Fatalf("switched on %v after off, min off is 1.2 s", d)
	}
	if c := relay.calls(); len(c) != 3 || !c[2] {
		t.Fatalf("relay calls %v, want [true false true]", c)
	}
	waitUntil(t, "stream running", 3*time.Second, func() bool { return radio().Stream == "running" })

	// held: stays on past holdOn
	time.Sleep(600 * time.Millisecond)
	if radio().Power != PowerOn {
		t.Fatal("switched off while a client is connected")
	}
	release()
	waitUntil(t, "off again", 3*time.Second, func() bool { return radio().Power == PowerOff })

	// a client that gives up waiting: back to plain off, no relay call
	release = s.Hold()
	if radio().Power != PowerWaiting {
		t.Fatalf("power %q", radio().Power)
	}
	release()
	waitUntil(t, "waiting dropped", 2*time.Second, func() bool { return radio().Power == PowerOff })
	time.Sleep(1300 * time.Millisecond)
	if c := relay.calls(); len(c) != 4 {
		t.Fatalf("relay calls %v after the waiting client left", c)
	}

	// disabled: no power state, the stream follows sleep mode only
	s.SetPowerSwitch(nil, 0, 0)
	waitUntil(t, "stream back without the switch", 3*time.Second, func() bool { r := radio(); return r.Power == "" && r.Stream == "running" })
}

// TestPowerSwitchManual (simulator, no RF): the operator's switch. Off is
// refused while transmitting; otherwise the supply goes off at once although
// a client is connected, and stays off (keying refused) until switched on,
// which still waits for the minimum off time. Without a switch: refused.
func TestPowerSwitchManual(t *testing.T) {
	never := 0.0
	s := New(Config{Sim: true, InitialHz: 7_100_000, Logf: t.Logf, HL2: hl2.HardwareConfig{SleepAfterS: &never}})
	if err := s.SetRadioPower(false, "test"); err == nil {
		t.Fatal("switched without a power switch")
	}
	relay := &fakeRelay{}
	s.SetPowerSwitch(relay, time.Hour, 600*time.Millisecond)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	radio := func() RadioInfo { return s.State().Radio }
	release := s.Hold() // a browser stays connected throughout
	defer release()
	waitUntil(t, "stream running", 3*time.Second, func() bool { return radio().Stream == "running" })

	if err := s.SetPTT("op", true, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRadioPower(false, "test"); err == nil {
		t.Fatal("switched off while transmitting")
	}
	_ = s.SetPTT("op", false, false)

	// off: at once, with a client connected, and it stays off
	if err := s.SetRadioPower(false, "test"); err != nil {
		t.Fatal(err)
	}
	if r := radio(); r.Power != PowerOff || !r.PowerManual {
		t.Fatalf("after off: power %q manual %v", r.Power, r.PowerManual)
	}
	if c := relay.calls(); len(c) != 2 || c[1] {
		t.Fatalf("relay calls %v, want [true false]", c)
	}
	waitUntil(t, "stream asleep", 2*time.Second, func() bool { return radio().Stream == "sleeping" })
	if err := s.SetPTT("op", true, false); !errors.Is(err, ErrRadioOff) {
		t.Fatalf("keying with the radio off: %v", err)
	}
	if err := s.SendCW("op", "TEST", 20); !errors.Is(err, ErrRadioOff) {
		t.Fatalf("CW with the radio off: %v", err)
	}
	time.Sleep(800 * time.Millisecond) // past the minimum off time, client connected
	if r := radio(); r.Power != PowerOff || len(relay.calls()) != 2 {
		t.Fatalf("came back on by itself: power %q, relay %v", r.Power, relay.calls())
	}

	// on: the minimum off time has passed, so at once
	if err := s.SetRadioPower(true, "test"); err != nil {
		t.Fatal(err)
	}
	if r := radio(); r.Power != PowerOn || r.PowerManual {
		t.Fatalf("after on: power %q manual %v", r.Power, r.PowerManual)
	}
	waitUntil(t, "stream running again", 3*time.Second, func() bool { return radio().Stream == "running" })

	// off and straight on again: waits; off while waiting cancels it
	_ = s.SetRadioPower(false, "test")
	offAt := time.Now()
	_ = s.SetRadioPower(true, "test")
	if r := radio(); r.Power != PowerWaiting {
		t.Fatalf("on right after off: power %q, want waiting", r.Power)
	}
	_ = s.SetRadioPower(false, "test")
	if r := radio(); r.Power != PowerOff || !r.PowerManual {
		t.Fatalf("off while waiting: power %q manual %v", r.Power, r.PowerManual)
	}
	_ = s.SetRadioPower(true, "test")
	waitUntil(t, "on after the minimum off time", 3*time.Second, func() bool { return radio().Power == PowerOn })
	if d := time.Since(offAt); d < 500*time.Millisecond {
		t.Fatalf("on %v after off, minimum off time 0.6 s", d)
	}
	if c := relay.calls(); len(c) != 5 || !c[4] {
		t.Fatalf("relay calls %v, want [true false true false true]", c)
	}
}
