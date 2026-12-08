// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

/*
#include "dsp_bridge.h"
*/
import "C"

import (
	"math"
	"time"
	"unsafe"
)

// PureSignal (WDSP calcc + iqc on the TXA channel).
//
// The radio delivers two extra receivers while PureSignal is armed (HL2:
// 4 DDCs): the PA feedback (DDC2, ADC at the TX frequency) and the TX
// reference (DDC3, the TX DAC samples). Both arrive in the same EP6 packets,
// so they are popped in lockstep and handed to pscc on the DSP thread.
// calcc fits the PA's AM/AM and AM/PM curves while transmitting and iqc
// applies the inverse inside TXA. Nothing here keys the transmitter.

// PSBlock is the pscc block size in complex samples (calcc is created with
// 1024; ~190 blocks/s at 192 kHz).
const PSBlock = 1024

// PSSettings control PureSignal.
type PSSettings struct {
	// Enabled arms PureSignal (calibration runs only while transmitting).
	Enabled bool
	// Auto keeps re-calibrating continuously (Thetis "PS-A"); off holds the
	// current correction after a single calibration.
	Auto bool
	// HWPeak is the TX reference level of a full-scale TX sample
	// (SetPSHWPeak; HL2 typically 0.233, board-specific).
	HWPeak float64
	// TxDelayNs aligns the feedback with the reference (SetPSTXDelay).
	TxDelayNs float64
	// MoxDelayS waits after keying before collecting (SetPSMoxDelay).
	MoxDelayS float64
}

// DefaultPSSettings returns PureSignal off with HL2 defaults.
func DefaultPSSettings() PSSettings {
	return PSSettings{Auto: true, HWPeak: 0.233, MoxDelayS: 0.2}
}

// Clamped returns s with out-of-range values replaced by safe defaults.
func (s PSSettings) Clamped() PSSettings {
	if !(s.HWPeak >= 0.05 && s.HWPeak <= 1) {
		s.HWPeak = 0.233
	}
	s.TxDelayNs = min(max(s.TxDelayNs, 0), 2000)
	if !(s.MoxDelayS >= 0.05 && s.MoxDelayS <= 2) {
		s.MoxDelayS = 0.2
	}
	return s
}

// PSState names calcc's control states (calcc.c LRESET..LTURNON).
var psStateNames = [...]string{"reset", "wait", "moxdelay", "setup", "collect", "moxcheck", "calc", "delay", "stayon", "turnon"}

// PSDisp is downsampled PureSignal linearity & phase plot data (AmpView).
type PSDisp struct {
	RefDeg float64   `json:"ref_deg"`
	AmpX   []float32 `json:"amp_x,omitempty"`
	AmpYm  []float32 `json:"amp_ym,omitempty"`
	AmpPhs []float32 `json:"amp_phs,omitempty"`
	CorX   []float32 `json:"cor_x,omitempty"`
	CorYm  []float32 `json:"cor_ym,omitempty"`
	CorPhs []float32 `json:"cor_phs,omitempty"`
}

// PSInfo is the calibration status (GetPSInfo / GetPSMaxTX).
type PSInfo struct {
	Armed      bool    `json:"armed"`
	State      string  `json:"state"`
	Feedback   int     `json:"feedback"`   // 0..256; ~150 ideal, < 90 too low, > 200 too high
	Correcting bool    `json:"correcting"` // iqc predistortion running
	CalOK      int     `json:"cal_ok"`     // successful calibrations
	CalTries   int     `json:"cal_tries"`  // attempted calibrations
	Check      int     `json:"check"`      // scheck flags: 1 solution compare, 2 overdrive / can't fill
	MaxTx      float64 `json:"max_tx"`     // fitted TX peak (GetPSMaxTX)
	RefPeak    float64 `json:"ref_peak"`   // observed TX reference peak (held 2 s)
	Blocks     uint64  `json:"blocks"`     // pscc blocks fed
	Disp       *PSDisp `json:"disp,omitempty"`
}

type psDispBuf struct {
	x, ym, yc, ys [4096]C.double
	xmCor, ymCor  [512]C.double
	xaCor, yaCor  [512]C.double
	lastCal       int
	lastRead      time.Time
	cached        *PSDisp
}

// AttachPS sets the PureSignal feedback (PA output) and reference (TX DAC)
// rings. Call before Run.
func (e *Engine) AttachPS(fb, ref RX2Source) {
	e.psFb, e.psRef = fb, ref
}

// PSSettings returns the PureSignal settings.
func (e *Engine) PSSettings() PSSettings { e.mu.Lock(); defer e.mu.Unlock(); return e.pss }

// UpdatePS changes the PureSignal settings.
func (e *Engine) UpdatePS(fn func(*PSSettings)) {
	e.mu.Lock()
	fn(&e.pss)
	e.pss = e.pss.Clamped()
	e.mu.Unlock()
	if e.running.Load() {
		e.post(e.applyPS)
	}
}

// PSCalibrate starts one calibration (used with Auto off); it runs at the
// next transmission.
func (e *Engine) PSCalibrate() {
	if !e.running.Load() {
		return
	}
	e.post(func() {
		if e.psApplied {
			C.SetPSControl(C.int(e.cfg.TxChannel), 0, 1, 0, 0)
		}
	})
}

// PSReset discards the correction and restarts calibration.
func (e *Engine) PSReset() {
	if !e.running.Load() {
		return
	}
	e.post(func() {
		if e.psApplied {
			e.mu.Lock()
			auto := e.pss.Auto
			e.mu.Unlock()
			C.SetPSControl(C.int(e.cfg.TxChannel), 1, 0, b2i(auto), 0)
		}
	})
}

// PSInfo returns the latest calibration status.
func (e *Engine) PSInfo() PSInfo { e.mu.Lock(); defer e.mu.Unlock(); return e.psInfo }

// openPS seeds calcc right after the TXA channel opens (DSP thread).
func (e *Engine) openPS() {
	ch := C.int(e.cfg.TxChannel)
	s := e.PSSettings()
	C.SetPSFeedbackRate(ch, C.int(e.cfg.RxRate))
	C.SetPSMoxDelay(ch, C.double(s.MoxDelayS))
	C.SetPSLoopDelay(ch, 0)
	_ = C.SetPSTXDelay(ch, C.double(s.TxDelayNs*1e-9))
	C.SetPSHWPeak(ch, C.double(s.HWPeak))
	C.SetPSRunCal(ch, 0)
	C.SetPSControl(ch, 1, 0, 0, 0)
	e.psTx = make([]float64, 2*PSBlock)
	e.psRx = make([]float64, 2*PSBlock)
}

// applyPS brings calcc in line with the settings (DSP thread).
func (e *Engine) applyPS() {
	ch := C.int(e.cfg.TxChannel)
	s := e.PSSettings()
	on := s.Enabled && e.psFb != nil && e.psRef != nil
	C.SetPSHWPeak(ch, C.double(s.HWPeak))
	C.SetPSMoxDelay(ch, C.double(s.MoxDelayS))
	_ = C.SetPSTXDelay(ch, C.double(s.TxDelayNs*1e-9))
	switch {
	case on && !e.psApplied:
		e.psFb.Reset()
		e.psRef.Reset()
		e.psBlocks.Store(0)
		C.SetPSRunCal(ch, 1)
		C.SetPSControl(ch, 1, 0, b2i(s.Auto), 0) // clean LRESET, then wait for MOX
		e.psApplied, e.psAuto = true, s.Auto
	case on && e.psAuto != s.Auto:
		// auto -> off holds the current correction (LDELAY -> LSTAYON);
		// off -> auto resumes continuous calibration.
		C.SetPSControl(ch, 0, 0, b2i(s.Auto), 0)
		e.psAuto = s.Auto
	case !on && e.psApplied:
		// Reset turns iqc off in calcc's LRESET state, which only runs
		// inside pscc: push a few silent blocks, then park calcc.
		C.SetPSControl(ch, 1, 0, 0, 0)
		clear(e.psTx)
		clear(e.psRx)
		for i := 0; i < 7; i++ {
			C.pscc(ch, PSBlock, (*C.double)(unsafe.Pointer(&e.psTx[0])), (*C.double)(unsafe.Pointer(&e.psRx[0])))
		}
		C.SetPSRunCal(ch, 0)
		e.psApplied = false
		e.mu.Lock()
		e.psInfo = PSInfo{State: "off"}
		e.mu.Unlock()
	}
}

// pumpPS feeds aligned reference / feedback blocks to calcc (DSP thread).
func (e *Engine) pumpPS() {
	if e.psFb == nil || e.psRef == nil {
		return
	}
	if !e.psApplied {
		if e.psRef.Len() > 0 || e.psFb.Len() > 0 {
			e.psRef.Reset()
			e.psFb.Reset()
		}
		return
	}
	ch := C.int(e.cfg.TxChannel)
	// DDC2 is pushed before DDC3 for every packet, so a full reference
	// block implies a full feedback block.
	for i := 0; i < 64 && e.psRef.Len() >= PSBlock && e.psFb.Len() >= PSBlock; i++ {
		if !e.psRef.PopExact(e.psTx) || !e.psFb.PopExact(e.psRx) {
			e.psRef.Reset()
			e.psFb.Reset()
			return
		}
		if e.appliedTxOn {
			pk := 0.0
			for j := 0; j < len(e.psTx); j += 2 {
				pk = max(pk, e.psTx[j]*e.psTx[j]+e.psTx[j+1]*e.psTx[j+1])
			}
			pk = math.Sqrt(pk)
			if pk >= e.psPeak || time.Since(e.psPeakT) > 2*time.Second {
				e.psPeak, e.psPeakT = pk, time.Now()
			}
		}
		C.pscc(ch, PSBlock, (*C.double)(unsafe.Pointer(&e.psTx[0])), (*C.double)(unsafe.Pointer(&e.psRx[0])))
		e.psBlocks.Add(1)
	}
}

// readPS samples calcc's status (DSP thread, with the meters).
func (e *Engine) readPS() {
	if !e.psApplied {
		return
	}
	var info [16]C.int
	var maxTx C.double
	ch := C.int(e.cfg.TxChannel)
	C.GetPSInfo(ch, &info[0])
	C.GetPSMaxTX(ch, &maxTx)
	st := int(info[15])
	name := "?"
	if st >= 0 && st < len(psStateNames) {
		name = psStateNames[st]
	}
	pi := PSInfo{
		Armed: true, State: name, Feedback: int(info[4]), Correcting: info[14] != 0,
		CalOK: int(info[5]), CalTries: int(info[7]), Check: int(info[6]),
		MaxTx: float64(maxTx), RefPeak: e.psPeak, Blocks: e.psBlocks.Load(),
		Disp: e.readPSDisp(ch, int(info[5])),
	}
	e.mu.Lock()
	e.psInfo = pi
	e.mu.Unlock()
}

func wrapDeg(d float64) float64 {
	for d > 180 {
		d -= 360
	}
	for d < -180 {
		d += 360
	}
	return d
}

func roundF32(v float64) float32 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return float32(math.Round(v*1000) / 1000)
}

func (e *Engine) readPSDisp(ch C.int, calOK int) *PSDisp {
	if e.psDisp == nil {
		e.psDisp = &psDispBuf{}
	}
	b := e.psDisp
	now := time.Now()
	if b.cached != nil && calOK == b.lastCal && now.Sub(b.lastRead) < 250*time.Millisecond {
		return b.cached
	}
	var nsamps, cpts C.int
	var phsRef C.double
	C.dsp_get_ps_disp(ch, &b.x[0], &b.ym[0], &b.yc[0], &b.ys[0],
		&b.xmCor[0], &b.ymCor[0], &b.xaCor[0], &b.yaCor[0],
		&nsamps, &cpts, &phsRef)
	n := int(nsamps)
	c := int(cpts)
	b.lastCal = calOK
	b.lastRead = now
	if n <= 0 && c <= 0 {
		b.cached = nil
		return nil
	}
	if n > len(b.x) {
		n = len(b.x)
	}
	if c > len(b.xmCor) {
		c = len(b.xmCor)
	}
	const maxRaw = 64
	step := 1
	if n > maxRaw {
		step = n / maxRaw
	}
	ref := float64(phsRef)
	d := &PSDisp{RefDeg: math.Round(ref*10) / 10}
	for i := 0; i < n; i += step {
		xi, ymi := float64(b.x[i]), float64(b.ym[i])
		if xi <= 0 || ymi <= 0 {
			continue
		}
		d.AmpX = append(d.AmpX, roundF32(xi))
		d.AmpYm = append(d.AmpYm, roundF32(ymi))
		phs := math.Atan2(float64(b.ys[i]), float64(b.yc[i]))*180/math.Pi - ref
		d.AmpPhs = append(d.AmpPhs, roundF32(wrapDeg(phs)))
	}
	if c > 1 {
		cStep := max(1, c/maxRaw)
		for k := 0; k < c; k += cStep {
			d.CorX = append(d.CorX, roundF32(float64(b.xmCor[k])))
			d.CorYm = append(d.CorYm, roundF32(float64(b.ymCor[k])))
			d.CorPhs = append(d.CorPhs, roundF32(float64(b.yaCor[k])))
		}
		if (c-1)%cStep != 0 {
			k := c - 1
			d.CorX = append(d.CorX, roundF32(float64(b.xmCor[k])))
			d.CorYm = append(d.CorYm, roundF32(float64(b.ymCor[k])))
			d.CorPhs = append(d.CorPhs, roundF32(float64(b.yaCor[k])))
		}
	}
	b.cached = d
	return d
}
