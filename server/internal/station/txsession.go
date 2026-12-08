// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// The TX log records every transmission: the settings in force at
// key-down, one sample per meter tick (20 Hz) with the level at each point
// of the TX path, and a summary that also goes to the server log. The path
// is: the browser microphone (before any gain), the WDSP TXA stages (mic
// gain, leveler, CFC, compressor, ALC), the IQ to the radio (after the
// drive scalar), the HL2 power bridge and the external amplifier. Where a
// weak transmission loses its level shows in the data alone, without
// keying the radio again. txlog.go stores the files.

// txLogMaxSamples caps the samples of one transmission: 200 s at 20 Hz,
// more than the TX time limit. The summary still covers all of it.
const txLogMaxSamples = 4000

// TxLogHead is the first line of a TX log file and an entry of the list.
type TxLogHead struct {
	Type      string    `json:"type"` // "tx"
	File      string    `json:"file"`
	Time      time.Time `json:"time"` // key-down
	Kind      string    `json:"kind"` // MOX, TUNE, TWOTONE or CWX
	Owner     string    `json:"owner"`
	Mode      string    `json:"mode"`
	TxHz      float64   `json:"tx_hz"`
	Band      string    `json:"band"`
	Drive     float64   `json:"drive"`      // 0..1 of full power
	DriveCode int       `json:"drive_code"` // AD9866 TX gain step 0..15 (0.5 dB each)
	IQScale   float64   `json:"iq_scale"`   // applied to the WDSP IQ on its way to the radio
	PA        bool      `json:"pa"`
	// Stages are the speech processors in effect for the mode.
	Stages     map[string]bool `json:"stages,omitempty"`
	Tx         *dsp.TxSettings `json:"tx,omitempty"` // left out of the list
	IntervalMs int64           `json:"interval_ms"`
	DurationS  float64         `json:"duration_s"`
	End        string          `json:"end"` // "released" or why TX was dropped
	Samples    int             `json:"samples"`
	Truncated  bool            `json:"truncated,omitempty"`
	Summary    TxLogSummary    `json:"summary"`
}

// TxLogSummary condenses a transmission. Audio and IQ levels are dBFS
// (full scale 0, -200 = silence), WDSP meters dB as WDSP reports them.
type TxLogSummary struct {
	MicInPk     float64  `json:"mic_in_pk"`               // browser microphone, before the mic gain
	MicInRMS    float64  `json:"mic_in_rms"`              // over the blocks that had microphone audio
	MicGapPct   float64  `json:"mic_gap_pct"`             // DSP blocks filled with silence: no audio arrived in time
	MicPk       float64  `json:"mic_pk"`                  // WDSP MIC meter, after the mic gain
	LvlrGainMax *float64 `json:"lvlr_gain_max,omitempty"` // most the leveler added
	ALCCompMax  *float64 `json:"alc_comp_max,omitempty"`  // most the ALC pulled the level down
	OutPk       float64  `json:"out_pk"`                  // WDSP output
	IQPk        float64  `json:"iq_pk"`                   // to the radio, after the drive scalar
	IQRMS       float64  `json:"iq_rms"`
	Underruns   uint64   `json:"underruns"` // EP2 packets sent short of TX samples
	FwdPkW      float64  `json:"fwd_pk_w"`  // HL2 bridge, highest instantaneous reading
	FwdAvgW     float64  `json:"fwd_avg_w"` // mean of the smoothed readings
	SWRMax      float64  `json:"swr_max"`
	PAAMax      float64  `json:"pa_a_max"`
	TempStartC  float64  `json:"temp_c_start"`
	TempMaxC    float64  `json:"temp_c_max"`
	AmpFwdPkW   *float64 `json:"amp_fwd_pk_w,omitempty"`
	AmpFwdAvgW  *float64 `json:"amp_fwd_avg_w,omitempty"` // mean of the readings, not stale ones
}

// TxLogSample is one meter tick while transmitting.
type TxLogSample struct {
	T float64 `json:"t"` // s since key-down
	// The browser microphone before the mic gain, and how many DSP blocks
	// carried its audio or had to be filled with silence (none in time).
	MicInPk      float64 `json:"mic_in_pk"`
	MicInRMS     float64 `json:"mic_in_rms"`
	MicBlocks    int     `json:"mic_blocks"`
	SilentBlocks int     `json:"silent_blocks"`
	*TxLogDSP            // nil for CWX: the FPGA keyer makes the carrier
	// HL2: the highest instantaneous bridge reading since the previous
	// sample and the smoothed one the meters show.
	FwdPkW    float64 `json:"fwd_pk_w"`
	FwdAvgW   float64 `json:"fwd_avg_w"`
	RevPkW    float64 `json:"rev_pk_w"`
	SWR       float64 `json:"swr"`
	PAA       float64 `json:"pa_a"`
	TempC     float64 `json:"temp_c"`
	FifoMs    float64 `json:"fifo_ms"`
	Underruns uint64  `json:"underruns"` // since the previous sample
	*TxLogAmp         // nil without an amplifier
	// Tx is set when the TX settings changed since the previous sample.
	Tx *dsp.TxSettings `json:"tx,omitempty"`
}

// TxLogDSP holds the WDSP TXA meters (MIC is after the mic gain) and the
// IQ envelope to the radio. WDSP's gain meters report the envelope over
// the stage's target, the inverse of the gain it applies (Thetis negates
// them too): lvlr_gain is the gain the leveler applies, cfc_comp and
// alc_comp how far the CFC and the ALC compress (below 0: headroom). Each
// is missing while its stage is off.
type TxLogDSP struct {
	MicPk    float64  `json:"mic_pk"`
	MicAv    float64  `json:"mic_av"`
	EqPk     float64  `json:"eq_pk"`
	LvlrPk   float64  `json:"lvlr_pk"`
	LvlrGain *float64 `json:"lvlr_gain,omitempty"`
	CFCPk    float64  `json:"cfc_pk"`
	CFCComp  *float64 `json:"cfc_comp,omitempty"`
	CompPk   float64  `json:"comp_pk"`
	ALCPk    float64  `json:"alc_pk"`
	ALCComp  *float64 `json:"alc_comp,omitempty"`
	OutPk    float64  `json:"out_pk"`
	OutAv    float64  `json:"out_av"`
	IQPk     float64  `json:"iq_pk"` // dBFS, after the drive scalar
	IQRMS    float64  `json:"iq_rms"`
}

// TxLogAmp is the external amplifier as its telemetry last reported.
type TxLogAmp struct {
	AmpFwdW  *float64 `json:"amp_fwd_w,omitempty"`
	AmpRefW  *float64 `json:"amp_ref_w,omitempty"`
	AmpSWR   *float64 `json:"amp_swr,omitempty"`
	AmpState string   `json:"amp_state,omitempty"`
	AmpAgeMs int64    `json:"amp_age_ms"` // since its last report, -1 = never
	AmpStale bool     `json:"amp_stale,omitempty"`
}

// txSession is the TX log of the transmission in progress (Station.mu).
type txSession struct {
	active  bool
	start   time.Time
	head    TxLogHead
	lastTx  dsp.TxSettings
	samples []TxLogSample
	under   uint64 // the radio's underrun counter at the previous sample

	// totals for the summary (levels linear unless named dB)
	n                       int
	micPk, micSq            float64
	micN                    int
	micBlocks, silentBlocks int
	iqPk, iqSq              float64
	iqN                     int
	meterMicPkDb, outPkDb   float64
	lvlrMax, alcComp        *float64
	underruns               uint64
	fwdPk, fwdAvgSum        float64
	swrMax, paMax           float64
	temp0, tempMax          float64
	ampPk, ampSum           float64
	ampN                    int
}

// txTick is what the telemetry loop read for one sample.
type txTick struct {
	now          time.Time
	dm           dsp.Meters
	lv           dsp.TxLevels
	tel          hl2.Telemetry
	fwdPk, revPk float64
	underruns    uint64 // cumulative
	iqScale      float64
	tx           dsp.TxSettings
	amp          json.RawMessage
}

func txKind(tune, twoTone bool) string {
	switch {
	case tune && twoTone:
		return "TWOTONE"
	case tune:
		return "TUNE"
	}
	return "MOX"
}

// newTxSession starts the log of a key-down (s.mu held; x is the state
// already keyed). The level and power accumulators start over: what is
// left in them belongs to the previous transmission.
func (s *Station) newTxSession(x *State, kind string) txSession {
	tx := x.Tx
	eff := tx.Effective()
	code, iq := hl2.ComputeDrive(x.Drive)
	now := time.Now()
	t := txSession{active: true, start: now, lastTx: tx, meterMicPkDb: -200, outPkDb: -200, temp0: -1}
	t.head = TxLogHead{Type: "tx", Time: now, Kind: kind, Owner: x.TxOwner, Mode: tx.Mode.String(),
		TxHz: math.Round(txHz(*x)), Band: x.Band, Drive: x.Drive, DriveCode: code, IQScale: round4(iq), PA: x.PA,
		Stages: map[string]bool{"phase_rotator": eff.PhaseRotator, "eq": eff.EQ, "leveler": eff.Leveler,
			"cfc": eff.CFC, "compressor": eff.Compressor, "cessb": eff.CESSB, "gate": eff.Gate},
		Tx: &tx, IntervalMs: s.cfg.MetersInterval.Milliseconds()}
	if s.engine != nil {
		s.engine.TakeTxLevels()
	}
	if s.client != nil {
		s.client.TakePowerPeaks()
		t.under = s.client.Stats().TxUnderruns
	}
	return t
}

// traceTx adds a meter tick to the TX log of the transmission in progress.
func (s *Station) traceTx(m Meters) {
	k := txTick{now: time.Now(), dm: s.engine.Meters(), lv: s.engine.TakeTxLevels(), tel: s.client.Telemetry(),
		underruns: s.client.Stats().TxUnderruns, amp: m.Amp}
	k.fwdPk, k.revPk = s.client.TakePowerPeaks()
	s.mu.Lock()
	k.tx = s.st.Tx
	_, k.iqScale = hl2.ComputeDrive(s.st.Drive)
	s.txLog.add(k)
	s.mu.Unlock()
}

func (t *txSession) add(k txTick) {
	if !t.active {
		return
	}
	lv, tel := k.lv, k.tel
	smp := TxLogSample{T: round3(k.now.Sub(t.start).Seconds()),
		MicInPk: dbfs(lv.MicPeak), MicInRMS: dbfs(lv.MicRMS), MicBlocks: lv.MicBlocks, SilentBlocks: lv.SilentBlocks,
		FwdPkW: round3(k.fwdPk), FwdAvgW: round3(tel.FwdWAvg), RevPkW: round3(k.revPk), SWR: round2(tel.SWR),
		PAA: round2(tel.PACurrentA), TempC: round1(tel.TempC), FifoMs: round1(tel.TxFifoMs)}
	if k.underruns >= t.under {
		smp.Underruns = k.underruns - t.under
	}
	t.under = k.underruns
	if k.tx != t.lastTx {
		tx := k.tx
		smp.Tx, t.lastTx = &tx, tx
	}
	if t.head.Kind != "CWX" {
		eff := k.tx.Effective()
		dm := k.dm
		d := &TxLogDSP{MicPk: meterDb(dm.MicPk), MicAv: meterDb(dm.MicAv), EqPk: meterDb(dm.EqPk),
			LvlrPk: meterDb(dm.LvlrPk), LvlrGain: gainDb(dm.LvlrGain, eff.Leveler, -1),
			CFCPk: meterDb(dm.CFCPk), CFCComp: gainDb(dm.CFCGain, eff.CFC, 1), CompPk: meterDb(dm.CompPk),
			ALCPk: meterDb(dm.ALCPk), ALCComp: gainDb(dm.ALCGain, true, 1), OutPk: meterDb(dm.OutPk),
			OutAv: meterDb(dm.OutAv), IQPk: dbfs(lv.OutPeak * k.iqScale), IQRMS: dbfs(lv.OutRMS * k.iqScale)}
		smp.TxLogDSP = d
		t.micPk = max(t.micPk, lv.MicPeak)
		t.micSq += lv.MicRMS * lv.MicRMS * float64(lv.MicSamples)
		t.micN += lv.MicSamples
		t.micBlocks += lv.MicBlocks
		t.silentBlocks += lv.SilentBlocks
		t.iqPk = max(t.iqPk, lv.OutPeak*k.iqScale)
		t.iqSq += lv.OutRMS * lv.OutRMS * k.iqScale * k.iqScale * float64(lv.OutSamples)
		t.iqN += lv.OutSamples
		t.meterMicPkDb = max(t.meterMicPkDb, d.MicPk)
		t.outPkDb = max(t.outPkDb, d.OutPk)
		if d.LvlrGain != nil {
			t.lvlrMax = maxPtr(t.lvlrMax, *d.LvlrGain)
		}
		if d.ALCComp != nil {
			t.alcComp = maxPtr(t.alcComp, max(0, *d.ALCComp))
		}
	}
	t.n++
	t.underruns += smp.Underruns
	t.fwdPk = max(t.fwdPk, k.fwdPk)
	t.fwdAvgSum += tel.FwdWAvg
	t.swrMax = max(t.swrMax, tel.SWR)
	t.paMax = max(t.paMax, tel.PACurrentA)
	if t.temp0 < 0 {
		t.temp0 = tel.TempC
	}
	t.tempMax = max(t.tempMax, tel.TempC)
	if a := ampSample(k.amp, k.now); a != nil {
		smp.TxLogAmp = a
		if a.AmpFwdW != nil && !a.AmpStale {
			t.ampPk = max(t.ampPk, *a.AmpFwdW)
			t.ampSum += *a.AmpFwdW
			t.ampN++
		}
	}
	if len(t.samples) < txLogMaxSamples {
		t.samples = append(t.samples, smp)
	} else {
		t.head.Truncated = true
	}
}

// finish completes the head for saving: duration, how it ended, summary.
func (t *txSession) finish(alert *dsp.Alert, now time.Time) TxLogHead {
	h := t.head
	h.DurationS = round2(now.Sub(t.start).Seconds())
	h.End = "released"
	if alert != nil {
		h.End = fmt.Sprintf("dropped (%s: %s)", alert.Kind, alert.Reason)
	}
	h.Samples = len(t.samples)
	s := TxLogSummary{MicInPk: dbfs(t.micPk), MicInRMS: -200, MicPk: t.meterMicPkDb, LvlrGainMax: t.lvlrMax,
		ALCCompMax: t.alcComp, OutPk: t.outPkDb, IQPk: dbfs(t.iqPk), IQRMS: -200, Underruns: t.underruns,
		FwdPkW: round3(t.fwdPk), SWRMax: round2(t.swrMax), PAAMax: round2(t.paMax),
		TempStartC: round1(t.temp0), TempMaxC: round1(t.tempMax)}
	if t.micN > 0 {
		s.MicInRMS = dbfs(math.Sqrt(t.micSq / float64(t.micN)))
	}
	if t.iqN > 0 {
		s.IQRMS = dbfs(math.Sqrt(t.iqSq / float64(t.iqN)))
	}
	if b := t.micBlocks + t.silentBlocks; b > 0 {
		s.MicGapPct = round1(100 * float64(t.silentBlocks) / float64(b))
	}
	if t.n > 0 {
		s.FwdAvgW = round3(t.fwdAvgSum / float64(t.n))
	}
	if t.ampN > 0 {
		pk, avg := round1(t.ampPk), round1(t.ampSum/float64(t.ampN))
		s.AmpFwdPkW, s.AmpFwdAvgW = &pk, &avg
	}
	h.Summary = s
	return h
}

// txLogLine is the summary for the server log.
func txLogLine(h TxLogHead) string {
	s := h.Summary
	end := h.End
	if rest, ok := strings.CutPrefix(end, "dropped"); ok {
		end = "DROPPED" + rest
	}
	b := fmt.Sprintf("TX %s by %q %s after %.1f s: drive %.0f %%, fwd peak %.2f W (avg %.2f W), SWR max %.2f, PA max %.2f A",
		h.Kind, h.Owner, end, h.DurationS, h.Drive*100, s.FwdPkW, s.FwdAvgW, s.SWRMax, s.PAAMax)
	if s.TempStartC >= 0 {
		b += fmt.Sprintf(", PA temp %.1f→%.1f °C", s.TempStartC, s.TempMaxC)
	}
	if h.Kind == "MOX" {
		b += fmt.Sprintf("; mic %.1f dBFS peak / %.1f rms (gaps %.1f %%), MIC meter %.1f dB",
			s.MicInPk, s.MicInRMS, s.MicGapPct, s.MicPk)
		if s.LvlrGainMax != nil {
			b += fmt.Sprintf(", leveler up to %+.1f dB", *s.LvlrGainMax)
		}
		if s.ALCCompMax != nil {
			b += fmt.Sprintf(", ALC compression up to %.1f dB", *s.ALCCompMax)
		}
	}
	if h.Kind != "CWX" {
		b += fmt.Sprintf("; IQ to radio %.1f dBFS peak / %.1f rms", s.IQPk, s.IQRMS)
	}
	if s.Underruns > 0 {
		b += fmt.Sprintf(", %d TX underruns", s.Underruns)
	}
	if s.AmpFwdPkW != nil {
		b += fmt.Sprintf("; amp fwd peak %.1f W (avg %.1f W)", *s.AmpFwdPkW, *s.AmpFwdAvgW)
	}
	if h.File != "" {
		b += "; log " + h.File
	}
	return b
}

// ampSample decodes the amplifier telemetry (amp.Telemetry) for the log.
func ampSample(raw json.RawMessage, now time.Time) *TxLogAmp {
	if len(raw) == 0 {
		return nil
	}
	var a struct {
		Enabled bool     `json:"enabled"`
		Stale   bool     `json:"stale"`
		Updated int64    `json:"last_updated_unix_ms"`
		FwdW    *float64 `json:"fwd_w"`
		RefW    *float64 `json:"ref_w"`
		SWR     *float64 `json:"swr"`
		State   *string  `json:"state"`
	}
	if json.Unmarshal(raw, &a) != nil || !a.Enabled {
		return nil
	}
	out := &TxLogAmp{AmpFwdW: finitePtr(a.FwdW), AmpRefW: finitePtr(a.RefW), AmpSWR: finitePtr(a.SWR),
		AmpStale: a.Stale, AmpAgeMs: -1}
	if a.State != nil {
		out.AmpState = *a.State
	}
	if a.Updated > 0 {
		out.AmpAgeMs = now.UnixMilli() - a.Updated
	}
	return out
}

// dbfs converts a linear level (full scale 1) to dBFS, -200 for silence.
func dbfs(v float64) float64 {
	if !(v > 1e-10) || math.IsInf(v, 0) {
		return -200
	}
	return round1(20 * math.Log10(v))
}

// meterDb is a WDSP level meter reading (about -400 dB for silence).
func meterDb(v float64) float64 {
	if !(v > -200) || math.IsInf(v, 0) {
		return -200
	}
	return round1(v)
}

// gainDb is a WDSP gain meter reading times sign (-1: the gain applied,
// see TxLogDSP): nil while the stage is off or has no reading yet.
func gainDb(v float64, on bool, sign float64) *float64 {
	if !on || !(v > -200) || math.IsInf(v, 0) {
		return nil
	}
	r := round1(sign * v)
	return &r
}

func maxPtr(p *float64, v float64) *float64 {
	if p != nil && *p >= v {
		return p
	}
	return &v
}

// finitePtr rounds an optional reading (JSON cannot carry NaN or Inf).
func finitePtr(p *float64) *float64 {
	if p == nil || math.IsNaN(*p) || math.IsInf(*p, 0) {
		return nil
	}
	v := math.Round(*p*1000) / 1000
	return &v
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
