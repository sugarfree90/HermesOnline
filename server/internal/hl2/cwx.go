// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"errors"
	"sync"
	"sync/atomic"
)

// CWX: software CW keyed by the FPGA (dsopenhpsdr1.v / radio.v). With the
// register 0x0F latch set and MOX off, each EP2 TX sample carries the key in
// I[0] and a "stay in TX" hold in I[3]; the FPGA pushes those samples into its
// TX FIFO and shapes the carrier itself (~4 ms raised ramps), consuming the
// key stream at exactly 48 kHz. Element timing therefore comes from the sample
// count, not from packet arrival times: VPN jitter only uses up FIFO latency.
const (
	CWXKeyBit  = 0x01 // I[0]: key down
	CWXHoldBit = 0x08 // I[3]: keep the transmitter on between elements
	// CWXRate is the key stream rate (the TX sample rate).
	CWXRate = TxRate
)

// ErrCWXOff is returned when CWX elements are queued while the latch is off
// or the radio is in MOX (CWX and MOX are mutually exclusive in the FPGA).
var ErrCWXOff = errors.New("hl2: CWX is not armed")

// CWElement is a run of N key-stream samples (48 kHz) with the key down or up.
type CWElement struct {
	Down bool
	N    int
}

type cwxState struct {
	mu      sync.Mutex
	q       []CWElement
	latched bool // the 0x0F latch has gone out since arming
	left    atomic.Int64
	keys    [TxSamplesPerPkt]byte
}

// SetCWX arms (on) or disarms the FPGA's CWX input; hangMs keeps TX on after
// the last element. Disarming drops anything still queued.
func (c *Client) SetCWX(on bool, hangMs int) {
	c.update(func(k *Controls) { k.CWX, k.CWHangMs = on, hangMs })
	if !on {
		c.cwx.mu.Lock()
		c.cwx.q, c.cwx.latched = c.cwx.q[:0], false
		c.cwx.left.Store(0)
		c.cwx.mu.Unlock()
	}
}

// CWXQueue appends key elements to the stream.
func (c *Client) CWXQueue(els []CWElement) error {
	k := c.Controls()
	if !k.CWX || k.MOX {
		return ErrCWXOff
	}
	n := 0
	c.cwx.mu.Lock()
	for _, e := range els {
		if e.N > 0 {
			c.cwx.q = append(c.cwx.q, e)
			n += e.N
		}
	}
	c.cwx.left.Add(int64(n))
	c.cwx.mu.Unlock()
	return nil
}

// CWXPending returns the key-stream samples not yet sent.
func (c *Client) CWXPending() int { return int(c.cwx.left.Load()) }

// cwxFill fills one packet of key samples. It reports false while nothing is
// queued or the latch has not gone out yet (the packet then carries normal
// zero IQ). Called from sendEP2 with txMu held.
func (c *Client) cwxFill() (*[TxSamplesPerPkt]byte, bool) {
	x := &c.cwx
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.latched || len(x.q) == 0 {
		return nil, false
	}
	used := 0
	for i := range x.keys {
		if len(x.q) == 0 {
			x.keys[i] = 0 // queue ran dry: key up, hold off -> FPGA hang, then RX
			continue
		}
		e := &x.q[0]
		b := byte(CWXHoldBit)
		if e.Down {
			b |= CWXKeyBit
		}
		x.keys[i] = b
		used++
		if e.N--; e.N == 0 {
			x.q = x.q[1:]
		}
	}
	if len(x.q) == 0 {
		x.q = x.q[:0:0] // release the backing array of a long message
	}
	x.left.Add(int64(-used))
	return &x.keys, true
}

// cwxSent records that a packet carrying register addr went out.
func (c *Client) cwxSent(addr byte, armed bool) {
	if addr == RegCWX && armed {
		c.cwx.mu.Lock()
		c.cwx.latched = true
		c.cwx.mu.Unlock()
	}
}
