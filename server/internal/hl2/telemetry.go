// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import "math"

// Calibration converts the HL2 power-bridge ADC counts to watts:
// V = (raw - ADCOffset) / 4095 * RefVoltage, W = V^2 / BridgeVolt.
type Calibration struct {
	BridgeVolt float64 // default 1.5
	RefVoltage float64 // default 3.3
	ADCOffset  float64 // default 6
	// SWRMinFwdW: below this forward power SWR is reported as 1.0.
	SWRMinFwdW float64 // default 2 W
	// EMAAlpha smooths forward/reflected power before computing SWR:
	// ema = alpha*ema + (1-alpha)*sample.
	EMAAlpha float64 // default 0.90
}

// DefaultCalibration is the stock HL2 bridge calibration.
func DefaultCalibration() Calibration {
	return Calibration{BridgeVolt: 1.5, RefVoltage: 3.3, ADCOffset: 6, SWRMinFwdW: 0.25, EMAAlpha: 0.90}
}

// Watts converts a 12-bit bridge reading to watts.
func (c Calibration) Watts(raw uint16) float64 {
	v := (float64(raw) - c.ADCOffset) / 4095.0 * c.RefVoltage
	if v <= 0 {
		return 0
	}
	return v * v / c.BridgeVolt
}

// RawForWatts is the inverse of Watts (used by the simulator).
func (c Calibration) RawForWatts(w float64) uint16 {
	if w <= 0 {
		return uint16(c.ADCOffset)
	}
	raw := math.Sqrt(w*c.BridgeVolt)/c.RefVoltage*4095.0 + c.ADCOffset
	return uint16(min(math.Round(raw), 4095))
}

// TempC converts the MCP9700 reading (addr 1) to degrees Celsius.
func TempC(raw uint16) float64 { return ((3.26 * float64(raw) / 4096.0) - 0.5) * 100.0 }

// RawForTempC is the inverse of TempC.
func RawForTempC(c float64) uint16 {
	raw := (c/100.0 + 0.5) * 4096.0 / 3.26
	return uint16(min(max(math.Round(raw), 0), 4095))
}

// PACurrentA converts the bias-current reading (addr 2) to amperes.
func PACurrentA(raw uint16) float64 { return ((3.26 * float64(raw) / 4096.0) / 50.0 / 0.04) * 1.27 }

// RawForPACurrentA is the inverse of PACurrentA.
func RawForPACurrentA(a float64) uint16 {
	raw := a / 1.27 * 0.04 * 50.0 * 4096.0 / 3.26
	return uint16(min(max(math.Round(raw), 0), 4095))
}

// SWRFromPower returns (1+G)/(1-G) with G = sqrt(rev/fwd), clamped to 9.99.
func SWRFromPower(fwd, rev float64) float64 {
	if fwd <= 0 {
		return 1
	}
	g := math.Sqrt(max(rev, 0) / fwd)
	if g >= 0.999 {
		return 9.99
	}
	return min((1+g)/(1-g), 9.99)
}

// Telemetry is a snapshot of everything the HL2 reports in EP6 C&C.
type Telemetry struct {
	PTT     bool // hardware PTT / CW (C0[0])
	CWKey   bool // external CW key (C0[2])
	ADCClip bool // addr 0, C1[0]
	TxAllow bool // addr 0, C1[1] (false = tx_inhibit asserted)
	// TX FIFO: C3[6:0] in units of 32 samples @ 48 kHz (0.667 ms);
	// C3[7] flags a TX FIFO recovery (underrun/overrun) event.
	TxFifoMs       float64
	TxFifoRecovery bool
	FirmwareMajor  byte // addr 0, C4

	TempRaw, FwdRaw, RevRaw, BiasRaw uint16
	TempC                            float64
	PACurrentA                       float64
	FwdW, RevW                       float64 // instantaneous
	FwdWAvg, RevWAvg                 float64 // EMA smoothed
	SWR                              float64 // from the smoothed powers

	// Count of status words decoded per address (0..3), for diagnostics.
	Updates [4]uint64
}

// TelemetryDecoder accumulates EP6 status words. Not safe for concurrent
// use; the client's RX goroutine owns it.
type TelemetryDecoder struct {
	Cal Calibration
	T   Telemetry
}

// NewTelemetryDecoder returns a decoder with the given calibration.
func NewTelemetryDecoder(cal Calibration) *TelemetryDecoder {
	return &TelemetryDecoder{Cal: cal, T: Telemetry{SWR: 1, TxAllow: true}}
}

// Apply decodes one status word. Command responses (C0[7] set) carry no
// telemetry and are ignored apart from PTT.
func (d *TelemetryDecoder) Apply(cc CC) {
	t := &d.T
	t.PTT = cc[0]&0x01 != 0
	t.CWKey = cc[0]&0x04 != 0
	if cc[0]&0x80 != 0 {
		return
	}
	addr := (cc[0] >> 3) & 0x03
	t.Updates[addr]++
	switch addr {
	case 0:
		t.ADCClip = cc[1]&0x01 != 0
		t.TxAllow = cc[1]&0x02 != 0
		t.TxFifoRecovery = cc[3]&0x80 != 0
		t.TxFifoMs = float64(cc[3]&0x7F) * (32.0 / 48.0)
		t.FirmwareMajor = cc[4]
	case 1:
		t.TempRaw = uint16(cc[1]&0x0F)<<8 | uint16(cc[2])
		t.FwdRaw = uint16(cc[3]&0x0F)<<8 | uint16(cc[4])
		t.TempC = TempC(t.TempRaw)
		t.FwdW = d.Cal.Watts(t.FwdRaw)
		t.FwdWAvg = d.ema(t.FwdWAvg, t.FwdW)
		d.updateSWR()
	case 2:
		t.RevRaw = uint16(cc[1]&0x0F)<<8 | uint16(cc[2])
		t.BiasRaw = uint16(cc[3]&0x0F)<<8 | uint16(cc[4])
		t.PACurrentA = PACurrentA(t.BiasRaw)
		t.RevW = d.Cal.Watts(t.RevRaw)
		t.RevWAvg = d.ema(t.RevWAvg, t.RevW)
		d.updateSWR()
	}
}

func (d *TelemetryDecoder) ema(prev, x float64) float64 {
	a := d.Cal.EMAAlpha
	return a*prev + (1-a)*x
}

func (d *TelemetryDecoder) updateSWR() {
	t := &d.T
	if t.FwdWAvg < d.Cal.SWRMinFwdW {
		t.SWR = 1
		return
	}
	t.SWR = SWRFromPower(t.FwdWAvg, t.RevWAvg)
}

// StatusCC builds the EP6 status word the HL2 gateware (control.v) sends
// for addr 0..2 (simulator side).
func StatusCC(addr byte, t *Telemetry) CC {
	var cc CC
	cc[0] = (addr & 3) << 3
	if t.PTT {
		cc[0] |= 0x01
	}
	if t.CWKey {
		cc[0] |= 0x04
	}
	switch addr & 3 {
	case 0:
		cc[1] = 0x1C // 6'b000111 << 2, as in control.v
		if t.TxAllow {
			cc[1] |= 0x02
		}
		if t.ADCClip {
			cc[1] |= 0x01
		}
		fifo := byte(min(max(math.Round(t.TxFifoMs*48.0/32.0), 0), 127))
		cc[3] = fifo
		if t.TxFifoRecovery {
			cc[3] |= 0x80
		}
		cc[4] = t.FirmwareMajor
	case 1:
		cc[1], cc[2] = byte(t.TempRaw>>8)&0x0F, byte(t.TempRaw)
		cc[3], cc[4] = byte(t.FwdRaw>>8)&0x0F, byte(t.FwdRaw)
	case 2:
		cc[1], cc[2] = byte(t.RevRaw>>8)&0x0F, byte(t.RevRaw)
		cc[3], cc[4] = byte(t.BiasRaw>>8)&0x0F, byte(t.BiasRaw)
	}
	return cc
}
