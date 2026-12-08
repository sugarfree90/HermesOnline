// SPDX-License-Identifier: GPL-2.0-or-later

// Package hl2 implements the OpenHPSDR Protocol 1 client for the
// Hermes-Lite 2 (discovery, start/stop, EP2/EP6 framing, C&C registers,
// telemetry) and an in-process HL2 simulator used by tests and --sim-check.
//
// Wire format references (read-only): hermes-lite2/gateware/rtl/
// usopenhpsdr1.v, dsopenhpsdr1.v, control.v; quisk/quisk.c.
package hl2

import (
	"encoding/binary"
	"errors"
)

// Packet geometry.
const (
	PacketSize      = 1032 // EP2 / EP6 / EP4 datagram
	SubframeSize    = 512  // 7F 7F 7F C0..C4 + 504 data bytes
	subframeData    = 504
	headerSize      = 8 // EF FE 01 <ep> <seq32 BE>
	subframe0       = 8
	subframe1       = 8 + SubframeSize
	StartStopSize   = 64
	DiscoverySize   = 63
	DiscoveryReply  = 60
	TxSamplesPerSub = 63                  // EP2: 63 x 8 B per subframe
	TxSamplesPerPkt = 2 * TxSamplesPerSub // 126 TX IQ samples @ 48 kHz per EP2
	MaxReceivers    = 4
	// TxRate is the fixed EP2 (TX IQ) sample rate.
	TxRate = 48000
)

// Endpoints carried in byte 3 of a 1032-byte packet.
const (
	EP2 = 0x02 // PC -> HL2: C&C + TX IQ
	EP4 = 0x04 // HL2 -> PC: wideband (bandscope) ADC samples
	EP6 = 0x06 // HL2 -> PC: C&C status + RX IQ + mic
)

// SamplesPerSubframe returns how many RX samples per receiver one EP6
// subframe carries: floor(504 / (6*nrx + 2)).
func SamplesPerSubframe(nrx int) int {
	return subframeData / (6*nrx + 2)
}

// SamplesPerPacket returns RX samples per receiver per EP6 packet.
func SamplesPerPacket(nrx int) int { return 2 * SamplesPerSubframe(nrx) }

// CC is one 5-byte command/control word (C0..C4).
type CC [5]byte

// EP6Frame is a decoded EP6 packet. It is reused across packets: ParseEP6
// never allocates.
type EP6Frame struct {
	Seq uint32
	// CC holds the status words of both subframes, in wire order.
	CC [2]CC
	// N is the number of samples per receiver in IQ (both subframes).
	N int
	// IQ[r] holds receiver r's samples, interleaved I,Q, normalised to
	// [-1, 1). Only IQ[r][:2*N] is valid.
	IQ [MaxReceivers][2 * 2 * 126]float64
	// Mic holds the 16-bit mic/line samples (unused by HL2, kept for
	// completeness), normalised. Only Mic[:N] is valid.
	Mic [2 * 126]float64
}

var (
	ErrShortPacket = errors.New("hl2: packet is not 1032 bytes")
	ErrBadHeader   = errors.New("hl2: bad EF FE 01 header")
	ErrNotEP6      = errors.New("hl2: not an EP6 packet")
	ErrBadSync     = errors.New("hl2: missing 7F 7F 7F subframe sync")
	ErrNumRx       = errors.New("hl2: receiver count out of range")
)

const (
	scale24 = 1.0 / 8388608.0 // 2^23
	scale16 = 1.0 / 32768.0
)

func s24(b []byte) int32 {
	return int32(uint32(b[0])<<24|uint32(b[1])<<16|uint32(b[2])<<8) >> 8
}

// ParseEP6 decodes a 1032-byte EP6 packet carrying nrx receivers into f.
// Both 512-byte subframes are decoded (status words and samples).
func ParseEP6(pkt []byte, nrx int, f *EP6Frame) error {
	if len(pkt) != PacketSize {
		return ErrShortPacket
	}
	if pkt[0] != 0xEF || pkt[1] != 0xFE || pkt[2] != 0x01 {
		return ErrBadHeader
	}
	if pkt[3] != EP6 {
		return ErrNotEP6
	}
	if nrx < 1 || nrx > MaxReceivers {
		return ErrNumRx
	}
	f.Seq = binary.BigEndian.Uint32(pkt[4:8])
	spr := SamplesPerSubframe(nrx)
	stride := 6*nrx + 2
	n := 0
	for s, off := range [2]int{subframe0, subframe1} {
		sub := pkt[off : off+SubframeSize]
		if sub[0] != 0x7F || sub[1] != 0x7F || sub[2] != 0x7F {
			return ErrBadSync
		}
		copy(f.CC[s][:], sub[3:8])
		d := sub[8:]
		for i := 0; i < spr; i++ {
			rec := d[i*stride : i*stride+stride]
			for r := 0; r < nrx; r++ {
				o := r * 6
				f.IQ[r][2*n] = float64(s24(rec[o:])) * scale24
				f.IQ[r][2*n+1] = float64(s24(rec[o+3:])) * scale24
			}
			m := rec[6*nrx:]
			f.Mic[n] = float64(int16(uint16(m[0])<<8|uint16(m[1]))) * scale16
			n++
		}
	}
	f.N = n
	return nil
}

// EP6Seq returns the sequence number of an EP6/EP2 packet without parsing it.
func EP6Seq(pkt []byte) uint32 { return binary.BigEndian.Uint32(pkt[4:8]) }

// IsEP6 reports whether pkt looks like an EP6 data packet.
func IsEP6(pkt []byte) bool {
	return len(pkt) == PacketSize && pkt[0] == 0xEF && pkt[1] == 0xFE && pkt[2] == 0x01 && pkt[3] == EP6
}

// BuildEP2 writes a complete EP2 packet into pkt (len >= 1032): header with
// seq, the two C&C words and 126 TX IQ samples. iq holds 126 interleaved
// I,Q samples in [-1, 1] (nil or short = zeros); scale multiplies them
// (hybrid drive IQ scalar, 0 mutes).
func BuildEP2(pkt []byte, seq uint32, cc0, cc1 CC, iq []float64, scale float64) {
	buildEP2(pkt, seq, cc0, cc1, iq, scale, nil)
}

// BuildEP2Keys builds an EP2 packet whose 126 samples carry only CWX key bits
// (keys[i]: CWXKeyBit | CWXHoldBit) for the FPGA's CW envelope generator.
func BuildEP2Keys(pkt []byte, seq uint32, cc0, cc1 CC, keys *[TxSamplesPerPkt]byte) {
	buildEP2(pkt, seq, cc0, cc1, nil, 0, keys[:])
}

func buildEP2(pkt []byte, seq uint32, cc0, cc1 CC, iq []float64, scale float64, keys []byte) {
	_ = pkt[PacketSize-1]
	pkt[0], pkt[1], pkt[2], pkt[3] = 0xEF, 0xFE, 0x01, EP2
	binary.BigEndian.PutUint32(pkt[4:8], seq)
	idx := 0
	for s, off := range [2]int{subframe0, subframe1} {
		sub := pkt[off : off+SubframeSize]
		sub[0], sub[1], sub[2] = 0x7F, 0x7F, 0x7F
		cc := cc0
		if s == 1 {
			cc = cc1
		}
		copy(sub[3:8], cc[:])
		d := sub[8:]
		for i := 0; i < TxSamplesPerSub; i++ {
			rec := d[i*8 : i*8+8]
			rec[0], rec[1], rec[2], rec[3] = 0, 0, 0, 0 // L/R audio: no codec on HL2
			var vi, vq int16
			if keys != nil {
				vi = int16(keys[idx] & (CWXKeyBit | CWXHoldBit)) // CWX: key bits only, no IQ
			} else if 2*idx+1 < len(iq) && scale != 0 {
				// I[0] and I[3] are the FPGA's CWX key / hold inputs whenever its
				// CWX latch (register 0x0F) is set: never let audio key it.
				vi = toInt16(iq[2*idx]*scale) &^ (CWXKeyBit | CWXHoldBit)
				vq = toInt16(iq[2*idx+1] * scale)
			}
			binary.BigEndian.PutUint16(rec[4:6], uint16(vi))
			binary.BigEndian.PutUint16(rec[6:8], uint16(vq))
			idx++
		}
	}
}

func toInt16(x float64) int16 {
	v := x * 32767.0
	if v > 32767 {
		return 32767
	}
	if v < -32767 {
		return -32767
	}
	if v >= 0 {
		return int16(v + 0.5)
	}
	return int16(v - 0.5)
}

// EP2Frame is a decoded EP2 packet (used by the simulator and tests).
type EP2Frame struct {
	Seq uint32
	CC  [2]CC
	// IQ holds 126 interleaved TX samples normalised to [-1, 1).
	IQ [2 * TxSamplesPerPkt]float64
	// RawI holds the raw I words (the CWX key bits live in I[0] and I[3]).
	RawI [TxSamplesPerPkt]int16
}

// ParseEP2 decodes an EP2 packet.
func ParseEP2(pkt []byte, f *EP2Frame) error {
	if len(pkt) != PacketSize {
		return ErrShortPacket
	}
	if pkt[0] != 0xEF || pkt[1] != 0xFE || pkt[2] != 0x01 || pkt[3] != EP2 {
		return ErrBadHeader
	}
	f.Seq = binary.BigEndian.Uint32(pkt[4:8])
	idx := 0
	for s, off := range [2]int{subframe0, subframe1} {
		sub := pkt[off : off+SubframeSize]
		if sub[0] != 0x7F || sub[1] != 0x7F || sub[2] != 0x7F {
			return ErrBadSync
		}
		copy(f.CC[s][:], sub[3:8])
		d := sub[8:]
		for i := 0; i < TxSamplesPerSub; i++ {
			rec := d[i*8:]
			f.RawI[idx] = int16(binary.BigEndian.Uint16(rec[4:6]))
			f.IQ[2*idx] = float64(f.RawI[idx]) * scale16
			f.IQ[2*idx+1] = float64(int16(binary.BigEndian.Uint16(rec[6:8]))) * scale16
			idx++
		}
	}
	return nil
}

// Start/stop command flags (byte 3 of EF FE 04).
const (
	StartIQ       = 0x01
	StartWideband = 0x02
)

// BuildStartStop writes the 64-byte EF FE 04 <flags> command.
func BuildStartStop(buf []byte, flags byte) []byte {
	b := buf[:StartStopSize]
	clear(b)
	b[0], b[1], b[2], b[3] = 0xEF, 0xFE, 0x04, flags
	return b
}

// BuildDiscovery writes the 63-byte EF FE 02 discovery request.
func BuildDiscovery(buf []byte) []byte {
	b := buf[:DiscoverySize]
	clear(b)
	b[0], b[1], b[2] = 0xEF, 0xFE, 0x02
	return b
}
