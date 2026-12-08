// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"math"
	"testing"
	"time"
)

// listenStereo returns d of fresh RX audio split into L and R.
func listenStereo(t *testing.T, s *Station, d time.Duration) (l, r []float32) {
	t.Helper()
	a := s.Engine().Audio()
	time.Sleep(400 * time.Millisecond) // settle after retune / stream restart
	a.Reset()
	time.Sleep(d)
	st := make([]float32, a.Len()&^1)
	a.PopExact(st)
	for i := 0; i+1 < len(st); i += 2 {
		l, r = append(l, st[i]), append(r, st[i+1])
	}
	return l, r
}

func purityDb(x []float32, f float64) float64 {
	return 10 * math.Log10(2*tonePower(x, f)/meanSq(x))
}

// Simulator only (no RF). Carriers at 7.100 and 14.200 MHz: RX1 1 kHz
// below the first (1 kHz tone, left), RX2 on VFO B 1.5 kHz below the
// second (1.5 kHz tone, right).
func TestRX2Stereo(t *testing.T) {
	s := startSim(t)
	_ = s.SetMode("USB")
	_ = s.SetFreq("a", 7_099_000)
	_ = s.SetFreq("b", 14_198_500)

	// RX2 off: RX1 on both channels
	l, r := listenStereo(t, s, 500*time.Millisecond)
	if len(l) < 15000 {
		t.Fatalf("only %d audio samples", len(l))
	}
	if pl, pr := purityDb(l, 1000), purityDb(r, 1000); pl < -3 || pr < -3 {
		t.Fatalf("RX2 off: RX1 1 kHz not on both channels (L %.1f dB, R %.1f dB)", pl, pr)
	}
	if m := s.Meters(); m.S2dBm != nil {
		t.Fatalf("RX2 S-meter reported while off: %v", *m.S2dBm)
	}

	if err := s.SetRX2(true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRx2Mode("USB"); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); !st.Rx2On || st.Rx2Mode != "USB" || s.client.ActiveNumRx() != 2 {
		// the stream restart is asynchronous: give it a moment
		time.Sleep(300 * time.Millisecond)
		if s.client.ActiveNumRx() != 2 {
			t.Fatalf("RX2 state %+v, radio nrx %d", st.Rx2On, s.client.ActiveNumRx())
		}
	}
	l, r = listenStereo(t, s, 800*time.Millisecond)
	l1, l15 := purityDb(l, 1000), purityDb(l, 1500)
	r1, r15 := purityDb(r, 1000), purityDb(r, 1500)
	m := s.Meters()
	var s2 float64
	if m.S2dBm != nil {
		s2 = *m.S2dBm
	}
	t.Logf("RX2 on: L 1 kHz %.1f dB / 1.5 kHz %.1f dB; R 1 kHz %.1f dB / 1.5 kHz %.1f dB; S1 %.1f dBm, S2 %.1f dBm (%s); underruns %d",
		l1, l15, r1, r15, m.SdBm, s2, m.S2Units, s.engine.RX2Underruns())
	if l1 < -3 || r15 < -3 {
		t.Errorf("RX1 not left / RX2 not right (L 1 kHz %.1f dB, R 1.5 kHz %.1f dB)", l1, r15)
	}
	if l15 > -25 || r1 > -25 {
		t.Errorf("receivers bleed into the other channel (L 1.5 kHz %.1f dB, R 1 kHz %.1f dB)", l15, r1)
	}
	if m.S2dBm == nil || s2 < -60 || s2 > -45 {
		t.Errorf("RX2 S-meter %v, want about -53 dBm (S9+20 carrier)", m.S2dBm)
	}

	// VFO B retunes DDC1 live: 1 kHz below the carrier -> 1 kHz on the right
	_ = s.SetFreq("b", 14_199_000)
	_, r = listenStereo(t, s, 500*time.Millisecond)
	if p := purityDb(r, 1000); p < -3 {
		t.Errorf("VFO B retune not followed by RX2 (R 1 kHz %.1f dB)", p)
	}

	// RX2 muted: right channel silent (RX1 stays left only)
	_ = s.SetRx2DSP([]byte(`{"Mute":true}`))
	_, r = listenStereo(t, s, 400*time.Millisecond)
	if ms := meanSq(r); ms > 1e-6 {
		t.Errorf("RX2 muted but right channel carries %.2e", ms)
	}
	_ = s.SetRx2DSP([]byte(`{"Mute":false}`))

	// off again: back to RX1 on both channels, one DDC
	if err := s.SetRX2(false); err != nil {
		t.Fatal(err)
	}
	l, r = listenStereo(t, s, 500*time.Millisecond)
	if pl, pr := purityDb(l, 1000), purityDb(r, 1000); pl < -3 || pr < -3 {
		t.Errorf("RX2 off again: RX1 not on both channels (L %.1f, R %.1f dB)", pl, pr)
	}
	if n := s.client.ActiveNumRx(); n != 1 {
		t.Errorf("radio still streams %d DDCs", n)
	}

	// regression: with split on, a VFO B change must reach the radio's TX
	// frequency (SetFreq("b") used to return before copying the state)
	_ = s.SetSplit(true)
	_ = s.SetFreq("b", 14_210_000)
	time.Sleep(300 * time.Millisecond)
	if f := s.Simulator().State().Controls.TxFreqHz; f != 14_210_000 {
		t.Errorf("split: radio TX frequency %d, want 14210000", f)
	}
}
