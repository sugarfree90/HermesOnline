// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// fakeClock is an injectable clock for the watchdog.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeRadio stands for the MOX state and TX IQ buffer the drop callback
// must clear (no RF anywhere).
type fakeRadio struct {
	mox  atomic.Bool
	txIQ *hl2.IQRing
}

func newWatchdogRig(t *testing.T) (*Watchdog, *fakeClock, *fakeRadio) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	radio := &fakeRadio{txIQ: hl2.NewIQRing(4800)}
	w := NewWatchdog(WatchdogConfig{}, clk.Now, func(a Alert) {
		radio.mox.Store(false)
		radio.txIQ.Reset()
	})
	return w, clk, radio
}

func (r *fakeRadio) key(w *Watchdog) {
	if err := w.CanTransmit(); err != nil {
		return
	}
	r.mox.Store(true)
	r.txIQ.Push(make([]float64, 2*960))
	w.SetTX(true)
}

// step advances the clock in 10 ms ticks, optionally feeding heartbeats.
func step(w *Watchdog, clk *fakeClock, d time.Duration, beat bool) {
	for el := time.Duration(0); el < d; el += 10 * time.Millisecond {
		clk.Advance(10 * time.Millisecond)
		if beat && el%(150*time.Millisecond) == 0 {
			w.FeedTxHeartbeat()
		}
		w.Tick()
	}
}

func expectDrop(t *testing.T, w *Watchdog, r *fakeRadio, kind AlertKind) {
	t.Helper()
	if r.mox.Load() {
		t.Fatalf("MOX still true, expected %s drop", kind)
	}
	if r.txIQ.Len() != 0 {
		t.Fatalf("TX IQ buffer not flushed (%d samples)", r.txIQ.Len())
	}
	select {
	case a := <-w.Alerts():
		if a.Kind != kind {
			t.Fatalf("alert %s (%s), want %s", a.Kind, a.Reason, kind)
		}
		t.Logf("alert: %s — %s", a.Kind, a.Reason)
	default:
		t.Fatalf("no alert for %s", kind)
	}
}

func TestWatchdogDeadman(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	step(w, clk, 2*time.Second, true) // heartbeats every 150 ms keep TX up
	if !r.mox.Load() {
		t.Fatal("TX dropped despite heartbeats")
	}
	step(w, clk, 550*time.Millisecond, false)
	expectDrop(t, w, r, AlertDeadman)
}

func TestWatchdogDeadmanBoundary(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	step(w, clk, 470*time.Millisecond, false)
	if !r.mox.Load() {
		t.Fatal("dropped before the 480 ms deadman")
	}
	step(w, clk, 30*time.Millisecond, false)
	expectDrop(t, w, r, AlertDeadman)
}

func TestWatchdogSWR(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	// A short SWR spike (< 500 ms) is tolerated.
	w.UpdateSWR(3.1)
	step(w, clk, 300*time.Millisecond, true)
	w.UpdateSWR(1.2)
	step(w, clk, 100*time.Millisecond, true)
	if !r.mox.Load() {
		t.Fatal("dropped on a 300 ms SWR spike")
	}
	w.UpdateSWR(3.1)
	for el := time.Duration(0); el < 550*time.Millisecond; el += 50 * time.Millisecond {
		step(w, clk, 50*time.Millisecond, true)
		w.UpdateSWR(3.1)
	}
	expectDrop(t, w, r, AlertSWR)
}

func TestWatchdogTemperature(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	w.UpdateTempC(45)
	step(w, clk, 200*time.Millisecond, true)
	if !r.mox.Load() {
		t.Fatal("dropped at 45 °C")
	}
	w.UpdateTempC(56)
	expectDrop(t, w, r, AlertTemp)
	r.key(w) // still too hot: keying refused
	if r.mox.Load() {
		t.Fatal("keyed while PA at 56 °C")
	}
	w.UpdateTempC(50)
	r.key(w)
	if !r.mox.Load() {
		t.Fatal("keying refused after cool-down")
	}
}

func TestWatchdogTOT(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	step(w, clk, 179*time.Second, true)
	if !r.mox.Load() {
		t.Fatal("dropped before TOT")
	}
	step(w, clk, 2*time.Second, true)
	expectDrop(t, w, r, AlertTOT)
}

func TestWatchdogTOTLonger(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	w.UpdateConfig(WatchdogConfig{TOT: 10 * time.Minute})
	r.key(w)
	step(w, clk, 9*time.Minute, true)
	if !r.mox.Load() {
		t.Fatal("dropped before the 10 min TOT")
	}
	step(w, clk, 61*time.Second, true)
	expectDrop(t, w, r, AlertTOT)
}

// TOT off: a transmission has no time limit while the heartbeat flows, and
// the deadman still drops it when the browser goes away.
func TestWatchdogTOTOff(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	w.UpdateConfig(WatchdogConfig{TOTDisabled: true})
	r.key(w)
	step(w, clk, 15*time.Minute, true)
	if !r.mox.Load() {
		t.Fatal("dropped with the TX timeout off")
	}
	step(w, clk, 600*time.Millisecond, false)
	expectDrop(t, w, r, AlertDeadman)
}

func TestWatchdogInterlock(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	r.key(w)
	step(w, clk, 100*time.Millisecond, true)
	w.ForceDropTX("amplifier fault: high reflected power")
	expectDrop(t, w, r, AlertInterlock)
	r.key(w)
	if r.mox.Load() {
		t.Fatal("keyed while interlocked")
	}
	w.ClearInterlock()
	r.key(w)
	if !r.mox.Load() {
		t.Fatal("keying refused after interlock cleared")
	}
}

// The watchdog's drop callback is wired to the real engine: MOX drops and
// the engine stops producing TX IQ.
func TestWatchdogDropsEngineMOX(t *testing.T) {
	rig := startEngine(t, Config{})
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	w := NewWatchdog(WatchdogConfig{}, clk.Now, func(Alert) {
		rig.e.SetMOX(false)
		rig.tx.Reset()
	})
	rig.e.UpdateTx(func(s *TxSettings) { s.Tune = true })
	rig.e.SetMOX(true)
	w.SetTX(true)
	deadline := time.Now().Add(2 * time.Second)
	for rig.tx.Len() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if rig.tx.Len() == 0 {
		t.Fatal("TUNE produced no TX IQ")
	}
	step(w, clk, 550*time.Millisecond, false)
	if rig.e.MOX() {
		t.Fatal("engine MOX still on after deadman")
	}
	rig.e.Sync(func() {})
	rig.tx.Reset()
	time.Sleep(50 * time.Millisecond)
	if n := rig.tx.Len(); n != 0 {
		t.Fatalf("engine still produced %d TX samples after the drop", n)
	}
}

func TestWatchdogSWRDisabled(t *testing.T) {
	w, clk, r := newWatchdogRig(t)
	w.UpdateConfig(WatchdogConfig{SWRLimit: 2.0, SWRProtectionDisabled: true})
	r.key(w)
	w.UpdateSWR(6.0)
	step(w, clk, 1200*time.Millisecond, true)
	w.UpdateSWR(6.0)
	if !r.mox.Load() {
		t.Fatal("watchdog dropped TX despite SWRProtectionDisabled=true")
	}
	// Thermal limit still drops TX even when SWR protection is off.
	w.UpdateTempC(60)
	expectDrop(t, w, r, AlertTemp)
}
