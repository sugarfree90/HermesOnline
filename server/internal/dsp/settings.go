// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"fmt"
	"strings"
)

// Mode is a demodulation / modulation mode. Values equal WDSP's rxaMode /
// txaMode enums.
type Mode int

const (
	ModeLSB  Mode = 0
	ModeUSB  Mode = 1
	ModeDSB  Mode = 2
	ModeCWL  Mode = 3
	ModeCWU  Mode = 4
	ModeFM   Mode = 5
	ModeAM   Mode = 6
	ModeDIGU Mode = 7
	ModeDIGL Mode = 9
	ModeSAM  Mode = 10
)

var modeNames = map[Mode]string{
	ModeLSB: "LSB", ModeUSB: "USB", ModeDSB: "DSB", ModeCWL: "CWL", ModeCWU: "CWU", ModeFM: "FM",
	ModeAM: "AM", ModeDIGU: "DIGU", ModeDIGL: "DIGL", ModeSAM: "SAM",
}

func (m Mode) String() string {
	if s, ok := modeNames[m]; ok {
		return s
	}
	return fmt.Sprintf("Mode(%d)", int(m))
}

// ParseMode parses "USB", "lsb", ... .
func ParseMode(s string) (Mode, error) {
	for m, n := range modeNames {
		if strings.EqualFold(s, n) {
			return m, nil
		}
	}
	return 0, fmt.Errorf("dsp: unknown mode %q", s)
}

// LowerSideband reports whether m inverts the audio spectrum (negative
// baseband frequencies).
func (m Mode) LowerSideband() bool { return m == ModeLSB || m == ModeCWL || m == ModeDIGL }

// Digital reports whether m is a data mode (speech processing bypassed).
func (m Mode) Digital() bool { return m == ModeDIGU || m == ModeDIGL }

// DefaultFilter returns the default RX passband (Hz, baseband, signed) for m.
func DefaultFilter(m Mode, cwPitch float64) (low, high float64) {
	switch m {
	case ModeUSB:
		return 150, 2850
	case ModeLSB:
		return -2850, -150
	case ModeCWU:
		return cwPitch - 200, cwPitch + 200
	case ModeCWL:
		return -cwPitch - 200, -cwPitch + 200
	case ModeDIGU:
		return 100, 3100
	case ModeDIGL:
		return -3100, -100
	case ModeFM:
		return -8000, 8000
	default: // AM, SAM, DSB
		return -5000, 5000
	}
}

// AGCMode values match WDSP SetRXAAGCMode (Custom = MED preset with the
// custom hang / decay applied on top).
type AGCMode int

const (
	AGCOff AGCMode = iota
	AGCLong
	AGCSlow
	AGCMed
	AGCFast
	AGCCustom
)

// NRMode selects one noise-reduction engine (they are mutually exclusive).
type NRMode int

const (
	NROff NRMode = iota
	NR1          // ANR (LMS)
	NR2          // EMNR (spectral, Ephraim-Malah)
	NR3          // RNNR (RNNoise, needs a model)
	NR4          // SBNR (libspecbleach)
	NRNNR        // NNR (WDSP 2.11 neural, model slot NNRModel)
)

// NNR model slots compiled into WDSP 2.11.
const (
	NNRVoiceStandard = 0
	NNRVoicePremium  = 1
	NNRCWStandard    = 2
	NNRCWPremium     = 3
)

// Notch is a manual notch in absolute RF Hz.
type Notch struct {
	FreqHz  float64
	WidthHz float64
	Active  bool
}

// RxSettings is the complete RXA state.
type RxSettings struct {
	Mode           Mode
	FilterLow      float64 // baseband Hz (signed)
	FilterHigh     float64
	CWPitch        float64
	AGC            AGCMode
	AGCThresholdDb float64 // AGC-T
	AGCMaxGainDb   float64 // AGC "top"
	AGCSlope       int
	AGCFixedGainDb float64 // gain when AGC is OFF
	AGCHangMs      int     // AGCCustom only
	AGCDecayMs     int     // AGCCustom only
	NR             NRMode
	NNRModel       int
	EMNRGainMethod int  // 0 linear, 1 log, 2 gamma, 3 trained
	EMNRAERun      bool // artifact elimination
	ANF            bool
	SNB            bool
	NB             bool
	NB2            bool
	NBThreshold    float64
	AFGainDb       float64
	Mute           bool
	Pan            float64 // stereo position while RX2 is on: 0 left, 0.5 centre, 1 right
	// Out routes the receiver to the speakers: "L", "R", "LR" (both), or ""
	// (by Pan while RX2 is on, both channels while it is off).
	Out             string `json:",omitempty"`
	MuteOnTx        bool
	EQEnabled       bool
	EQ              [11]int // [0] preamp, [1..10] 32 Hz..16 kHz, dB
	CTUNShiftHz     float64 // demod offset inside the IQ band (CTUN)
	NotchesEnabled  bool
	FMSquelch       bool
	FMSquelchThresh float64
}

// DefaultRxSettings: USB, MED AGC, everything else off.
func DefaultRxSettings() RxSettings {
	s := RxSettings{Mode: ModeUSB, CWPitch: 600, AGC: AGCMed, AGCThresholdDb: -20, AGCMaxGainDb: 90,
		AGCFixedGainDb: 50, AGCHangMs: 250, AGCDecayMs: 250, EMNRGainMethod: 2, EMNRAERun: true, NBThreshold: 3.3,
		MuteOnTx: true, NotchesEnabled: true, FMSquelchThresh: 0.85}
	s.FilterLow, s.FilterHigh = DefaultFilter(s.Mode, s.CWPitch)
	return s
}

// DefaultRx2Settings: like RX1, placed on the right channel (RX1 left).
func DefaultRx2Settings() RxSettings {
	s := DefaultRxSettings()
	s.Pan = 1
	s.NotchesEnabled = false
	return s
}

// CFCPreset names a 10-band continuous-frequency-compressor profile.
type CFCPreset string

const (
	CFCNatural CFCPreset = "natural"
	CFCDXPunch CFCPreset = "dx_punch"
	CFCContest CFCPreset = "contest"
	CFCCustom  CFCPreset = "custom"
)

// CFCProfile is 10 bands of compression (G, dB) and post-EQ (E, dB).
type CFCProfile struct {
	F [10]float64
	G [10]float64
	E [10]float64
}

var cfcFreqs = [10]float64{100, 200, 400, 600, 800, 1000, 1500, 2000, 2500, 3000}

// CFCPresetProfile returns a built-in profile.
func CFCPresetProfile(p CFCPreset) CFCProfile {
	switch p {
	case CFCDXPunch: // low end tamed, presence pushed
		return CFCProfile{F: cfcFreqs, G: [10]float64{2, 3, 5, 7, 8, 9, 9, 8, 7, 6}, E: [10]float64{-6, -3, 0, 1, 2, 3, 3, 3, 2, 0}}
	case CFCContest: // dense, bright, maximum talk power
		return CFCProfile{F: cfcFreqs, G: [10]float64{6, 7, 8, 9, 10, 10, 10, 10, 9, 8}, E: [10]float64{-9, -6, -2, 0, 2, 3, 4, 4, 3, 1}}
	default: // natural: gentle, flat
		return CFCProfile{F: cfcFreqs, G: [10]float64{4, 4, 4, 4, 4, 4, 4, 4, 4, 4}}
	}
}

// TxSettings is the complete TXA state.
type TxSettings struct {
	Mode            Mode
	FilterLow       float64 // magnitudes; sign follows the sideband
	FilterHigh      float64
	MicGainDb       float64
	GateEnabled     bool    // simple noise gate before TXA
	GateThresholdDb float64 // dBFS
	PhaseRotator    bool
	EQEnabled       bool
	EQ              [11]int
	Leveler         bool
	LevelerTopDb    float64
	LevelerDecayMs  int
	CFC             bool
	CFCPreset       CFCPreset
	CFCCustom       CFCProfile
	CFCPrecompDb    float64
	Compressor      bool
	CompressorDb    float64 // 0..20
	CESSB           bool    // follows Compressor
	Tune            bool
	TwoTone         bool
	TuneLevel       float64 // 0..1 of full scale
	TuneFreqHz      float64
	Monitor         bool
	MonitorGain     float64
	AMCarrierLevel  float64
	FMDeviationHz   float64
}

// DefaultTxSettings: USB, phase rotator + leveler on, compression off.
func DefaultTxSettings() TxSettings {
	return TxSettings{Mode: ModeUSB, FilterLow: 150, FilterHigh: 2850, GateThresholdDb: -50, PhaseRotator: true,
		Leveler: true, LevelerTopDb: 5, LevelerDecayMs: 500, CFCPreset: CFCNatural, CFCCustom: CFCPresetProfile(CFCNatural),
		CompressorDb: 6, CESSB: true, TuneLevel: 0.5, TuneFreqHz: 1000, MonitorGain: 0.3, AMCarrierLevel: 0.5, FMDeviationHz: 5000}
}

// EffectiveTx is what TxSettings resolve to for the current mode: digital
// modes bypass every speech processor.
type EffectiveTx struct {
	PhaseRotator, EQ, Leveler, CFC, Compressor, CESSB, Gate bool
}

// Effective resolves the processing chain actually applied.
func (s TxSettings) Effective() EffectiveTx {
	speech := !s.Mode.Digital() && s.Mode != ModeFM
	return EffectiveTx{
		PhaseRotator: speech && s.PhaseRotator,
		EQ:           !s.Mode.Digital() && s.EQEnabled,
		Leveler:      speech && s.Leveler,
		CFC:          speech && s.CFC,
		Compressor:   speech && s.Compressor,
		CESSB:        speech && s.Compressor && s.CESSB,
		Gate:         !s.Mode.Digital() && s.GateEnabled,
	}
}
