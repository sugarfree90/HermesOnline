// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"encoding/binary"
	"fmt"
	"math"
)

// C&C register addresses (C0 >> 1) used by HermesOnline.
const (
	RegConfig    = 0x00 // rate, OC/N2ADR filters, receiver count, duplex
	RegTxFreq    = 0x01
	RegRx0Freq   = 0x02 // RX0..RX3 = 0x02..0x05
	RegDrive     = 0x09 // TX drive level, PA enable
	RegLNA       = 0x0A // RX LNA gain (HL2 linear mode); C2[6] = PureSignal enable
	RegTxLNA     = 0x0E // AD9866 PGA gain used while transmitting (C3: en_tx_gain, linear, gain)
	RegTxBuffer  = 0x17 // ptt_hang_time, tx_buffer_latency
	RegCWX       = 0x0F // C1[0] = CWX enable: I[0] / I[3] of TX samples key the FPGA CW generator
	RegCWHang    = 0x10 // CW hang time ms: C1 = hang[9:2], C2[1:0] = hang[1:0]
	maxRegisters = 0x40
)

// SampleRateCode maps an RX sample rate to C1[1:0] of register 0x00.
func SampleRateCode(rate int) (byte, error) {
	switch rate {
	case 48000:
		return 0, nil
	case 96000:
		return 1, nil
	case 192000:
		return 2, nil
	case 384000:
		return 3, nil
	}
	return 0, fmt.Errorf("hl2: unsupported sample rate %d", rate)
}

// SampleRateFromCode is the inverse of SampleRateCode.
func SampleRateFromCode(code byte) int { return 48000 << (code & 3) }

// --- Hybrid TX drive -------------------------------------------------------

// stepGain[n] is the AD9866 TX PGA amplitude gain for drive code n:
// 10^(-(15-n)*0.5/20), i.e. 0 dB at 15 and -7.5 dB at 0. Code 0 is NOT silence.
var stepGain = func() (g [16]float64) {
	for n := range g {
		g[n] = math.Pow(10, -float64(15-n)*0.5/20)
	}
	return
}()

// StepGain returns the amplitude gain of hardware drive code n (0..15).
func StepGain(n int) float64 { return stepGain[n&15] }

// ComputeDrive splits a requested output power fraction (0..1) into the
// AD9866 drive code (0..15, 0.5 dB steps, register 0x09 C1[7:4]) and a TX IQ
// amplitude scalar in [0, 1]. It picks the lowest hardware step whose gain
// covers sqrt(power) and makes up the rest in the IQ scalar, so the overall
// amplitude is exactly sqrt(power). power <= 0 gives iqScale 0: the only way
// to silence the HL2 transmitter, because drive code 0 still radiates.
func ComputeDrive(power float64) (level int, iqScale float64) {
	if !(power > 0) { // also catches NaN
		return 0, 0
	}
	if power > 1 {
		power = 1
	}
	amp := math.Sqrt(power)
	const eps = 1e-9
	level = 15
	for n := 0; n < 16; n++ {
		if stepGain[n]+eps >= amp {
			level = n
			break
		}
	}
	iqScale = amp / stepGain[level]
	if iqScale > 1 {
		iqScale = 1
	}
	return level, iqScale
}

// --- LNA -----------------------------------------------------------------

const (
	MinLNAGainDB = -12
	MaxLNAGainDB = 48
)

// LNAByte encodes an LNA gain for register 0x0A C4 in HL2 linear mode:
// 0x40 | (gain + 12), gain clamped to -12..+48 dB.
func LNAByte(gainDB int) byte {
	g := min(max(gainDB, MinLNAGainDB), MaxLNAGainDB)
	return 0x40 | byte(g+12)
}

// LNAGainFromByte decodes register 0x0A C4 (linear mode).
func LNAGainFromByte(b byte) int { return int(b&0x3F) - 12 }

// --- N2ADR filter board ----------------------------------------------------

// N2ADRMask returns the 7-bit open-collector mask for the N2ADR filter board
// for a frequency (register 0x00 C2[7:1]). Bit 6 (pin 7) switches in the
// 3 MHz HPF from 80 m up; hpf=false leaves it out.
func N2ADRMask(hz uint32, hpf bool) byte {
	var m byte
	switch {
	case hz < 1_800_000:
		m = 0x00
	case hz < 3_500_000:
		m = 0x01 // 160 m
	case hz < 5_300_000:
		m = 0x42 // 80 m
	case hz < 10_100_000:
		m = 0x44 // 60 / 40 m
	case hz < 18_068_000:
		m = 0x48 // 30 / 20 m
	case hz < 24_890_000:
		m = 0x50 // 17 / 15 m
	case hz <= 29_700_000:
		m = 0x60 // 12 / 10 m
	default:
		m = 0x00 // 6 m and up: no LPF on the N2ADR board
	}
	if !hpf {
		m &^= 0x40
	}
	return m
}

// --- Control state and C&C carousel ---------------------------------------

// BandOC defines the 7-bit Open-Collector pin mask (J16 pins 1..7 -> bits 0..6)
// and optional per-band PA inhibit for one amateur band, matching Thetis's
// Open Collector / N2ADR filter-board matrix.
type BandOC struct {
	Rx        byte `json:"rx"`
	Tx        byte `json:"tx"`
	Tune      byte `json:"tune,omitempty"`
	DisablePA bool `json:"disable_pa,omitempty"`
}

// HardwareConfig is the persistent/live HL2 hardware & filter-board section of
// config.json ("hl2") and station state.
type HardwareConfig struct {
	Addr            string            `json:"addr,omitempty"`
	SampleRate      int               `json:"sample_rate,omitempty"`
	SMeterCalDb     float64           `json:"smeter_cal_db,omitempty"`
	BridgeVolt      float64           `json:"bridge_volt,omitempty"`
	SWRMinFwdW      float64           `json:"swr_min_fwd_w,omitempty"`
	PAEnabled       *bool             `json:"pa_enabled,omitempty"`
	N2ADR           *bool             `json:"n2adr,omitempty"`
	N2ADRHPF        *bool             `json:"n2adr_hpf,omitempty"`
	OCEnabled       bool              `json:"oc_enabled,omitempty"`
	OCBands         map[string]BandOC `json:"oc_bands,omitempty"`
	LowPwrTRDisable bool              `json:"low_pwr_tr_disable,omitempty"`
	BandVoltsPWM    bool              `json:"band_volts_pwm,omitempty"`
	UserGPIO        byte              `json:"user_gpio,omitempty"`
	PTTHangMs       *int              `json:"ptt_hang_ms,omitempty"`
	TxLatencyMs     *int              `json:"tx_latency_ms,omitempty"`
	PTTOutDelayMs   int               `json:"ptt_out_delay_ms,omitempty"`
	RFDelayMs       int               `json:"rf_delay_ms,omitempty"`
	KeyUpDelayMs    int               `json:"key_up_delay_ms,omitempty"`
	// Thetis-style per-band HL2 IO board antenna matrix & TX safety locks.
	AntNames    []string                `json:"ant_names,omitempty"`
	BlockTxAnts []int                   `json:"block_tx_ants,omitempty"`
	AntBands    map[string]BandAntennas `json:"ant_bands,omitempty"`
	AntExtPorts bool                    `json:"ant_ext_ports,omitempty"`
	// SleepAfterS: seconds without any client (browser, CAT) before the
	// station stops the stream (nil = 600, 0 = never sleep).
	SleepAfterS *float64 `json:"sleep_after_s,omitempty"`
}

// BandAntennas configures HL2 IO board RX / TX ports and RF input per band.
type BandAntennas struct {
	RxAnt   int `json:"rx_ant"`
	TxAnt   int `json:"tx_ant"`
	RFInput int `json:"rf_input,omitempty"`
}

// BandKeyForFreq returns the band key ("160m".."6m", or "gen") for hz.
func BandKeyForFreq(hz uint32) string {
	switch {
	case hz >= 1_800_000 && hz <= 2_000_000:
		return "160m"
	case hz >= 3_500_000 && hz <= 4_000_000:
		return "80m"
	case hz >= 5_250_000 && hz <= 5_410_000:
		return "60m"
	case hz >= 7_000_000 && hz <= 7_300_000:
		return "40m"
	case hz >= 10_100_000 && hz <= 10_150_000:
		return "30m"
	case hz >= 14_000_000 && hz <= 14_350_000:
		return "20m"
	case hz >= 18_068_000 && hz <= 18_168_000:
		return "17m"
	case hz >= 21_000_000 && hz <= 21_450_000:
		return "15m"
	case hz >= 24_890_000 && hz <= 24_990_000:
		return "12m"
	case hz >= 28_000_000 && hz <= 29_700_000:
		return "10m"
	case hz >= 50_000_000 && hz <= 54_000_000:
		return "6m"
	default:
		return "gen"
	}
}

// CloneOCBands copies a band OC map safely.
func CloneOCBands(src map[string]BandOC) map[string]BandOC {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]BandOC, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// CloneHardwareConfig copies slices and maps inside h so callers can mutate state safely.
func CloneHardwareConfig(h HardwareConfig) HardwareConfig {
	h.OCBands = CloneOCBands(h.OCBands)
	if len(h.AntNames) > 0 {
		h.AntNames = append([]string(nil), h.AntNames...)
	}
	if len(h.BlockTxAnts) > 0 {
		h.BlockTxAnts = append([]int(nil), h.BlockTxAnts...)
	}
	if len(h.AntBands) > 0 {
		m := make(map[string]BandAntennas, len(h.AntBands))
		for k, v := range h.AntBands {
			m[k] = v
		}
		h.AntBands = m
	}
	return h
}

// Controls is the operator-facing radio state that the C&C carousel
// encodes into EP2. It is a plain value; Client guards it with a mutex.
type Controls struct {
	SampleRate      int
	NumRx           int
	RxFreqHz        [MaxReceivers]uint32
	TxFreqHz        uint32
	MOX             bool
	Tune            bool
	DriveLevel      int     // 0..15 (from ComputeDrive)
	IQScale         float64 // 0..1 (from ComputeDrive)
	PAEnabled       bool
	LNAGainDB       int
	N2ADR           bool              // drive the N2ADR filter board OC outputs automatically
	N2ADRHPF        bool              // include the 3 MHz HPF (pin 7) from 80 m up
	OCEnabled       bool              // when true, use custom per-band OCBands matrix instead of auto N2ADR
	OCBands         map[string]BandOC // per-band 7-bit OC masks ("160m".."6m", "gen")
	LowPwrTRDisable bool              // register 0x09 C2[2]: disable T/R relay on low power
	BandVoltsPWM    bool              // register 0x00 C3[3]: PWM outputs Band Volts instead of fan
	UserGPIO        byte              // register 0x0A C3[3:0]: MCP23008 user digital outputs
	PTTHangMs       int               // register 0x17 C3[4:0], default 4
	TxLatencyMs     int               // register 0x17 C4[6:0], default 15
	// PureSignal (radio.v 6'h0a bit 22): while MOX, DDC1 and DDC3 are fed
	// from the TX DAC instead of the ADC. The host runs 4 receivers and
	// tunes DDC2 (ADC feedback) and DDC3 (DAC reference) to the TX frequency.
	PureSignal bool
	// TxLNAGainDB is the AD9866 PGA gain while transmitting with PureSignal
	// (ad9866.v 6'h0e, -12..+48 dB). Without PureSignal en_tx_gain stays 0
	// and the RX gain is kept during TX (power-on default).
	TxLNAGainDB int
	// CWX arms the FPGA's software-key input (dsopenhpsdr1.v cwx_enable):
	// with MOX off, TX samples carrying I[0] (key) / I[3] (hold) are pushed
	// into the TX FIFO and radio.v keys a shaped carrier at the TX NCO from
	// them, timed by the FPGA's 48 kHz FIFO clock, so network jitter only
	// eats into the FIFO latency. An empty FIFO releases the key.
	CWX bool
	// CWHangMs keeps the transmitter on after the last CW element (0..1023).
	CWHangMs int
}

// DefaultControls returns safe RX-only defaults (MOX off, PA off, power 0).
func DefaultControls() Controls {
	return Controls{
		SampleRate:  192000,
		NumRx:       1,
		RxFreqHz:    [MaxReceivers]uint32{7_100_000, 7_100_000, 7_100_000, 7_100_000},
		TxFreqHz:    7_100_000,
		LNAGainDB:   20,
		TxLNAGainDB: -12,
		N2ADR:       true,
		N2ADRHPF:    true,
		PTTHangMs:   4,
		TxLatencyMs: 15,
	}
}

func (c *Controls) activeBandOC() (BandOC, bool) {
	if len(c.OCBands) == 0 {
		return BandOC{}, false
	}
	f := c.RxFreqHz[0]
	if c.MOX {
		f = c.TxFreqHz
	}
	if b, ok := c.OCBands[BandKeyForFreq(f)]; ok {
		return b, true
	}
	if b, ok := c.OCBands["gen"]; ok {
		return b, true
	}
	return BandOC{}, false
}

// ActiveOCMask returns the 7-bit open-collector pin state (bits 0..6 = pins 1..7)
// currently encoded onto register 0x00 C2[7:1].
func (c *Controls) ActiveOCMask() byte {
	if c.OCEnabled {
		b, ok := c.activeBandOC()
		if !ok {
			return 0
		}
		if c.MOX && c.Tune {
			return (b.Tx | b.Tune) & 0x7F
		}
		if c.MOX {
			return b.Tx & 0x7F
		}
		return b.Rx & 0x7F
	}
	if c.N2ADR {
		f := c.RxFreqHz[0]
		if c.MOX {
			f = c.TxFreqHz
		}
		return N2ADRMask(f, c.N2ADRHPF) & 0x7F
	}
	return 0
}

// EffectivePAEnabled reports whether PA enable is asserted after applying
// per-band DisablePA overrides in custom OC mode.
func (c *Controls) EffectivePAEnabled() bool {
	if !c.PAEnabled {
		return false
	}
	if c.OCEnabled {
		if b, ok := c.activeBandOC(); ok && b.DisablePA {
			return false
		}
	}
	return true
}

// EncodeCC returns the C&C word for register addr.
func (c *Controls) EncodeCC(addr byte) CC {
	var cc CC
	cc[0] = addr << 1
	if c.MOX {
		cc[0] |= 0x01
	}
	switch addr {
	case RegConfig:
		code, _ := SampleRateCode(c.SampleRate)
		cc[1] = code
		cc[2] = (c.ActiveOCMask() & 0x7F) << 1
		if c.BandVoltsPWM {
			cc[3] = 0x08
		}
		nrx := min(max(c.NumRx, 1), MaxReceivers)
		cc[4] = byte(nrx-1)<<3 | 0x04 // C4[2]=1: duplex, else RX0 follows TX
	case RegTxFreq:
		binary.BigEndian.PutUint32(cc[1:5], c.TxFreqHz)
	case RegRx0Freq, RegRx0Freq + 1, RegRx0Freq + 2, RegRx0Freq + 3:
		binary.BigEndian.PutUint32(cc[1:5], c.RxFreqHz[addr-RegRx0Freq])
	case RegDrive:
		cc[1] = byte(c.DriveLevel&15) << 4
		if c.EffectivePAEnabled() {
			cc[2] |= 0x08
		}
		if c.LowPwrTRDisable {
			cc[2] |= 0x04
		}
	case RegLNA:
		cc[4] = LNAByte(c.LNAGainDB)
		cc[3] = c.UserGPIO & 0x0F
		if c.PureSignal {
			cc[2] = 0x40
		}
	case RegTxLNA:
		if c.PureSignal {
			cc[3] = 0x80 | LNAByte(c.TxLNAGainDB) // en_tx_gain | linear | gain+12
		}
	case RegTxBuffer:
		cc[3] = byte(min(max(c.PTTHangMs, 0), 31))
		cc[4] = byte(min(max(c.TxLatencyMs, 0), 127))
	case RegCWX:
		if c.CWX {
			cc[1] = 0x01
		}
	case RegCWHang:
		h := min(max(c.CWHangMs, 0), 1023)
		cc[1], cc[2] = byte(h>>2), byte(h&3)
	}
	return cc
}

// Carousel returns the register addresses cycled through EP2, two per
// packet. Register 0x00 recurs every other slot so rate / duplex / filters
// are re-asserted quickly after any packet loss.
func (c *Controls) Carousel(dst []byte) []byte {
	dst = dst[:0]
	dst = append(dst, RegConfig, RegTxFreq, RegConfig, RegRx0Freq)
	for r := 1; r < min(max(c.NumRx, 1), MaxReceivers); r++ {
		dst = append(dst, RegConfig, RegRx0Freq+byte(r))
	}
	dst = append(dst, RegConfig, RegDrive, RegConfig, RegLNA, RegConfig, RegTxBuffer, RegConfig, RegTxLNA,
		RegConfig, RegCWX, RegConfig, RegCWHang)
	return dst
}

// DecodeCC applies a received C&C word to c (simulator side). It returns
// false for registers HermesOnline does not model.
func (c *Controls) DecodeCC(cc CC) bool {
	c.MOX = cc[0]&1 != 0
	addr := (cc[0] >> 1) & 0x3F
	switch addr {
	case RegConfig:
		c.SampleRate = SampleRateFromCode(cc[1])
		c.N2ADR = cc[2] != 0
		c.NumRx = int(cc[4]>>3&0x07) + 1
		if c.NumRx > MaxReceivers {
			c.NumRx = MaxReceivers
		}
	case RegTxFreq:
		c.TxFreqHz = binary.BigEndian.Uint32(cc[1:5])
	case RegRx0Freq, RegRx0Freq + 1, RegRx0Freq + 2, RegRx0Freq + 3:
		c.RxFreqHz[addr-RegRx0Freq] = binary.BigEndian.Uint32(cc[1:5])
	case RegDrive:
		c.DriveLevel = int(cc[1] >> 4)
		c.PAEnabled = cc[2]&0x08 != 0
	case RegLNA:
		if cc[4]&0x40 != 0 {
			c.LNAGainDB = LNAGainFromByte(cc[4])
		}
		c.PureSignal = cc[2]&0x40 != 0
	case RegTxLNA:
		if cc[3]&0x80 != 0 {
			c.TxLNAGainDB = LNAGainFromByte(cc[3])
		}
	case RegTxBuffer:
		c.PTTHangMs = int(cc[3] & 0x1F)
		c.TxLatencyMs = int(cc[4] & 0x7F)
	case RegCWX:
		c.CWX = cc[1]&0x01 != 0
	case RegCWHang:
		c.CWHangMs = int(cc[1])<<2 | int(cc[2]&3)
	default:
		return false
	}
	return true
}
