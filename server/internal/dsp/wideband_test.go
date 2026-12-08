// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"math"
	"testing"
)

func TestWidebandAnalyzerCalibration(t *testing.T) {
	const n, fs = 2048, 76.8e6
	a := NewWidebandAnalyzer(n, 4)
	out := make([]float32, a.Bins())
	blk := make([]float32, n)
	// 7.1 MHz at -20 dBFS (amplitude 0.1) and 14.2 MHz at -40 dBFS
	ph := 0.0
	var ok bool
	for b := 0; b < 4; b++ {
		for i := range blk {
			ti := float64(b*n+i) / fs
			blk[i] = float32(0.1*math.Cos(2*math.Pi*7.1e6*ti) + 0.01*math.Cos(2*math.Pi*14.2e6*ti+ph))
		}
		ok = a.Add(blk, out)
		if b < 3 && ok {
			t.Fatal("frame before 4 blocks")
		}
	}
	if !ok {
		t.Fatal("no frame after 4 blocks")
	}
	peak := func(f float64) (int, float32) {
		c := int(math.Round(f / (fs / n)))
		bi, bv := c, float32(-999)
		for k := c - 2; k <= c+2; k++ {
			if out[k] > bv {
				bi, bv = k, out[k]
			}
		}
		return bi, bv
	}
	b1, v1 := peak(7.1e6)
	b2, v2 := peak(14.2e6)
	t.Logf("7.1 MHz bin %d %.1f dBFS, 14.2 MHz bin %d %.1f dBFS, 30 MHz %.1f dBFS", b1, v1, b2, v2, out[800])
	// Hann scalloping loses at most 1.42 dB between bins
	if v1 > -19.5 || v1 < -21.6 || v2 > -39.5 || v2 < -41.6 {
		t.Fatalf("levels %.2f / %.2f dBFS, want -20 / -40", v1, v2)
	}
	if out[800] > -100 {
		t.Fatalf("empty bin at %.1f dBFS", out[800])
	}
}
