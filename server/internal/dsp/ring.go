// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"math"
	"sync"
	"sync/atomic"
)

// FloatRing is a bounded drop-oldest ring of mono float32 audio samples
// (RX audio out of the DSP thread, mic audio into it). Push never blocks.
type FloatRing struct {
	mu      sync.Mutex
	buf     []float32
	r, n    int
	dropped atomic.Uint64
	notify  chan struct{}
}

// NewFloatRing returns a ring of capacity samples.
func NewFloatRing(capacity int) *FloatRing {
	return &FloatRing{buf: make([]float32, max(capacity, 1)), notify: make(chan struct{}, 1)}
}

// Notify signals after every Push (coalesced).
func (q *FloatRing) Notify() <-chan struct{} { return q.notify }

// Dropped counts samples discarded by overflow.
func (q *FloatRing) Dropped() uint64 { return q.dropped.Load() }

// Len returns buffered samples.
func (q *FloatRing) Len() int { q.mu.Lock(); defer q.mu.Unlock(); return q.n }

// Push appends samples, discarding the oldest on overflow.
func (q *FloatRing) Push(x []float32) {
	size := len(q.buf)
	if len(x) > size {
		q.dropped.Add(uint64(len(x) - size))
		x = x[len(x)-size:]
	}
	q.mu.Lock()
	if over := q.n + len(x) - size; over > 0 {
		q.r = (q.r + over) % size
		q.n -= over
		q.dropped.Add(uint64(over))
	}
	w := (q.r + q.n) % size
	k := copy(q.buf[w:], x)
	copy(q.buf, x[k:])
	q.n += len(x)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// PopExact fills dst or copies nothing.
func (q *FloatRing) PopExact(dst []float32) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.n < len(dst) {
		return false
	}
	size := len(q.buf)
	k := copy(dst, q.buf[q.r:min(q.r+len(dst), size)])
	copy(dst[k:], q.buf[:len(dst)-k])
	q.r = (q.r + len(dst)) % size
	q.n -= len(dst)
	return true
}

// Pop copies up to len(dst) samples and returns the count.
func (q *FloatRing) Pop(dst []float32) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := min(len(dst), q.n)
	if n == 0 {
		return 0
	}
	size := len(q.buf)
	k := copy(dst[:n], q.buf[q.r:min(q.r+n, size)])
	copy(dst[k:n], q.buf[:n-k])
	q.r = (q.r + n) % size
	q.n -= n
	return n
}

// Reset discards everything.
func (q *FloatRing) Reset() { q.mu.Lock(); q.r, q.n = 0, 0; q.mu.Unlock() }

// noiseGate is a simple downward gate on the mic signal before TXA: open
// above the threshold, held for holdS, then released over releaseS.
type noiseGate struct {
	rate          float64
	env, gain     float64
	holdLeft      int
	atk, rel, det float64
}

func newNoiseGate(rate float64) *noiseGate {
	g := &noiseGate{rate: rate, gain: 1}
	g.atk = 1 - math.Exp(-1/(0.001*rate)) // 1 ms opening
	g.rel = 1 - math.Exp(-1/(0.100*rate)) // 100 ms closing
	g.det = 1 - math.Exp(-1/(0.005*rate)) // 5 ms envelope
	return g
}

// process gates x in place (I channel of an interleaved block).
func (g *noiseGate) process(iq []float64, thresholdDb float64) {
	th := math.Pow(10, thresholdDb/20)
	hold := int(0.15 * g.rate)
	for i := 0; i < len(iq); i += 2 {
		a := math.Abs(iq[i])
		g.env += g.det * (a - g.env)
		target := 0.0
		if g.env >= th {
			g.holdLeft = hold
			target = 1
		} else if g.holdLeft > 0 {
			g.holdLeft--
			target = 1
		}
		if target > g.gain {
			g.gain += g.atk * (target - g.gain)
		} else {
			g.gain += g.rel * (target - g.gain)
		}
		iq[i] *= g.gain
	}
}
