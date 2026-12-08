// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import "encoding/binary"

// EP4 wideband bandscope (usopenhpsdr1.v WIDE1..WIDE4): raw 12-bit ADC
// samples at 76.8 MHz, 512 per packet as little-endian int16 left-justified
// by 4 bits. Four packets with sequence numbers 4n..4n+3 hold one contiguous
// block of 2048 samples (the gateware rounds the sequence down to a multiple
// of four whenever the bandscope FIFO runs dry). One EP4 packet follows
// every nrx << rate_code EP6 packets.
const (
	WidebandRate    = 76_800_000
	WidebandBlock   = 2048
	widebandPerPkt  = 512
	WidebandQueue   = 4 // complete blocks buffered for the consumer
	widebandPayload = 8 // EP4 sample data starts after the 8-byte header
)

// SetWideband turns the EP4 bandscope on or off (the stream restarts: the
// request is a flag of the start command).
func (c *Client) SetWideband(on bool) {
	if c.wideband.Swap(on) != on {
		c.requestRestart()
	}
}

// WidebandEnabled reports whether EP4 data is requested.
func (c *Client) WidebandEnabled() bool { return c.wideband.Load() }

// Wideband delivers complete 2048-sample blocks (full scale = 1). Return
// each block with ReleaseWideband when done.
func (c *Client) Wideband() <-chan []float32 { return c.wbOut }

// ReleaseWideband hands a block back for reuse.
func (c *Client) ReleaseWideband(b []float32) {
	if len(b) != WidebandBlock {
		return
	}
	select {
	case c.wbFree <- b:
	default:
	}
}

// DecodeWideband converts one EP4 payload (1024 bytes) to 512 samples.
func DecodeWideband(dst []float32, payload []byte) {
	for i := 0; i < widebandPerPkt && 2*i+1 < len(payload); i++ {
		v := int16(binary.LittleEndian.Uint16(payload[2*i:]))
		dst[i] = float32(v>>4) / 2048
	}
}

// wbAccept assembles EP4 packets into blocks (rxLoop; never blocks).
func (c *Client) wbAccept(pkt []byte) {
	if !c.wideband.Load() {
		return
	}
	seq := binary.BigEndian.Uint32(pkt[4:8])
	idx := int(seq & 3)
	if idx == 0 {
		if c.wbBuf == nil {
			select {
			case c.wbBuf = <-c.wbFree:
			default:
				c.wbDrops.Add(1) // consumer holds every buffer
				return
			}
		}
		c.wbN, c.wbSeq = 0, seq
	} else if c.wbBuf == nil || c.wbN != idx*widebandPerPkt || seq != c.wbSeq+uint32(idx) {
		if c.wbN > 0 {
			c.wbDrops.Add(1)
		}
		c.wbN = -1 // wait for the next block start
		return
	}
	DecodeWideband(c.wbBuf[c.wbN:c.wbN+widebandPerPkt], pkt[widebandPayload:])
	c.wbN += widebandPerPkt
	if c.wbN == WidebandBlock {
		select {
		case c.wbOut <- c.wbBuf:
			c.wbBlocks.Add(1)
			c.wbBuf = nil
		default:
			c.wbDrops.Add(1) // keep the buffer, overwrite with the next block
		}
		c.wbN = -1
	}
}
