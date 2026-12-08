// SPDX-License-Identifier: GPL-2.0-or-later

package rtc

import (
	"encoding/binary"
	"errors"
	"math"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// Binary `spectrum` DataChannel frame (docs/ARCHITECTURE.md §5.3), all
// little-endian:
//
//	0  uint32  magic_seq   0x4853 ("HS") << 16 | uint16 sequence
//	4  float64 center_hz
//	12 uint32  span_hz
//	16 float32 noise_floor_dbm
//	20 float32 min_db      (quantised value 0)
//	24 float32 max_db      (quantised value 255)
//	28 uint16  width
//	30 uint8   flags       bit0 pan, bit1 waterfall, bit2 TX spectrum
//	31 uint8   reserved
//	32 uint8[width] pan (if bit0), then uint8[width] waterfall (if bit1)
const (
	SpectrumMagic      = 0x4853
	SpectrumHeaderSize = 32

	FlagPan = 1 << 0
	FlagWF  = 1 << 1
	FlagTX  = 1 << 2
	FlagIF  = 1 << 3
)

// SpectrumHeader is the decoded 32-byte header.
type SpectrumHeader struct {
	Seq           uint16
	CenterHz      float64
	SpanHz        uint32
	NoiseFloorDbm float32
	MinDb, MaxDb  float32
	Width         uint16
	Flags         uint8
}

// PackSpectrum appends the wire frame for f to dst[:0].
func PackSpectrum(dst []byte, f *dsp.SpectrumFrame, withPan, withWF bool) []byte {
	w := len(f.Pan)
	if withWF && len(f.Wf) != w {
		withWF = false
	}
	flags := uint8(0)
	n := SpectrumHeaderSize
	if withPan {
		flags |= FlagPan
		n += w
	}
	if withWF {
		flags |= FlagWF
		n += w
	}
	if f.TX {
		flags |= FlagTX
	}
	if f.IF {
		flags |= FlagIF
	}
	if cap(dst) < n {
		dst = make([]byte, n)
	}
	b := dst[:n]
	le := binary.LittleEndian
	le.PutUint32(b[0:], SpectrumMagic<<16|uint32(f.Seq))
	le.PutUint64(b[4:], math.Float64bits(f.CenterHz))
	le.PutUint32(b[12:], uint32(math.Round(f.SpanHz)))
	le.PutUint32(b[16:], math.Float32bits(f.NoiseFloorDbm))
	le.PutUint32(b[20:], math.Float32bits(f.MinDb))
	le.PutUint32(b[24:], math.Float32bits(f.MaxDb))
	le.PutUint16(b[28:], uint16(w))
	b[30] = flags
	b[31] = 0
	off := SpectrumHeaderSize
	if withPan {
		off += copy(b[off:], f.Pan)
	}
	if withWF {
		copy(b[off:], f.Wf)
	}
	return b
}

// ParseSpectrum decodes a frame; pan / wf are nil when absent.
func ParseSpectrum(b []byte) (h SpectrumHeader, pan, wf []byte, err error) {
	if len(b) < SpectrumHeaderSize {
		return h, nil, nil, errors.New("spectrum: short frame")
	}
	le := binary.LittleEndian
	ms := le.Uint32(b[0:])
	if ms>>16 != SpectrumMagic {
		return h, nil, nil, errors.New("spectrum: bad magic")
	}
	h = SpectrumHeader{
		Seq:           uint16(ms),
		CenterHz:      math.Float64frombits(le.Uint64(b[4:])),
		SpanHz:        le.Uint32(b[12:]),
		NoiseFloorDbm: math.Float32frombits(le.Uint32(b[16:])),
		MinDb:         math.Float32frombits(le.Uint32(b[20:])),
		MaxDb:         math.Float32frombits(le.Uint32(b[24:])),
		Width:         le.Uint16(b[28:]),
		Flags:         b[30],
	}
	off, w := SpectrumHeaderSize, int(h.Width)
	if h.Flags&FlagPan != 0 {
		if len(b) < off+w {
			return h, nil, nil, errors.New("spectrum: truncated pan")
		}
		pan = b[off : off+w]
		off += w
	}
	if h.Flags&FlagWF != 0 {
		if len(b) < off+w {
			return h, nil, nil, errors.New("spectrum: truncated waterfall")
		}
		wf = b[off : off+w]
	}
	return h, pan, wf, nil
}
