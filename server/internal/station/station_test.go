// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// All tests run against the built-in simulator: no RF is ever generated.

func startSim(t *testing.T) *Station {
	t.Helper()
	s := New(Config{Sim: true, Logf: t.Logf})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	start := time.Now()
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = ctx
	t.Logf("station ready in %v", time.Since(start).Round(time.Millisecond))
	t.Cleanup(s.Close)
	return s
}

func listen(t *testing.T, s *Station, d time.Duration) []float32 {
	t.Helper()
	a := s.Engine().Audio()
	time.Sleep(300 * time.Millisecond) // settle after retune
	a.Reset()
	time.Sleep(d)
	st := make([]float32, a.Len()&^1)
	a.PopExact(st)
	out := make([]float32, len(st)/2) // left channel = RX1
	for i := range out {
		out[i] = st[2*i]
	}
	return out
}

func tonePower(x []float32, f float64) float64 {
	w := 2 * math.Pi * f / 48000
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + c*s1 - s2
		s2, s1 = s1, s0
	}
	return (s1*s1 + s2*s2 - c*s1*s2) / float64(len(x)*len(x))
}

func meanSq(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return s / float64(max(1, len(x)))
}

// The simulator has a carrier at 7.100000 MHz. Tuned 1 kHz below it in
// USB, the demodulator must produce a 1 kHz tone, both with the NCO on
// the VFO and with CTUN (NCO 19 kHz away, demodulator shifted).
func TestTuningAndCTUN(t *testing.T) {
	s := startSim(t)
	s.engine.UpdateRx(func(r *dsp.RxSettings) {}) // engine running
	if err := s.SetMode("USB"); err != nil {
		t.Fatal(err)
	}
	check := func(label string) {
		t.Helper()
		a := listen(t, s, 600*time.Millisecond)
		if len(a) < 20000 {
			t.Fatalf("%s: only %d audio samples", label, len(a))
		}
		purity := 10 * math.Log10(2*tonePower(a, 1000)/meanSq(a))
		st := s.State()
		t.Logf("%s: VFO %.0f centre %.0f shift %.0f: 1 kHz holds %.1f dB, S %.1f dBm (%s)", label, st.VFOA, st.CenterHz,
			st.Rx.CTUNShiftHz, purity, s.Meters().SdBm, s.Meters().SUnits)
		if purity < -3 {
			t.Errorf("%s: no clean 1 kHz beat note (%.1f dB)", label, purity)
		}
	}
	if err := s.SetFreq("a", 7_099_000); err != nil {
		t.Fatal(err)
	}
	check("NCO on VFO")
	if st := s.State(); st.CenterHz != 7_099_000 || st.Rx.CTUNShiftHz != 0 {
		t.Fatalf("centre %.0f shift %.0f", st.CenterHz, st.Rx.CTUNShiftHz)
	}

	_ = s.SetFreq("a", 7_080_000)
	_ = s.SetCTUN(true)
	_ = s.SetFreq("a", 7_099_000)
	if st := s.State(); st.CenterHz != 7_080_000 || st.Rx.CTUNShiftHz != 19_000 {
		t.Fatalf("CTUN: centre %.0f shift %.0f, want 7080000 / 19000", st.CenterHz, st.Rx.CTUNShiftHz)
	}
	check("CTUN +19 kHz")

	// Leaving 92% of the span re-centres the NCO.
	_ = s.SetFreq("a", 7_180_000)
	if st := s.State(); st.CenterHz != 7_180_000 {
		t.Fatalf("CTUN out of span: centre %.0f", st.CenterHz)
	}
}

func TestPTTOwnershipAndWatchdog(t *testing.T) {
	s := startSim(t)
	events, cancel := s.Subscribe()
	defer cancel()
	_ = s.SetDrive(0.1, nil)
	if err := s.SetPTT("op-a", true, true); err != nil { // TUNE into the simulator
		t.Fatal(err)
	}
	if err := s.SetPTT("op-b", true, false); err != ErrTxOwned {
		t.Fatalf("second operator keyed: %v", err)
	}
	for i := 0; i < 6; i++ { // heartbeats keep it up
		time.Sleep(150 * time.Millisecond)
		s.TxHeartbeat("op-a")
	}
	st := s.State()
	sim := s.Simulator().State()
	t.Logf("keyed: MOX %v tune %v owner %s; simulator sees MOX %v, TX peak %.3f", st.MOX, st.Tune, st.TxOwner,
		sim.Controls.MOX, sim.TxPeak)
	if !st.MOX || !sim.Controls.MOX || sim.TxPeak <= 0 {
		t.Fatal("TUNE did not reach the simulator")
	}
	// No more heartbeats: the deadman drops TX.
	last := time.Now()
	for s.State().MOX && time.Since(last) < 2*time.Second {
		time.Sleep(5 * time.Millisecond)
	}
	el := time.Since(last)
	t.Logf("deadman dropped TX %v after the last heartbeat", el.Round(time.Millisecond))
	// 480 ms deadman + 10 ms watchdog tick + 5 ms poll / -race scheduler slack.
	if s.State().MOX || el > 550*time.Millisecond {
		t.Fatalf("deadman too slow / not fired (%v)", el)
	}
	// The alert is published right after the MOX-off patch: wait for it
	// instead of draining only what is already buffered.
	var sawAlert bool
	deadline := time.After(500 * time.Millisecond)
wait:
	for !sawAlert {
		select {
		case ev := <-events:
			sawAlert = ev.Type == EventAlert
		case <-deadline:
			break wait
		}
	}
	if !sawAlert {
		t.Error("no alert event")
	}

	// Interlock blocks keying until cleared.
	s.ForceDropTX("amp fault")
	if err := s.SetPTT("op-a", true, false); err == nil {
		t.Fatal("keyed while interlocked")
	}
	s.ClearInterlock()
	if err := s.SetPTT("op-a", true, false); err != nil {
		t.Fatal(err)
	}
	if !s.ReleaseOwner("op-a") || s.State().MOX {
		t.Fatal("ReleaseOwner did not drop TX")
	}
}

func TestSUnits(t *testing.T) {
	for dbm, want := range map[float64]string{-73: "S9", -53: "S9+20", -79: "S8", -121: "S1", -140: "S0"} {
		if got := SUnits(dbm); got != want {
			t.Errorf("SUnits(%v) = %s, want %s", dbm, got, want)
		}
	}
}
