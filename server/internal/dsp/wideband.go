// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"math"
	"math/bits"
)

// WidebandAnalyzer turns blocks of raw ADC samples (HL2 EP4: 2048 real
// samples at 76.8 MHz) into an averaged power spectrum 0 .. fs/2. Pure Go:
// it runs on the station's wideband goroutine, not the WDSP thread.
type WidebandAnalyzer struct {
	n      int
	avg    int
	win    []float64
	cosT   []float64
	sinT   []float64
	re, im []float64
	acc    []float64
	k      int
	norm   float64
}

// NewWidebandAnalyzer prepares an n-point (power of two) analyzer that
// averages avg blocks per output.
func NewWidebandAnalyzer(n, avg int) *WidebandAnalyzer {
	if n < 16 || n&(n-1) != 0 {
		panic("dsp: wideband FFT size must be a power of two")
	}
	a := &WidebandAnalyzer{n: n, avg: max(avg, 1), win: make([]float64, n), cosT: make([]float64, n/2), sinT: make([]float64, n/2),
		re: make([]float64, n), im: make([]float64, n), acc: make([]float64, n/2)}
	sum := 0.0
	for i := range a.win {
		a.win[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n))
		sum += a.win[i]
	}
	for i := range a.cosT {
		a.sinT[i], a.cosT[i] = math.Sincos(-2 * math.Pi * float64(i) / float64(n))
	}
	// a full-scale sine (amplitude 1) reads 0 dB
	a.norm = 1 / (sum / 2 * sum / 2)
	return a
}

// Bins is the number of output bins (n/2, DC .. just below fs/2).
func (a *WidebandAnalyzer) Bins() int { return a.n / 2 }

// Add accumulates one block. When avg blocks are in, it writes the average
// level per bin in dB relative to a full-scale sine into dst (len >= Bins)
// and returns true.
func (a *WidebandAnalyzer) Add(block []float32, dst []float32) bool {
	if len(block) < a.n {
		return false
	}
	mean := 0.0
	for i := 0; i < a.n; i++ {
		mean += float64(block[i])
	}
	mean /= float64(a.n)
	for i := 0; i < a.n; i++ {
		a.re[i], a.im[i] = (float64(block[i])-mean)*a.win[i], 0
	}
	a.fft()
	for i := range a.acc {
		a.acc[i] += a.re[i]*a.re[i] + a.im[i]*a.im[i]
	}
	a.k++
	if a.k < a.avg {
		return false
	}
	for i := range a.acc {
		p := a.acc[i] / float64(a.k) * a.norm
		dst[i] = float32(10 * math.Log10(p+1e-30))
		a.acc[i] = 0
	}
	a.k = 0
	return true
}

// fft is an in-place iterative radix-2 FFT of re/im.
func (a *WidebandAnalyzer) fft() {
	n := a.n
	shift := 64 - bits.Len(uint(n-1))
	for i := 0; i < n; i++ {
		j := int(bits.Reverse64(uint64(i)) >> shift)
		if j > i {
			a.re[i], a.re[j] = a.re[j], a.re[i]
			a.im[i], a.im[j] = a.im[j], a.im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half, step := size/2, n/size
		for start := 0; start < n; start += size {
			for k := 0; k < half; k++ {
				c, s := a.cosT[k*step], a.sinT[k*step]
				i, j := start+k, start+k+half
				tr := a.re[j]*c - a.im[j]*s
				ti := a.re[j]*s + a.im[j]*c
				a.re[j], a.im[j] = a.re[i]-tr, a.im[i]-ti
				a.re[i], a.im[i] = a.re[i]+tr, a.im[i]+ti
			}
		}
	}
}
