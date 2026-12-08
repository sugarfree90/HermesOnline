// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"math"
	"math/rand"
	"strings"
	"testing"
)

// cwAudio keys text as Morse at wpm: a pitchHz tone with 5 ms ramps in white
// noise snrDb below it (noise in a 500 Hz band, like the CW filter).
func cwAudio(text string, wpm int, pitchHz, snrDb float64, rng *rand.Rand) []float32 {
	const rate = 48000
	code := map[string]string{}
	for k, v := range morseText {
		code[v] = k
	}
	dit := int(cwDitSeconds(wpm) * rate)
	var keys []bool
	add := func(on bool, dits int) {
		for i := 0; i < dits*dit; i++ {
			keys = append(keys, on)
		}
	}
	add(false, 10)
	for _, w := range strings.Fields(text) {
		for _, c := range w {
			for _, s := range code[string(c)] {
				if s == '.' {
					add(true, 1)
				} else {
					add(true, 3)
				}
				add(false, 1)
			}
			add(false, 2)
		}
		add(false, 4)
	}
	add(false, 10)
	noise := 0.1 * math.Pow(10, -snrDb/20) * math.Sqrt(rate/500.0) // per-sample sigma for that SNR in 500 Hz
	out := make([]float32, len(keys))
	env, ramp := 0.0, 1/(0.005*rate)
	for i, k := range keys {
		if k {
			env = math.Min(1, env+ramp)
		} else {
			env = math.Max(0, env-ramp)
		}
		out[i] = float32(0.1*env*math.Sin(2*math.Pi*pitchHz*float64(i)/rate) + noise*rng.NormFloat64()/math.Sqrt2)
	}
	return out
}

func TestCWDecoder(t *testing.T) {
	const text = "CQ CQ DE SP5ABC K"
	for _, c := range []struct {
		wpm, start int
		snr        float64
	}{
		{20, 20, 20}, {12, 20, 20}, {30, 20, 15}, {40, 25, 15}, {25, 25, 10},
	} {
		d := NewCWDecoder(48000, c.start)
		a := cwAudio(text, c.wpm, 600, c.snr, rand.New(rand.NewSource(int64(c.wpm))))
		var got strings.Builder
		for i := 0; i < len(a); i += 960 { // 20 ms audio frames
			got.WriteString(d.Feed(a[i:min(len(a), i+960)], 600))
		}
		g := strings.TrimSpace(got.String())
		t.Logf("%d WPM (decoder from %d), SNR %.0f dB: %q, follows %d WPM, SNR %.0f dB", c.wpm, c.start, c.snr, g, d.WPM(), d.SNRDb())
		// the first letter may go while the decoder learns the speed
		if !strings.HasSuffix(g, text[2:]) {
			t.Errorf("%d WPM: decoded %q", c.wpm, g)
		}
		if w := d.WPM(); math.Abs(float64(w-c.wpm)) > float64(c.wpm)/5 {
			t.Errorf("%d WPM: decoder follows %d WPM", c.wpm, w)
		}
	}

	// noise alone decodes nothing
	d := NewCWDecoder(48000, 20)
	rng := rand.New(rand.NewSource(9))
	n := make([]float32, 48000*3)
	for i := range n {
		n[i] = float32(0.01 * rng.NormFloat64())
	}
	if g := strings.TrimSpace(d.Feed(n, 600)); g != "" {
		t.Errorf("noise decoded as %q", g)
	}
}
