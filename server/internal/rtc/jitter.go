// SPDX-License-Identifier: GPL-2.0-or-later

package rtc

import (
	"math"
	"sync"
	"time"
)

// JitterBuffer reorders incoming Opus packets by RTP sequence number and
// releases one per 20 ms playout tick after an adaptive pre-fill of
// MinDelay..MaxDelay (60..120 ms by default). The target follows the
// RFC 3550 interarrival jitter estimate: target = 2*J + 40 ms.
type JitterBuffer struct {
	mu sync.Mutex

	MinDelay, MaxDelay time.Duration
	FrameDur           time.Duration
	ClockRate          float64

	pkts     map[uint16][]byte
	next     uint16
	started  bool // first packet seen
	playing  bool // pre-fill reached
	jitter   float64
	lastArr  time.Time
	lastTS   uint32
	haveLast bool
	missing  int

	// Stats
	Lost, Late, Dropped, Underruns uint64
}

// NewJitterBuffer returns a buffer for 48 kHz / 20 ms Opus.
func NewJitterBuffer() *JitterBuffer {
	return &JitterBuffer{MinDelay: 60 * time.Millisecond, MaxDelay: 120 * time.Millisecond,
		FrameDur: 20 * time.Millisecond, ClockRate: 48000, pkts: map[uint16][]byte{}}
}

// seqBefore reports a < b in RTP sequence space.
func seqBefore(a, b uint16) bool { return int16(a-b) < 0 }

// Push stores a packet (payload is copied).
func (j *JitterBuffer) Push(seq uint16, ts uint32, payload []byte, arrival time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.haveLast {
		d := arrival.Sub(j.lastArr).Seconds() - float64(int32(ts-j.lastTS))/j.ClockRate
		j.jitter += (math.Abs(d) - j.jitter) / 16
	}
	j.lastArr, j.lastTS, j.haveLast = arrival, ts, true
	if !j.started {
		j.started, j.next = true, seq
	}
	if j.playing && seqBefore(seq, j.next) {
		j.Late++
		return
	}
	if !j.playing && seqBefore(seq, j.next) {
		j.next = seq // reordered before playout started
	}
	if len(j.pkts) >= 64 { // runaway: drop everything older than seq
		for k := range j.pkts {
			if seqBefore(k, seq) {
				delete(j.pkts, k)
				j.Dropped++
			}
		}
		if seqBefore(j.next, seq) {
			j.next = seq
			for k := range j.pkts {
				if seqBefore(k, j.next) {
					j.next = k
				}
			}
		}
	}
	j.pkts[seq] = append([]byte(nil), payload...)
}

// Target returns the current adaptive playout delay.
func (j *JitterBuffer) Target() time.Duration {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.targetLocked()
}

func (j *JitterBuffer) targetLocked() time.Duration {
	t := time.Duration((2*j.jitter + 0.040) * float64(time.Second))
	t = max(j.MinDelay, min(j.MaxDelay, t))
	// whole frames
	return (t + j.FrameDur - 1) / j.FrameDur * j.FrameDur
}

// Buffered returns the queued audio duration.
func (j *JitterBuffer) Buffered() time.Duration {
	j.mu.Lock()
	defer j.mu.Unlock()
	return time.Duration(len(j.pkts)) * j.FrameDur
}

// Pop is called once per playout tick. It returns the next packet (ok),
// or lost=true when that packet is missing and PLC should fill the gap,
// or neither while pre-filling.
func (j *JitterBuffer) Pop() (payload []byte, ok, lost bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	target := int(j.targetLocked() / j.FrameDur)
	if !j.playing {
		if len(j.pkts) < target {
			return nil, false, false
		}
		j.playing = true
	}
	if len(j.pkts) == 0 {
		// Underrun: go back to pre-fill so the next talk spurt is smooth.
		j.Underruns++
		j.playing = false
		j.started = false
		return nil, false, false
	}
	// Clock drift / burst: too much queued -> skip the oldest frame.
	if len(j.pkts) > target+3 {
		if _, ok := j.pkts[j.next]; ok {
			delete(j.pkts, j.next)
			j.Dropped++
		}
		j.next++
	}
	p, have := j.pkts[j.next]
	if have {
		delete(j.pkts, j.next)
		j.next++
		j.missing = 0
		return p, true, false
	}
	j.next++
	j.Lost++
	j.missing++
	return nil, false, true
}

// Reset clears the buffer.
func (j *JitterBuffer) Reset() {
	j.mu.Lock()
	j.pkts = map[uint16][]byte{}
	j.started, j.playing, j.haveLast = false, false, false
	j.mu.Unlock()
}
