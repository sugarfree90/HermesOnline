// SPDX-License-Identifier: GPL-2.0-or-later

package opus

import (
	"math"
	"testing"
)

func TestRoundTripTone(t *testing.T) {
	t.Logf("libopus %s", Version())
	enc, err := NewEncoder(48000, 1, AppAudio)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	if err := enc.SetBitrate(48000); err != nil {
		t.Fatal(err)
	}
	if err := enc.SetDTX(false); err != nil {
		t.Fatal(err)
	}
	dec, err := NewDecoder(48000, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()

	pcm := make([]float32, 960)
	out := make([]float32, 960)
	pkt := make([]byte, MaxPacket)
	ph := 0.0
	var sig, errp float64
	for f := 0; f < 50; f++ {
		for i := range pcm {
			pcm[i] = float32(0.5 * math.Sin(ph))
			ph += 2 * math.Pi * 1000 / 48000
		}
		n, err := enc.Encode(pcm, pkt)
		if err != nil {
			t.Fatal(err)
		}
		m, err := dec.Decode(pkt[:n], out, false)
		if err != nil || m != 960 {
			t.Fatalf("decode %d %v", m, err)
		}
		if f > 10 { // skip codec warm-up; measure tone energy at 1 kHz
			var re, im float64
			for i, v := range out {
				a := 2 * math.Pi * 1000 * float64(f*960+i) / 48000
				re += float64(v) * math.Cos(a)
				im += float64(v) * math.Sin(a)
			}
			amp := 2 * math.Hypot(re, im) / 960
			sig += amp
			errp += math.Abs(amp - 0.5)
		}
	}
	avg := sig / 39
	t.Logf("decoded 1 kHz amplitude %.3f (want 0.5)", avg)
	if math.Abs(avg-0.5) > 0.05 {
		t.Fatalf("tone amplitude %.3f after Opus round trip", avg)
	}
	// Packet loss concealment produces a full frame.
	if m, err := dec.Decode(nil, out, false); err != nil || m != 960 {
		t.Fatalf("PLC: %d %v", m, err)
	}
}
