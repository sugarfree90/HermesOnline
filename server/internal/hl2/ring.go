// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"sync"
	"sync/atomic"
)

// IQRing is a bounded single-producer / single-consumer ring of complex
// samples stored as interleaved I,Q float64. When full, Push overwrites the
// oldest samples (drop-oldest) instead of blocking, so the UDP goroutines
// never wait on the DSP side.
//
// The critical sections are a memcpy of one packet's worth of samples, so
// the mutex is uncontended in practice; it keeps the ring exact and
// race-detector clean, which a seqlock-free lock-free variant would not.
type IQRing struct {
	mu      sync.Mutex
	buf     []float64 // 2*capacity
	r, w    int       // float indices into buf
	n       int       // floats stored
	dropped atomic.Uint64
	notify  chan struct{}
}

// NewIQRing returns a ring holding up to capacity complex samples.
func NewIQRing(capacity int) *IQRing {
	if capacity < 1 {
		capacity = 1
	}
	return &IQRing{buf: make([]float64, 2*capacity), notify: make(chan struct{}, 1)}
}

// Capacity returns the ring size in complex samples.
func (q *IQRing) Capacity() int { return len(q.buf) / 2 }

// Len returns the number of complex samples available.
func (q *IQRing) Len() int {
	q.mu.Lock()
	n := q.n / 2
	q.mu.Unlock()
	return n
}

// Dropped returns how many complex samples were discarded by overflow.
func (q *IQRing) Dropped() uint64 { return q.dropped.Load() }

// Notify returns a channel that receives a token after Push; the consumer
// selects on it instead of polling. One token may stand for many pushes.
func (q *IQRing) Notify() <-chan struct{} { return q.notify }

// Push appends interleaved samples (len must be even). Never blocks.
func (q *IQRing) Push(iq []float64) {
	size := len(q.buf)
	if len(iq) > size { // keep only the newest samples that fit
		q.dropped.Add(uint64(len(iq)-size) / 2)
		iq = iq[len(iq)-size:]
	}
	q.mu.Lock()
	if over := q.n + len(iq) - size; over > 0 {
		q.r = (q.r + over) % size
		q.n -= over
		q.dropped.Add(uint64(over) / 2)
	}
	k := copy(q.buf[q.w:], iq)
	if k < len(iq) {
		copy(q.buf, iq[k:])
	}
	q.w = (q.w + len(iq)) % size
	q.n += len(iq)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

// Pop copies up to len(dst)/2 samples into dst and returns how many complex
// samples were copied.
func (q *IQRing) Pop(dst []float64) int {
	q.mu.Lock()
	n := q.popLocked(dst, min(len(dst)&^1, q.n))
	q.mu.Unlock()
	return n / 2
}

// PopExact fills dst completely or copies nothing and returns false.
func (q *IQRing) PopExact(dst []float64) bool {
	want := len(dst) &^ 1
	q.mu.Lock()
	ok := q.n >= want
	if ok {
		q.popLocked(dst, want)
	}
	q.mu.Unlock()
	return ok
}

func (q *IQRing) popLocked(dst []float64, n int) int {
	size := len(q.buf)
	k := copy(dst[:n], q.buf[q.r:])
	if k < n {
		copy(dst[k:n], q.buf)
	}
	q.r = (q.r + n) % size
	q.n -= n
	return n
}

// Reset discards all buffered samples.
func (q *IQRing) Reset() {
	q.mu.Lock()
	q.r, q.w, q.n = 0, 0, 0
	q.mu.Unlock()
}
