// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"encoding/binary"
	"errors"
	"time"
)

// HL2 I2C bus 2 (IO board / Pico at 0x1D) over the C&C channel.
//
// A request replaces one carousel word in an EP2 packet: C0 = RQST (bit 7)
// | 0x3D << 1 | MOX, C1..C4 = cmd << 24 | (addr | 0x80) << 16 | reg << 8 |
// value with cmd 6 = write, 7 = read (bit 23 = stop). The gateware answers
// in an EP6 status slot with bit 7 set: address 0x3D carries the result
// (read: four bytes, register reg in C4 .. reg+3 in C1; write: the echoed
// command), address 0x3F means the I2C engine was busy and the request must
// be sent again (control.v RESP_ACK). Only one transaction is in flight;
// responses carry no transaction id, so after a timeout new requests wait
// out a quarantine before a late answer could be mistaken for theirs.
const (
	RegI2C2     = 0x3D // C&C address of I2C bus 2 requests / responses
	RegI2CBusy  = 0x3F // response address: subsystem busy, resend
	i2cCmdWrite = 6
	i2cCmdRead  = 7
)

var (
	ErrI2CTimeout = errors.New("hl2: I2C request timed out")
	ErrI2CStopped = errors.New("hl2: stream not running")
)

// I2CTimeout bounds one transaction (request + answer).
const I2CTimeout = 500 * time.Millisecond

type i2cReq struct {
	cmd    uint32
	sent   bool
	sentAt time.Time
	done   chan uint32
}

// I2CCommand encodes a bus-2 request word.
func I2CCommand(read bool, addr, reg, value byte) uint32 {
	op := uint32(i2cCmdWrite)
	if read {
		op = i2cCmdRead
		value = 0
	}
	return op<<24 | uint32(addr&0x7F|0x80)<<16 | uint32(reg)<<8 | uint32(value)
}

// I2CRead reads four consecutive registers of a bus-2 device; register reg
// is the low byte of the result.
func (c *Client) I2CRead(ctx context.Context, addr, reg byte) (uint32, error) {
	return c.i2cExchange(ctx, I2CCommand(true, addr, reg, 0))
}

// I2CWrite writes one register of a bus-2 device.
func (c *Client) I2CWrite(ctx context.Context, addr, reg, value byte) error {
	_, err := c.i2cExchange(ctx, I2CCommand(false, addr, reg, value))
	return err
}

func (c *Client) i2cExchange(ctx context.Context, cmd uint32) (uint32, error) {
	select { // one transaction at a time
	case c.i2cSem <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	defer func() { <-c.i2cSem }()
	if State(c.state.Load()) != StateRunning {
		return 0, ErrI2CStopped
	}
	r := &i2cReq{cmd: cmd, done: make(chan uint32, 1)}
	c.i2cMu.Lock()
	if wait := time.Until(c.i2cQuiet); wait > 0 {
		c.i2cMu.Unlock()
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		c.i2cMu.Lock()
	}
	c.i2cPend = r
	c.i2cMu.Unlock()
	t := time.NewTimer(I2CTimeout)
	defer t.Stop()
	select {
	case v := <-r.done:
		return v, nil
	case <-t.C:
	case <-ctx.Done():
	}
	c.i2cMu.Lock()
	if c.i2cPend == r {
		c.i2cPend = nil
		if r.sent {
			c.i2cQuiet = time.Now().Add(I2CTimeout)
		}
	}
	c.i2cMu.Unlock()
	c.i2cTimeouts.Add(1)
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return 0, ErrI2CTimeout
}

// i2cTake returns the C&C word of a pending request due on the wire
// (txLoop / priming, under txMu). Requests go out at most every 10 ms.
func (c *Client) i2cTake(mox bool) (CC, bool) {
	c.i2cMu.Lock()
	defer c.i2cMu.Unlock()
	r := c.i2cPend
	if r == nil || r.sent || time.Since(c.i2cLastSend) < 10*time.Millisecond {
		return CC{}, false
	}
	var cc CC
	cc[0] = 0x80 | RegI2C2<<1
	if mox {
		cc[0] |= 1
	}
	binary.BigEndian.PutUint32(cc[1:5], r.cmd)
	r.sent, r.sentAt = true, time.Now()
	c.i2cLastSend = r.sentAt
	return cc, true
}

// i2cAccept handles a command response from EP6 (rxLoop; never blocks).
func (c *Client) i2cAccept(cc CC) {
	if cc[0]&0x80 == 0 {
		return
	}
	addr := (cc[0] >> 1) & 0x3F
	data := binary.BigEndian.Uint32(cc[1:5])
	c.i2cMu.Lock()
	defer c.i2cMu.Unlock()
	r := c.i2cPend
	if r == nil || !r.sent {
		return
	}
	switch {
	case addr == RegI2CBusy && data == r.cmd:
		r.sent = false // resend
		c.i2cBusy.Add(1)
	case addr == RegI2C2 && (r.cmd>>24 == i2cCmdRead || data == r.cmd):
		c.i2cPend = nil
		r.done <- data
	}
}
