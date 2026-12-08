// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"encoding/json"
	"math"
	"math/cmplx"
	"testing"
	"time"
)

// tonePowerC is the Hann-windowed power of complex samples x at f Hz.
func tonePowerC(x []complex128, f, rate float64) float64 {
	var acc complex128
	n := float64(len(x))
	for i, v := range x {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/n)
		acc += v * complex(w, 0) * cmplx.Rect(1, -2*math.Pi*f*float64(i)/rate)
	}
	return real(acc)*real(acc) + imag(acc)*imag(acc)
}

// imd3 returns the worst third-order product relative to one tone (dBc) of
// a 700 + 1900 Hz two-tone in the PA output.
func imd3(x []complex128, rate float64) float64 {
	sign := 1.0
	if tonePowerC(x, -700, rate) > tonePowerC(x, 700, rate) {
		sign = -1
	}
	tone := math.Max(tonePowerC(x, sign*700, rate), tonePowerC(x, sign*1900, rate))
	im := math.Max(tonePowerC(x, sign*-500, rate), tonePowerC(x, sign*3100, rate))
	return 10 * math.Log10(im/tone)
}

// keyTwoTone transmits the two-tone into the simulator for d, keeping the
// deadman heartbeat alive, and returns the PA output captured at the end.
func keyTwoTone(t *testing.T, s *Station, d time.Duration, until func() bool) []complex128 {
	t.Helper()
	sim := s.Simulator()
	if err := s.SetTwoTone("ps-test", true); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.SetPTT("ps-test", false, false) }()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		s.TxHeartbeat("ps-test")
		if until != nil && until() {
			break
		}
	}
	// let the latest correction settle, then capture ~170 ms of PA output
	for i := 0; i < 8; i++ {
		time.Sleep(100 * time.Millisecond)
		s.TxHeartbeat("ps-test")
	}
	sim.ResetPAOutput()
	for i := 0; i < 4; i++ {
		time.Sleep(100 * time.Millisecond)
		s.TxHeartbeat("ps-test")
	}
	return sim.PAOutput(32768)
}

// Simulator only: no RF. The simulated HL2 PA compresses (AM/AM) and
// rotates (AM/PM); PureSignal must calibrate on a full-drive two-tone and
// cut the IMD3 of the PA output.
func TestPureSignalSim(t *testing.T) {
	s := startSim(t)
	rate := float64(s.cfg.SampleRate)
	_ = s.SetMode("USB")
	_ = s.SetFreq("a", 14_200_000)
	pa := true
	if err := s.SetDrive(1, &pa); err != nil {
		t.Fatal(err)
	}

	// armed, no calibration requested yet: the PA output is uncorrected
	if err := s.SetPS(json.RawMessage(`{"Enabled":true,"Auto":false}`)); err != nil {
		t.Fatal(err)
	}
	if k := s.client.Controls(); k.NumRx != 4 || !k.PureSignal || k.RxFreqHz[2] != 14_200_000 || k.RxFreqHz[3] != 14_200_000 || k.TxLNAGainDB != -12 {
		t.Fatalf("radio not in PureSignal mode: %+v", k)
	}
	time.Sleep(700 * time.Millisecond) // 4-DDC stream restart
	if st := s.sim.State().Controls; st.NumRx != 4 || !st.PureSignal {
		t.Fatalf("simulator did not get nrx=4 + PS bit: %+v", st)
	}
	raw := keyTwoTone(t, s, 1500*time.Millisecond, nil)
	if len(raw) < 16384 {
		t.Fatalf("PA capture too short: %d", len(raw))
	}
	before := imd3(raw, rate)
	m := s.Meters()
	if m.PS == nil || m.PS.Correcting {
		t.Fatalf("PS status before calibration: %+v", m.PS)
	}
	t.Logf("uncorrected IMD3 %.1f dBc, PS %+v", before, *m.PS)

	// arming / disarming is refused while transmitting
	_ = s.SetTwoTone("ps-test", true)
	if err := s.SetPS(json.RawMessage(`{"Enabled":false}`)); err == nil {
		t.Error("PS switched off while transmitting")
	}
	_ = s.SetPTT("ps-test", false, false)

	// PS-A: continuous calibration while transmitting
	if err := s.SetPS(json.RawMessage(`{"Auto":true}`)); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	corrected := keyTwoTone(t, s, 15*time.Second, func() bool {
		p := s.Meters().PS
		return p != nil && p.Correcting && p.CalOK >= 2
	})
	m = s.Meters()
	after := imd3(corrected, rate)
	t.Logf("PS after %v: %+v", time.Since(t0).Round(100*time.Millisecond), *m.PS)
	t.Logf("IMD3 %.1f dBc -> %.1f dBc (%.1f dB better)", before, after, before-after)
	if !m.PS.Correcting || m.PS.CalOK < 1 {
		t.Fatalf("PureSignal did not converge: %+v", *m.PS)
	}
	if m.PS.Feedback < 90 || m.PS.Feedback > 220 {
		t.Errorf("feedback level %d outside 90..220", m.PS.Feedback)
	}
	if before-after < 10 {
		t.Errorf("IMD3 improved only %.1f dB (%.1f -> %.1f dBc)", before-after, before, after)
	}
	if m.PS.Disp == nil || len(m.PS.Disp.AmpX) == 0 || len(m.PS.Disp.CorX) == 0 || len(m.PS.Disp.CorPhs) == 0 {
		t.Fatalf("PureSignal display plot data missing after calibration: %+v", m.PS.Disp)
	}

	// off: back to one receiver, status gone, correction dropped
	if err := s.SetPS(json.RawMessage(`{"Enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	if k := s.client.Controls(); k.NumRx != 1 || k.PureSignal {
		t.Fatalf("radio still in PS mode: nrx %d ps %v", k.NumRx, k.PureSignal)
	}
	if s.Meters().PS != nil {
		t.Error("PS meters still reported while off")
	}
	if s.State().MOX {
		t.Error("still transmitting")
	}
}
