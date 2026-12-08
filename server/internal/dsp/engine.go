// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

/*
#include <stdlib.h>
#include "dsp_bridge.h"
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// AudioRate is the WDSP output / Opus rate.
const AudioRate = 48000

// AudioFrameSamples is one 20 ms Opus frame at 48 kHz (per channel).
const AudioFrameSamples = 960

// AudioChannels: RX audio is interleaved stereo (L, R). With RX2 off both
// channels carry RX1; with RX2 on each receiver is placed by its Pan.
const AudioChannels = 2

// AudioFrameLen is one 20 ms frame of interleaved stereo samples.
const AudioFrameLen = AudioFrameSamples * AudioChannels

// RX2Source is the second receiver's IQ ring (hl2.IQRing satisfies it).
type RX2Source interface {
	IQSource
	Len() int // complex samples queued
	Reset()
}

// IQSource delivers RX IQ blocks (hl2.IQRing satisfies it).
type IQSource interface {
	PopExact(dst []float64) bool
	Notify() <-chan struct{}
}

// IQSink receives TX IQ at 48 kHz (hl2.IQRing satisfies it).
type IQSink interface {
	Push(iq []float64)
	Len() int
}

// DefaultHL2CalOffsetDb is the antenna-referred dBm offset for a real
// Hermes-Lite 2 at 0 dB LNA (matching Thetis/Zeus: 0.98 dB at +19 dB LNA).
const DefaultHL2CalOffsetDb = 19.98

// DefaultSimCalOffsetDb matches the built-in simulator's -10 dBFS full scale.
const DefaultSimCalOffsetDb = -10.0

// Pre-NBP IF/audio spectrum: symmetric around the carrier, ±6 kHz, wider
// when the RX filter reaches further (IFHalfSpanHz).
const (
	IFFFTSize       = 16384
	IFPixels        = 512
	IFMinHalfSpanHz = 6000.0
	IFMaxHalfSpanHz = 24000.0
)

// IFHalfSpanHz is the half width of the IF spectrum for an RX filter (baseband
// Hz, signed): ±6 kHz, or the filter edge plus 500 Hz rounded up to 1 kHz.
func IFHalfSpanHz(filterLow, filterHigh float64) float64 {
	edge := math.Max(math.Abs(filterLow), math.Abs(filterHigh))
	half := math.Ceil((edge+500)/1000) * 1000
	return math.Min(IFMaxHalfSpanHz, math.Max(IFMinHalfSpanHz, half))
}

// Config sizes the engine. Zero values take the defaults noted.
type Config struct {
	RxRate       int     // IQ rate from the radio (default 192000)
	RxInSize     int     // complex samples per RX block (default 256 * RxRate/48000)
	RxDspSize    int     // default 2048
	TxInSize     int     // mic samples per TX block (default 512)
	TxDspSize    int     // default 2048 (at 96 kHz)
	TxOutRate    int     // TX IQ rate to the radio (default 48000, Protocol 1)
	FFTSize      int     // analyzer FFT (default 16384)
	MaxFFTSize   int     // analyzer allocation (default 65536)
	Pixels       int     // spectrum width (default 1024)
	FPS          int     // analyzer frame rate (default 30)
	ClipFraction float64 // per-edge clip (default 0.04)
	// CalOffsetDb converts WDSP dBFS to dBm at 0 dB LNA (S-meter and
	// spectrum). When CalOffsetSet is false and CalOffsetDb is 0, defaults
	// to DefaultSimCalOffsetDb (-10) for unit-test/simulator compatibility.
	CalOffsetDb  float64
	CalOffsetSet bool
	// MinDb / MaxDb bound the uint8 spectrum quantisation.
	MinDb float64 // default -170 dBm (sim) / -145 dBm (real HL2)
	MaxDb float64 // default -20 dBm (sim) / +5 dBm (real HL2)
	// ConjugateSpectrum negates Q before the analyzer only.
	ConjugateSpectrum *bool
	RNNoiseModel      string // optional path for NR3
	RxChannel         int    // WDSP channel ids (default 0 / 1 / 2)
	TxChannel         int
	Rx2Channel        int
	Disp              int
	IFDisp            int // analyzer id for -2..+7 kHz IF spectrum (0 = auto Disp+1, <0 = disabled)
	IFPixels          int // IF spectrum width (default IFPixels)
	IFFPS             int // IF spectrum rate (default 25)
	// RetuneDelayS is how long after a retune the radio's IQ starts carrying
	// the new frequency (command to the radio, its pipeline, packets in
	// flight): spectrum frames take their frequency label from the samples
	// they were computed from. 0 = default 5 ms, negative = none (tests that
	// feed IQ straight into the engine).
	RetuneDelayS float64
}

// ClipFractionOrDefault returns the per-edge analyzer clip in effect.
func (c Config) ClipFractionOrDefault() float64 {
	if c.ClipFraction == 0 {
		return 0.04
	}
	return c.ClipFraction
}

func (c *Config) defaults() {
	if c.RxRate == 0 {
		c.RxRate = 192000
	}
	if c.RxInSize == 0 {
		c.RxInSize = 256 * c.RxRate / AudioRate
	}
	if c.RxDspSize == 0 {
		c.RxDspSize = 2048
	}
	if c.TxInSize == 0 {
		c.TxInSize = 512
	}
	if c.TxDspSize == 0 {
		c.TxDspSize = 2048
	}
	if c.TxOutRate == 0 {
		c.TxOutRate = 48000
	}
	if c.FFTSize == 0 {
		c.FFTSize = 16384
	}
	if c.MaxFFTSize == 0 {
		c.MaxFFTSize = 65536
	}
	if c.Pixels == 0 {
		c.Pixels = 1024
	}
	if c.FPS == 0 {
		c.FPS = 30
	}
	if c.ClipFraction == 0 {
		c.ClipFraction = 0.04
	}
	if !c.CalOffsetSet && c.CalOffsetDb == 0 {
		c.CalOffsetDb = DefaultSimCalOffsetDb
	}
	if c.MinDb == 0 && c.MaxDb == 0 {
		c.MinDb, c.MaxDb = -170, -20
	}
	if c.ConjugateSpectrum == nil {
		f := false
		c.ConjugateSpectrum = &f
	}
	if c.TxChannel == 0 && c.RxChannel == 0 {
		c.TxChannel = 1
	}
	if c.Rx2Channel == 0 {
		c.Rx2Channel = max(c.RxChannel, c.TxChannel) + 1
	}
	if c.IFDisp == 0 {
		c.IFDisp = c.Disp + 1
	}
	if c.IFPixels == 0 {
		c.IFPixels = IFPixels
	}
	if c.IFFPS == 0 {
		c.IFFPS = 25
	}
}

// SpectrumFrame is one analyzer output, already quantised to uint8.
type SpectrumFrame struct {
	Seq           uint16
	CenterHz      float64 // NCO frequency the samples were taken at
	SpanHz        float64 // visible span after edge clipping
	NoiseFloorDbm float32
	MinDb, MaxDb  float32
	Pan, Wf       []uint8
	TX            bool
	IF            bool // true for the -2..+7 kHz pre-NBP IF spectrum
	// PanDbm holds the calibrated values behind Pan (for tests / meters).
	PanDbm []float32
}

// Meters is a snapshot of RXA / TXA meters (dB; -400 when a stage is off).
type Meters struct {
	SdBm, SPeakdBm float64 // calibrated S-meter (average / peak)
	ADCPk, AGCGain float64
	MicPk, MicAv   float64
	EqPk           float64
	LvlrPk         float64
	LvlrGain       float64
	CFCPk          float64
	CFCGain        float64
	CompPk         float64
	ALCPk          float64
	ALCGain        float64
	OutPk, OutAv   float64
	// RX2 S-meter (calibrated dBm; -200 while RX2 is off).
	Rx2SdBm, Rx2SPeakdBm float64
}

// Engine runs WDSP on one locked OS thread.
type Engine struct {
	cfg Config
	rx  IQSource
	tx  IQSink

	mu         sync.Mutex
	rxs        RxSettings
	txs        TxSettings
	notches    []Notch
	centerHz   float64
	lnaDb      float64
	view       SpectrumView
	masterAFDb float64
	masterMute bool
	mox        atomic.Bool
	meters     Meters
	rx2        RX2Source
	rx2s       RxSettings
	rx2On      atomic.Bool

	txLvMu sync.Mutex
	txLv   txAccum // TX levels since the last TakeTxLevels (TX log)

	cmds       chan func()
	audio      *FloatRing // 48 kHz mono RX audio
	mic        *FloatRing // 48 kHz mono mic in
	spectrum   chan *SpectrumFrame
	ifSpectrum chan *SpectrumFrame

	running atomic.Bool
	ready   chan struct{}
	done    chan struct{}
	errs    atomic.Uint64

	// DSP-thread-only state
	inBuf, scratch, specBuf, outBuf []float64
	txIn, txOut                     []float64
	micBlock                        []float32
	frame                           []float32
	frameN                          int
	pan, wf                         []float32
	ifBins                          []float32
	ifSeq                           uint16
	lastIFPos                       int64 // rxPos of the last IF frame
	appliedRx                       [2]RxSettings
	hasAppliedRx                    [2]bool
	appliedTx                       TxSettings
	hasAppliedTx                    bool
	settle                          int
	labelCenter                     float64
	labelBase                       float64                   // frequency before the oldest pending retune
	decTap                          atomic.Pointer[FloatRing] // CW tone levels for the decoder (CW modes, RX only)
	decLevel                        [1]float32
	rxPos                           int64        // RX samples processed (DSP thread)
	centerMarks                     []centerMark // retunes not yet behind every FFT window
	viewOffHz, viewSpanHz           float64      // applied spectrum window (DSP thread)
	appliedView                     SpectrumView
	avgPending                      bool // restore averaging after the first trusted frame
	avgOff                          bool // averaging paused while tuning (bins would blend two frequencies)
	ifAvgOff                        bool // the same for the IF spectrum (its own, longer window)
	seq                             uint16
	gate                            *noiseGate
	mon                             *FloatRing
	appliedTxOn                     bool
	rx2Open, rx2Active              bool // RX2 channel opened / running (DSP thread)
	in2, scratch2, out2             []float64
	rx2Underruns                    atomic.Uint64

	// PureSignal (ps.go)
	psFb, psRef       RX2Source
	pss               PSSettings
	psInfo            PSInfo
	psApplied, psAuto bool // DSP thread
	psTx, psRx        []float64
	psPeak            float64
	psPeakT           time.Time
	psBlocks          atomic.Uint64
	psDisp            *psDispBuf
}

// NewEngine prepares an engine reading IQ from rx and writing TX IQ to tx
// (tx may be nil for RX-only use).
func NewEngine(cfg Config, rx IQSource, tx IQSink) (*Engine, error) {
	cfg.defaults()
	if rx == nil {
		return nil, errors.New("dsp: RX source required")
	}
	if cfg.RxRate%AudioRate != 0 || cfg.RxInSize*AudioRate%cfg.RxRate != 0 {
		return nil, fmt.Errorf("dsp: RX rate %d / block %d do not give whole 48 kHz blocks", cfg.RxRate, cfg.RxInSize)
	}
	e := &Engine{
		cfg: cfg, rx: rx, tx: tx,
		rxs:        DefaultRxSettings(),
		rx2s:       DefaultRx2Settings(),
		txs:        DefaultTxSettings(),
		pss:        DefaultPSSettings(),
		psInfo:     PSInfo{State: "off"},
		view:       SpectrumView{Zoom: 1},
		cmds:       make(chan func(), 256),
		audio:      NewFloatRing(AudioRate * AudioChannels), // 1 s
		mic:        NewFloatRing(AudioRate / 4),
		mon:        NewFloatRing(AudioRate / 4),
		spectrum:   make(chan *SpectrumFrame, 4),
		ifSpectrum: make(chan *SpectrumFrame, 1),
		ready:      make(chan struct{}),
		done:       make(chan struct{}),
	}
	outSize := cfg.RxInSize * AudioRate / cfg.RxRate
	e.inBuf = make([]float64, 2*cfg.RxInSize)
	e.scratch = make([]float64, 2*cfg.RxInSize)
	e.specBuf = make([]float64, 2*cfg.RxInSize)
	e.outBuf = make([]float64, 2*outSize)
	txOutSize := cfg.TxInSize * cfg.TxOutRate / AudioRate
	e.txIn = make([]float64, 2*cfg.TxInSize)
	e.txOut = make([]float64, 2*txOutSize)
	e.micBlock = make([]float32, cfg.TxInSize)
	e.frame = make([]float32, AudioFrameLen)
	e.in2 = make([]float64, 2*cfg.RxInSize)
	e.scratch2 = make([]float64, 2*cfg.RxInSize)
	e.out2 = make([]float64, 2*outSize)
	e.pan = make([]float32, cfg.Pixels)
	e.wf = make([]float32, cfg.Pixels)
	e.ifBins = make([]float32, IFFFTSize)
	e.gate = newNoiseGate(AudioRate)
	e.meters = Meters{SdBm: -200, SPeakdBm: -200, Rx2SdBm: -200, Rx2SPeakdBm: -200}
	e.meters.clearTx()
	return e, nil
}

// clearTx sets the TX meters to "no reading" (-400, as WDSP's flushed
// meters say): between transmissions, and from keying until the first TX
// reading, nothing left over from the last transmission shows.
func (m *Meters) clearTx() {
	m.MicPk, m.MicAv, m.EqPk, m.LvlrPk, m.LvlrGain, m.CFCPk = -400, -400, -400, -400, -400, -400
	m.CFCGain, m.CompPk, m.ALCPk, m.ALCGain, m.OutPk, m.OutAv = -400, -400, -400, -400, -400, -400
}

// Config returns the effective configuration.
func (e *Engine) Config() Config { return e.cfg }

// Audio is the RX audio output: 48 kHz interleaved stereo float32, pushed
// in AudioFrameLen (20 ms) frames.
func (e *Engine) Audio() *FloatRing { return e.audio }

// AttachRX2 sets the second receiver's IQ source. Call it before Run: the
// RX2 WDSP channel is opened at start-up (idle until EnableRX2), so turning
// RX2 on never plans FFTs on the running DSP thread.
func (e *Engine) AttachRX2(src RX2Source) { e.rx2 = src }

// EnableRX2 starts or stops the second receiver.
func (e *Engine) EnableRX2(on bool) {
	e.rx2On.Store(on)
	if e.running.Load() {
		e.post(e.applyRX2State)
	}
}

// RX2Enabled reports whether RX2 is on.
func (e *Engine) RX2Enabled() bool { return e.rx2On.Load() }

// Rx2Settings returns a copy of the RX2 settings.
func (e *Engine) Rx2Settings() RxSettings { e.mu.Lock(); defer e.mu.Unlock(); return e.rx2s }

// UpdateRx2 changes RX2 settings and applies them on the DSP thread.
func (e *Engine) UpdateRx2(fn func(*RxSettings)) {
	e.mu.Lock()
	fn(&e.rx2s)
	e.rx2s.CTUNShiftHz = 0 // RX2 is tuned by its own DDC
	s := e.rx2s
	e.mu.Unlock()
	if e.running.Load() {
		e.post(func() {
			if e.rx2Open {
				e.applyRxCh(C.int(e.cfg.Rx2Channel), s)
			}
		})
	}
}

// RX2Underruns counts RX2 blocks replaced by silence (RX2 IQ late).
func (e *Engine) RX2Underruns() uint64 { return e.rx2Underruns.Load() }

// PushMic feeds 48 kHz mono mic audio (from WebRTC) into the TX chain.
func (e *Engine) PushMic(x []float32) { e.mic.Push(x) }

// Spectrum delivers quantised analyzer frames (latest wins when slow).
func (e *Engine) Spectrum() <-chan *SpectrumFrame { return e.spectrum }

// IFSpectrum delivers quantised pre-NBP IF spectrum frames, symmetric around
// the carrier (SpanHz wide, see IFHalfSpanHz).
func (e *Engine) IFSpectrum() <-chan *SpectrumFrame { return e.ifSpectrum }

// SetCalOffset updates the antenna-referred S-meter / spectrum offset live.
func (e *Engine) SetCalOffset(db float64) {
	e.mu.Lock()
	e.cfg.CalOffsetDb = db
	e.cfg.CalOffsetSet = true
	e.mu.Unlock()
}

// SetMasterAF sets the master receive audio gain (dB, -40..+20) and mute.
func (e *Engine) SetMasterAF(db float64, mute bool) {
	if math.IsNaN(db) {
		db = 0
	}
	db = min(max(db, -40), 20)
	e.mu.Lock()
	e.masterAFDb = db
	e.masterMute = mute
	e.mu.Unlock()
}

// CalOffset returns the current S-meter / spectrum offset safely.
func (e *Engine) CalOffset() float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg.CalOffsetDb
}

// Ready is closed once the WDSP channels are open.
func (e *Engine) Ready() <-chan struct{} { return e.ready }

// Errors counts fexchange0 errors.
func (e *Engine) Errors() uint64 { return e.errs.Load() }

// Meters returns the latest meter snapshot (refreshed at 20 Hz).
func (e *Engine) Meters() Meters { e.mu.Lock(); defer e.mu.Unlock(); return e.meters }

// TxLevels are what the DSP thread measured on the TX path since the last
// TakeTxLevels: the microphone audio as it came from the browser (before
// the mic gain), the IQ envelope WDSP handed on to the radio (before the
// drive scalar), and how many TX blocks carried microphone audio or had to
// be filled with silence because none had arrived (gaps on the air).
// Levels are linear, full scale 1.0.
type TxLevels struct {
	MicPeak, MicRMS         float64
	OutPeak, OutRMS         float64
	MicSamples, OutSamples  int // what the RMS values cover
	MicBlocks, SilentBlocks int
}

type txAccum struct {
	micPk, micSq, outPk, outSq float64
	micN, outN                 int
	micBlocks, silentBlocks    int
}

// TakeTxLevels returns the TX levels measured since the previous call and
// starts over.
func (e *Engine) TakeTxLevels() TxLevels {
	e.txLvMu.Lock()
	a := e.txLv
	e.txLv = txAccum{}
	e.txLvMu.Unlock()
	l := TxLevels{MicPeak: a.micPk, OutPeak: a.outPk, MicSamples: a.micN, OutSamples: a.outN,
		MicBlocks: a.micBlocks, SilentBlocks: a.silentBlocks}
	if a.micN > 0 {
		l.MicRMS = math.Sqrt(a.micSq / float64(a.micN))
	}
	if a.outN > 0 {
		l.OutRMS = math.Sqrt(a.outSq / float64(a.outN))
	}
	return l
}

// noteTxBlock adds one TX block to the levels (DSP thread).
func (e *Engine) noteTxBlock(mic []float32, haveMic, countGaps bool, out []float64) {
	var micPk, micSq float64
	if haveMic {
		for _, v := range mic {
			x := float64(v)
			micPk = max(micPk, math.Abs(x))
			micSq += x * x
		}
	}
	var outPk2, outSq float64
	for j := 0; j+1 < len(out); j += 2 {
		p := out[j]*out[j] + out[j+1]*out[j+1]
		outPk2 = max(outPk2, p)
		outSq += p
	}
	e.txLvMu.Lock()
	a := &e.txLv
	if haveMic {
		a.micPk = max(a.micPk, micPk)
		a.micSq += micSq
		a.micN += len(mic)
		a.micBlocks++
	} else if countGaps {
		a.silentBlocks++
	}
	a.outPk = max(a.outPk, math.Sqrt(outPk2))
	a.outSq += outSq
	a.outN += len(out) / 2
	e.txLvMu.Unlock()
}

// RxSettings / TxSettings return copies of the current state.
func (e *Engine) RxSettings() RxSettings { e.mu.Lock(); defer e.mu.Unlock(); return e.rxs }
func (e *Engine) TxSettings() TxSettings { e.mu.Lock(); defer e.mu.Unlock(); return e.txs }

// post runs fn on the DSP thread (dropped if the queue is full is never
// acceptable for settings, so post blocks briefly instead).
func (e *Engine) post(fn func()) {
	select {
	case e.cmds <- fn:
	case <-e.done:
	}
}

// Sync runs fn on the DSP thread and waits for it.
func (e *Engine) Sync(fn func()) {
	if !e.running.Load() {
		fn()
		return
	}
	d := make(chan struct{})
	e.post(func() { fn(); close(d) })
	select {
	case <-d:
	case <-e.done:
	}
}

// UpdateRx changes RX settings and applies them on the DSP thread.
func (e *Engine) UpdateRx(fn func(*RxSettings)) {
	e.mu.Lock()
	fn(&e.rxs)
	s := e.rxs
	e.mu.Unlock()
	if e.running.Load() {
		e.post(func() { e.applyRx(s) })
	}
}

// UpdateTx changes TX settings and applies them on the DSP thread.
func (e *Engine) UpdateTx(fn func(*TxSettings)) {
	e.mu.Lock()
	fn(&e.txs)
	s := e.txs
	e.mu.Unlock()
	if e.running.Load() {
		e.post(func() { e.applyTx(s) })
	}
}

// SetRxMode switches mode and resets the passband to the mode default.
func (e *Engine) SetRxMode(m Mode) {
	e.UpdateRx(func(s *RxSettings) {
		s.Mode = m
		s.FilterLow, s.FilterHigh = DefaultFilter(m, s.CWPitch)
	})
}

// SetNotches replaces the manual notch list (absolute RF Hz).
func (e *Engine) SetNotches(n []Notch) {
	e.mu.Lock()
	e.notches = append([]Notch(nil), n...)
	e.mu.Unlock()
	if e.running.Load() {
		e.post(e.applyNotches)
	}
}

// SetCenterHz tells the engine the NCO frequency of the IQ it receives.
// Spectrum frames are labelled with it; frames that could straddle a
// retune are suppressed (no smearing).
func (e *Engine) SetCenterHz(hz float64) {
	e.mu.Lock()
	e.centerHz = hz
	e.mu.Unlock()
	if e.running.Load() {
		e.post(e.applyCenter)
	}
}

// ResetSpectrum restarts the display averaging and drops frames until fresh
// IQ fills the FFT: used when the stream resumes after a pause, so the first
// frames carry nothing from before it.
func (e *Engine) ResetSpectrum() {
	if e.running.Load() {
		e.post(func() { e.resetAnalyzer(e.inFlight()) })
	}
}

// SetLNAGain informs the engine of the radio LNA gain so the S-meter and
// spectrum show antenna-referred dBm.
func (e *Engine) SetLNAGain(db float64) { e.mu.Lock(); e.lnaDb = db; e.mu.Unlock() }

// SetMOX switches the TX channel on or off. RX keeps running (duplex).
func (e *Engine) SetMOX(on bool) {
	e.mox.Store(on)
	if !on {
		e.mic.Reset()
	}
	if e.running.Load() {
		e.post(e.applyMOX)
	}
}

// MOX reports the engine's TX state.
func (e *Engine) MOX() bool { return e.mox.Load() }

// LoadRNNoiseModel loads an NR3 model file (once, process-wide).
func LoadRNNoiseModel(path string) error {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	if C.RNNRloadModel(cs) == 0 {
		return fmt.Errorf("dsp: RNNoise model %q rejected", path)
	}
	return nil
}

// Run opens the WDSP channels and processes until ctx ends. It must be the
// only Run call per process (WDSP channel ids are global).
func (e *Engine) Run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(e.done)

	cfg := e.cfg
	C.dsp_open_rx(C.int(cfg.RxChannel), C.int(cfg.RxInSize), C.int(cfg.RxDspSize), C.int(cfg.RxRate), AudioRate)
	defer C.dsp_close_rx(C.int(cfg.RxChannel))
	if e.rx2 != nil {
		C.dsp_open_rx(C.int(cfg.Rx2Channel), C.int(cfg.RxInSize), C.int(cfg.RxDspSize), C.int(cfg.RxRate), AudioRate)
		defer C.dsp_close_rx(C.int(cfg.Rx2Channel))
		e.rx2Open = true
	}
	C.dsp_open_tx(C.int(cfg.TxChannel), C.int(cfg.TxInSize), C.int(cfg.TxDspSize), AudioRate, C.int(cfg.TxOutRate))
	defer C.dsp_close_tx(C.int(cfg.TxChannel))
	e.openPS()
	if rc := C.dsp_create_analyzer(C.int(cfg.Disp), C.int(cfg.MaxFFTSize)); rc != 0 {
		return fmt.Errorf("dsp: XCreateAnalyzer failed (%d)", int(rc))
	}
	defer C.dsp_destroy_analyzer(C.int(cfg.Disp))
	e.applyView()
	// pan: positive peak, fast log-recursive; waterfall: slower average.
	C.dsp_set_display_averaging(C.int(cfg.Disp), 0, 0, 3, panTau, C.int(cfg.FPS))
	C.dsp_set_display_averaging(C.int(cfg.Disp), 1, 0, 3, wfTau, C.int(cfg.FPS))
	if cfg.IFDisp >= 0 {
		if rc := C.dsp_create_analyzer(C.int(cfg.IFDisp), C.int(IFFFTSize)); rc != 0 {
			return fmt.Errorf("dsp: XCreateAnalyzer(IF) failed (%d)", int(rc))
		}
		defer C.dsp_destroy_analyzer(C.int(cfg.IFDisp))
		C.dsp_configure_if_analyzer(C.int(cfg.IFDisp), C.int(cfg.RxRate), C.int(cfg.RxInSize),
			C.int(IFFFTSize), C.int(cfg.IFFPS), 0, 0.1)
	}
	if cfg.RNNoiseModel != "" {
		_ = LoadRNNoiseModel(cfg.RNNoiseModel)
	}

	e.mu.Lock()
	rs, ts, r2 := e.rxs, e.txs, e.rx2s
	e.mu.Unlock()
	e.applyRx(rs)
	if e.rx2Open {
		e.applyRxCh(C.int(cfg.Rx2Channel), r2)
	}
	e.applyTx(ts)
	e.applyNotches()
	e.applyCenter()
	C.SetChannelState(C.int(cfg.RxChannel), 1, 0)
	e.applyRX2State()
	e.applyMOX()
	e.applyPS()
	C.dsp_trim_heap()

	e.running.Store(true)
	close(e.ready)
	defer e.running.Store(false)

	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	lastMeters := time.Now()
	for {
		select {
		case <-ctx.Done():
			// Drain pending commands so Sync callers return.
			for {
				select {
				case fn := <-e.cmds:
					fn()
				default:
					return nil
				}
			}
		case fn := <-e.cmds:
			fn()
		case <-e.rx.Notify():
		case <-e.mic.Notify():
		case <-tick.C:
		}
		for i := 0; i < 16; i++ { // apply queued settings between blocks
			select {
			case fn := <-e.cmds:
				fn()
				continue
			default:
			}
			break
		}
		e.pumpRx()
		e.pumpTx()
		e.pumpPS()
		if time.Since(lastMeters) >= 50*time.Millisecond {
			e.readMeters()
			e.readPS()
			lastMeters = time.Now()
		}
	}
}

// --- RX --------------------------------------------------------------------

func (e *Engine) pumpRx() {
	cfg := &e.cfg
	for e.rx.PopExact(e.inBuf) {
		e.mu.Lock()
		rs := e.rxs
		mGainDb, mMute := e.masterAFDb, e.masterMute
		e.mu.Unlock()
		rc := C.dsp_process_rx_block(C.int(cfg.RxChannel), C.int(cfg.Disp), C.int(cfg.IFDisp),
			(*C.double)(unsafe.Pointer(&e.inBuf[0])), C.int(cfg.RxInSize),
			(*C.double)(unsafe.Pointer(&e.scratch[0])), (*C.double)(unsafe.Pointer(&e.specBuf[0])),
			b2i(rs.NB), b2i(rs.NB2), 1, b2i(*cfg.ConjugateSpectrum),
			(*C.double)(unsafe.Pointer(&e.outBuf[0])))
		if rc != 0 {
			e.errs.Add(1)
		}
		if e.settle > 0 {
			e.settle -= cfg.RxInSize
		}
		e.rxPos += int64(cfg.RxInSize)
		if tap := e.decTap.Load(); tap != nil && !e.mox.Load() && (rs.Mode == ModeCWU || rs.Mode == ModeCWL) {
			e.decLevel[0] = float32(e.cwToneDb(rs))
			tap.Push(e.decLevel[:]) // never blocks: the ring drops the oldest
		}
		var r2 *RxSettings
		if e.rx2Active {
			s2 := e.pumpRx2()
			r2 = &s2
		}
		e.emitAudio(rs, r2, mGainDb, mMute)
		e.pollSpectrum()
		e.pollIFSpectrum(rs)
	}
	// DDC1 also streams while PureSignal runs 4 receivers with RX2 off
	if !e.rx2Active && e.rx2 != nil && e.rx2.Len() > 0 {
		e.rx2.Reset()
	}
}

// pumpRx2 processes one RX2 block in lockstep with the RX1 block just
// processed (both DDCs arrive in the same EP6 packets). A late block is
// replaced by silence; a backlog (after a stall) is trimmed so RX2 stays
// within one block of RX1.
func (e *Engine) pumpRx2() RxSettings {
	cfg := &e.cfg
	e.mu.Lock()
	s2 := e.rx2s
	e.mu.Unlock()
	for e.rx2.Len() > 3*cfg.RxInSize {
		e.rx2.PopExact(e.in2)
	}
	if !e.rx2.PopExact(e.in2) {
		e.rx2Underruns.Add(1)
		clear(e.out2)
		return s2
	}
	rc := C.dsp_process_rx_block(C.int(cfg.Rx2Channel), C.int(cfg.Disp), -1,
		(*C.double)(unsafe.Pointer(&e.in2[0])), C.int(cfg.RxInSize),
		(*C.double)(unsafe.Pointer(&e.scratch2[0])), (*C.double)(unsafe.Pointer(&e.scratch2[0])),
		b2i(s2.NB), b2i(s2.NB2), 0, 0,
		(*C.double)(unsafe.Pointer(&e.out2[0])))
	if rc != 0 {
		e.errs.Add(1)
	}
	return s2
}

// applyRX2State starts / stops the RX2 channel (DSP thread).
func (e *Engine) applyRX2State() {
	on := e.rx2On.Load() && e.rx2Open
	if on == e.rx2Active {
		return
	}
	ch := C.int(e.cfg.Rx2Channel)
	if on {
		e.rx2.Reset()
		C.SetChannelState(ch, 1, 0)
	} else {
		C.SetChannelState(ch, 0, 1)
		e.mu.Lock()
		e.meters.Rx2SdBm, e.meters.Rx2SPeakdBm = -200, -200
		e.mu.Unlock()
	}
	e.rx2Active = on
}

// panGains maps pan 0 (left) .. 0.5 (centre) .. 1 (right) to channel
// gains that keep the centre at full level on both sides.
func panGains(p float64) (l, r float64) {
	p = min(max(p, 0), 1)
	return min(1, 2*(1-p)), min(1, 2*p)
}

// outGains is a receiver's left / right gain: its Out choice, else its Pan
// while RX2 runs (stereo), else both channels.
func outGains(out string, pan float64, stereo bool) (l, r float64) {
	switch out {
	case "L":
		return 1, 0
	case "R":
		return 0, 1
	case "LR":
		return 1, 1
	}
	if stereo {
		return panGains(pan)
	}
	return 1, 1
}

func (e *Engine) emitAudio(rs RxSettings, r2 *RxSettings, masterAFDb float64, masterMute bool) {
	n := len(e.outBuf) / 2
	mox := e.mox.Load()
	mg := 1.0
	if masterMute {
		mg = 0
	} else if masterAFDb != 0 {
		mg = math.Pow(10, masterAFDb/20)
	}
	g1 := mg
	if rs.Mute || (rs.MuteOnTx && mox) {
		g1 = 0
	}
	l1, r1 := outGains(rs.Out, rs.Pan, r2 != nil)
	var l2, rr2 float64
	if r2 != nil && !(r2.Mute || (r2.MuteOnTx && mox)) {
		l2, rr2 = outGains(r2.Out, r2.Pan, true)
		l2, rr2 = l2*mg, rr2*mg
	}
	l1, r1 = l1*g1, r1*g1
	var mon [64]float32
	for i := 0; i < n; {
		var monN int
		if mox {
			monN = e.mon.Pop(mon[:min(len(mon), n-i)])
		}
		chunk := max(monN, min(len(mon), n-i))
		for j := 0; j < chunk; j++ {
			k := i + j
			a := 0.5 * (e.outBuf[2*k] + e.outBuf[2*k+1])
			vl, vr := a*l1, a*r1
			if r2 != nil {
				b := 0.5 * (e.out2[2*k] + e.out2[2*k+1])
				vl += b * l2
				vr += b * rr2
			}
			if j < monN {
				vl += float64(mon[j])
				vr += float64(mon[j])
			}
			e.frame[e.frameN] = softLimit32(vl)
			e.frame[e.frameN+1] = softLimit32(vr)
			e.frameN += 2
			if e.frameN == AudioFrameLen {
				e.audio.Push(e.frame)
				e.frameN = 0
			}
		}
		i += chunk
	}
}

// softLimit32 passes [-0.85, 0.85] linearly and smoothly saturates higher
// peaks into [-0.98, 0.98] so positive AF gain never hard-clips Opus.
func softLimit32(v float64) float32 {
	const knee = 0.85
	const head = 0.13 // 0.85 + 0.13 = 0.98 max
	if v > knee {
		return float32(knee + head*math.Tanh((v-knee)/head))
	}
	if v < -knee {
		return float32(-knee + head*math.Tanh((v+knee)/head))
	}
	return float32(v)
}

func (e *Engine) pollSpectrum() {
	cfg := &e.cfg
	rc := C.dsp_get_spectrum_frame(C.int(cfg.Disp), (*C.float)(unsafe.Pointer(&e.pan[0])), (*C.float)(unsafe.Pointer(&e.wf[0])))
	if rc&1 == 0 || e.settle > 0 {
		return
	}
	if e.avgPending {
		e.avgPending = false
		C.dsp_set_display_tau(C.int(cfg.Disp), 0, panTau, C.int(cfg.FPS))
		C.dsp_set_display_tau(C.int(cfg.Disp), 1, wfTau, C.int(cfg.FPS))
		if cfg.IFDisp >= 0 && !e.ifAvgOff {
			C.dsp_set_display_tau(C.int(cfg.IFDisp), 0, ifTau, C.int(cfg.IFFPS))
		}
	}
	shift := e.windowShiftHz(int64(cfg.FFTSize))
	wfOK := shift < 1.5*e.viewSpanHz/float64(cfg.Pixels) // allow single small scroll notches while holding fast-drag FFT smear
	if shift == 0 && e.avgOff {                          // tuning has stopped: average again from this frame on
		e.avgOff, e.avgPending = false, true
	}
	e.mu.Lock()
	offset := cfg.CalOffsetDb - e.lnaDb
	e.mu.Unlock()
	f := &SpectrumFrame{
		Seq: e.seq, CenterHz: e.centerAt(e.rxPos-e.specLag()) + e.viewOffHz, SpanHz: e.viewSpanHz,
		MinDb: float32(cfg.MinDb), MaxDb: float32(cfg.MaxDb), TX: e.mox.Load(),
		Pan: make([]uint8, cfg.Pixels), PanDbm: make([]float32, cfg.Pixels),
	}
	if wfOK {
		f.Wf = make([]uint8, cfg.Pixels)
	}
	e.seq++
	scale := 255 / (cfg.MaxDb - cfg.MinDb)
	var hist [256]int
	for i := 0; i < cfg.Pixels; i++ {
		p := float64(e.pan[i]) + offset
		f.PanDbm[i] = float32(p)
		q := quant(p, cfg.MinDb, scale)
		f.Pan[i] = q
		hist[q]++
		switch {
		case f.Wf == nil:
		case rc&2 != 0:
			f.Wf[i] = quant(float64(e.wf[i])+offset, cfg.MinDb, scale)
		default:
			f.Wf[i] = q
		}
	}
	// Noise floor: 20th percentile of the panadapter.
	acc, target := 0, cfg.Pixels/5
	for v := 0; v < 256; v++ {
		acc += hist[v]
		if acc >= target {
			f.NoiseFloorDbm = float32(cfg.MinDb + float64(v)/scale)
			break
		}
	}
	select {
	case e.spectrum <- f:
	default: // consumer slow: drop the oldest, keep the newest
		select {
		case <-e.spectrum:
		default:
		}
		select {
		case e.spectrum <- f:
		default:
		}
	}
}

func (e *Engine) pollIFSpectrum(rs RxSettings) {
	cfg := &e.cfg
	if cfg.IFDisp < 0 || cfg.IFPixels <= 0 {
		return
	}
	if rc := C.dsp_get_if_pixels(C.int(cfg.IFDisp), (*C.float)(unsafe.Pointer(&e.ifBins[0]))); rc == 0 {
		return
	}
	if e.settle > 0 { // after TX / a jump: the window still holds the old IQ
		return
	}
	// paced by the samples, not the wall clock: IQ that arrives in a burst
	// (catching up after a stall) still yields its frames
	minGap := int64(cfg.RxRate / max(cfg.IFFPS, 1) * 4 / 5)
	if e.lastIFPos > 0 && e.rxPos-e.lastIFPos < minGap {
		return
	}
	half := IFHalfSpanHz(rs.FilterLow, rs.FilterHigh)
	// A window that holds samples from both sides of a retune would show each
	// signal twice: no frame then (the client shifts the last one with the
	// tuning), and the averaging restarts once the window is clean again.
	shift := e.windowShiftHz(IFFFTSize)
	if shift >= 1.5*2*half/float64(cfg.IFPixels) {
		return
	}
	if shift == 0 && e.ifAvgOff {
		e.ifAvgOff = false
		C.dsp_set_display_tau(C.int(cfg.IFDisp), 0, ifTau, C.int(cfg.IFFPS))
	}
	e.lastIFPos = e.rxPos
	e.mu.Lock()
	offset := cfg.CalOffsetDb - e.lnaDb
	e.mu.Unlock()
	center := e.centerAt(e.rxPos - IFFFTSize/2)

	nPix := cfg.IFPixels
	pan := make([]uint8, nPix)
	scale := 255 / (cfg.MaxDb - cfg.MinDb)
	binHz := float64(cfg.RxRate) / float64(IFFFTSize)
	dcBin := float64(IFFFTSize) * 0.5
	var hist [256]int
	for i := 0; i < nPix; i++ {
		a0 := -half + float64(i)*2*half/float64(nPix)
		a1 := -half + float64(i+1)*2*half/float64(nPix)
		// RF order in every mode: in LSB the passband lies left of the carrier
		r0 := rs.CTUNShiftHz + a0
		r1 := rs.CTUNShiftHz + a1
		b0 := int(math.Floor(dcBin + r0/binHz))
		b1 := int(math.Ceil(dcBin + r1/binHz))
		b0 = max(0, min(IFFFTSize-1, b0))
		b1 = max(b0, min(IFFFTSize-1, b1))
		pk := e.ifBins[b0]
		for b := b0 + 1; b <= b1; b++ {
			if e.ifBins[b] > pk {
				pk = e.ifBins[b]
			}
		}
		q := quant(float64(pk)+offset, cfg.MinDb, scale)
		pan[i] = q
		hist[q]++
	}
	nf := float32(cfg.MinDb)
	acc, target := 0, nPix/5
	for v := 0; v < 256; v++ {
		acc += hist[v]
		if acc >= target {
			nf = float32(cfg.MinDb + float64(v)/scale)
			break
		}
	}
	f := &SpectrumFrame{
		Seq: e.ifSeq, CenterHz: center + rs.CTUNShiftHz, SpanHz: 2 * half,
		NoiseFloorDbm: nf, MinDb: float32(cfg.MinDb), MaxDb: float32(cfg.MaxDb),
		Pan: pan, TX: e.mox.Load(), IF: true,
	}
	e.ifSeq++
	select {
	case e.ifSpectrum <- f:
	default:
		select {
		case <-e.ifSpectrum:
		default:
		}
		select {
		case e.ifSpectrum <- f:
		default:
		}
	}
}

func quant(dbm, minDb, scale float64) uint8 {
	v := (dbm - minDb) * scale
	if v <= 0 || math.IsNaN(v) {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// SpectrumView is the panadapter window inside the received IQ band:
// Zoom 1 shows the whole usable span (edges clipped by ClipFraction);
// PanHz moves the window centre relative to the NCO. Zoom only changes
// the analyzer's bin clipping (the FFT size, and so the FFTW plan, stays
// fixed, so a zoom never stalls the DSP thread).
type SpectrumView struct {
	Zoom  float64 `json:"zoom"`
	PanHz float64 `json:"pan_hz"`
}

// MaxZoom bounds the spectrum zoom.
const MaxZoom = 64.0

// FullSpanHz is the usable IQ bandwidth at zoom 1.
func (c Config) FullSpanHz() float64 { return float64(c.RxRate) * (1 - 2*c.ClipFractionOrDefault()) }

// ClampView limits zoom to 1..MaxZoom and keeps the window inside the
// usable band.
func (c Config) ClampView(v SpectrumView) SpectrumView {
	if !(v.Zoom >= 1) {
		v.Zoom = 1
	}
	if v.Zoom > MaxZoom {
		v.Zoom = MaxZoom
	}
	full := c.FullSpanHz()
	maxOff := (full - full/v.Zoom) / 2
	if math.IsNaN(v.PanHz) {
		v.PanHz = 0
	}
	v.PanHz = math.Max(-maxOff, math.Min(maxOff, v.PanHz))
	return v
}

// SetSpectrumView changes the panadapter window and returns the clamped
// view actually applied.
func (e *Engine) SetSpectrumView(v SpectrumView) SpectrumView {
	v = e.cfg.ClampView(v)
	e.mu.Lock()
	e.view = v
	e.mu.Unlock()
	if e.running.Load() {
		e.post(e.applyView)
	}
	return v
}

// SpectrumView returns the current panadapter window.
func (e *Engine) SpectrumView() SpectrumView { e.mu.Lock(); defer e.mu.Unlock(); return e.view }

func (e *Engine) applyView() {
	cfg := &e.cfg
	e.mu.Lock()
	v := e.view
	e.mu.Unlock()
	if v == e.appliedView && e.viewSpanHz > 0 {
		return
	}
	fft := float64(cfg.FFTSize)
	binHz := float64(cfg.RxRate) / fft
	edge := cfg.ClipFractionOrDefault() * fft
	usable := fft - 2*edge
	visible := usable / v.Zoom
	spare := (usable - visible) / 2
	off := v.PanHz / binHz
	lo, hi := edge+spare+off, edge+spare-off
	C.dsp_configure_analyzer(C.int(cfg.Disp), C.int(cfg.RxRate), C.int(cfg.RxInSize), C.int(cfg.FFTSize),
		C.int(cfg.Pixels), C.int(cfg.FPS), C.double(lo), C.double(hi), 0, 0.1)
	e.appliedView = v
	e.viewOffHz = off * binHz
	e.viewSpanHz = visible * binHz
}

func (e *Engine) applyCenter() {
	e.mu.Lock()
	c := e.centerHz
	e.mu.Unlock()
	if c == e.labelCenter && e.seq > 0 {
		return
	}
	prev := e.labelCenter
	e.labelCenter = c
	C.RXANBPSetTuneFrequency(C.int(e.cfg.RxChannel), C.double(c))
	if e.rx2Open {
		C.RXANBPSetTuneFrequency(C.int(e.cfg.Rx2Channel), C.double(c))
	}
	if prev == 0 || math.Abs(c-prev) > e.cfg.FullSpanHz()*0.25 {
		e.resetAnalyzer(e.inFlight()) // frames wait for fresh IQ: they carry the new label at once
		return
	}
	// The samples already queued (and those still on their way from the
	// radio) were taken at the old frequency: a small retune, e.g. dragging
	// the panorama, is labelled from the first sample taken at the new one.
	at := e.rxPos + e.inFlight()
	e.centerMarks = append(e.centerMarks, centerMark{at: at, hz: c})

	// An FFT window (and the log average behind it) holding samples from
	// both sides of a retune shows every signal at its old bin as well:
	// a ghost that travels with the view. While tuning, the averaging
	// pauses and waterfall rows wait until the window has only samples
	// from one frequency (the panadapter keeps updating), see
	// windowShiftHz.
	if !e.avgOff {
		e.avgOff, e.avgPending = true, false
		C.dsp_set_display_tau(C.int(e.cfg.Disp), 0, 0, C.int(e.cfg.FPS))
		C.dsp_set_display_tau(C.int(e.cfg.Disp), 1, 0, C.int(e.cfg.FPS))
	}
	if !e.ifAvgOff && e.cfg.IFDisp >= 0 { // the IF spectrum too, see pollIFSpectrum
		e.ifAvgOff = true
		C.dsp_set_display_tau(C.int(e.cfg.IFDisp), 0, 0, C.int(e.cfg.IFFPS))
	}
}

// retuneMarginS widens the window of samples that may still carry the old
// frequency after a retune.
const retuneMarginS = 0.008

func (e *Engine) retuneMargin() int64 { return int64(retuneMarginS * float64(e.cfg.RxRate)) }

// windowShiftHz is how far the tuning moved within the samples of the
// current spectrum (or IF) FFT window (widened by the margin): the smear a frame
// computed now would carry.
func (e *Engine) windowShiftHz(window int64) float64 {
	m := e.retuneMargin()
	lo, hi := e.rxPos-window-m, e.rxPos+m
	prev, sum := e.labelBase, 0.0
	for _, c := range e.centerMarks {
		if c.at > lo && c.at <= hi {
			sum += math.Abs(c.hz - prev)
		}
		prev = c.hz
	}
	return sum
}

// inFlight is how many samples taken before now are still to reach the
// analyzer: those queued here plus the radio's latency (RetuneDelayS).
func (e *Engine) inFlight() int64 {
	delay := e.cfg.RetuneDelayS
	if delay == 0 {
		delay = 0.005
	}
	n := int64(max(delay, 0) * float64(e.cfg.RxRate))
	if q, ok := e.rx.(interface{ Len() int }); ok {
		n += int64(q.Len())
	}
	return n
}

// centerMark: from sample position at on, the IQ was taken at hz.
type centerMark struct {
	at int64
	hz float64
}

// centerAt is the NCO frequency the samples at position pos were taken at,
// the label of an FFT whose window is centred there (DSP thread). Retunes
// all frames have passed are folded into labelBase.
func (e *Engine) centerAt(pos int64) float64 {
	keep := e.rxPos - int64(max(e.cfg.FFTSize, IFFFTSize)) - e.retuneMargin() // the oldest sample still asked about
	for len(e.centerMarks) > 0 && e.centerMarks[0].at <= keep {
		e.labelBase = e.centerMarks[0].hz
		e.centerMarks = e.centerMarks[1:]
	}
	hz := e.labelBase
	for _, m := range e.centerMarks {
		if m.at > pos {
			break
		}
		hz = m.hz
	}
	return hz
}

// Display averaging time constants (log-recursive, seconds).
const (
	panTau = 0.12
	wfTau  = 0.05
	ifTau  = 0.08 // as dsp_configure_if_analyzer sets it
)

// resetAnalyzer discards frames until one full FFT plus write-ahead of
// fresh samples has passed, so nothing taken before a retune / zoom is
// shown under the new label. Averaging restarts too (old energy would
// smear), but WDSP restarts its log average at -160 dBFS, which would
// paint dark rows for the next frames: the first trusted frame is taken
// unaveraged and the time constants are restored right after it.
func (e *Engine) resetAnalyzer(extra int64) {
	cfg := &e.cfg
	e.settle = cfg.FFTSize + 2*cfg.RxInSize + int(extra)
	e.avgOff = false
	e.ifAvgOff = false                // the IF time constant comes back with avgPending
	e.centerMarks = e.centerMarks[:0] // the frames after the settle carry only fresh IQ
	e.labelBase = e.labelCenter
	C.ResetPixelBuffers(C.int(cfg.Disp))
	C.dsp_set_display_tau(C.int(cfg.Disp), 0, 0, C.int(cfg.FPS))
	C.dsp_set_display_tau(C.int(cfg.Disp), 1, 0, C.int(cfg.FPS))
	if cfg.IFDisp >= 0 {
		C.dsp_set_display_tau(C.int(cfg.IFDisp), 0, 0, C.int(cfg.IFFPS))
	}
	e.avgPending = true
}

// --- TX --------------------------------------------------------------------

func (e *Engine) applyMOX() {
	on := e.mox.Load()
	if on == e.appliedTxOn {
		return
	}
	e.appliedTxOn = on
	e.mu.Lock()
	e.meters.clearTx()
	e.mu.Unlock()
	C.SetPSMox(C.int(e.cfg.TxChannel), b2i(on))
	if on {
		C.SetChannelState(C.int(e.cfg.TxChannel), 1, 0)
	} else {
		// flushed, so the next transmission starts clean (nothing goes to
		// the radio: it is already unkeyed)
		C.dsp_tx_off(C.int(e.cfg.TxChannel), (*C.double)(unsafe.Pointer(&e.txIn[0])), C.int(len(e.txIn)/2),
			(*C.double)(unsafe.Pointer(&e.txOut[0])))
		e.mon.Reset()
		// the RX display averages still hold energy from the TX leak: start
		// over once the IQ taken while keyed (queued, in flight, and the
		// radio's own unkey tail: TX buffer, PTT hang, T/R relay) has passed
		e.resetAnalyzer(e.inFlight() + int64(unkeyTailS*float64(e.cfg.RxRate)))
	}
}

// unkeyTailS is how long the radio may still transmit (and its receiver
// hear the leak) after the unkey reaches it.
const unkeyTailS = 0.060

func (e *Engine) pumpTx() {
	if !e.mox.Load() {
		// Not transmitting: mic audio is discarded so keying starts fresh.
		for e.mic.PopExact(e.micBlock) {
		}
		return
	}
	if e.tx == nil {
		return
	}
	cfg := &e.cfg
	e.mu.Lock()
	ts := e.txs
	e.mu.Unlock()
	eff := ts.Effective()
	generator := ts.Tune || ts.TwoTone || ts.Mode == ModeCWU || ts.Mode == ModeCWL
	// Keep ~3 blocks queued at the radio: produce while below that, using
	// mic audio when available and silence when the mic underruns (the
	// radio must get a continuous stream while keyed).
	target := 3 * len(e.txOut) / 2
	for i := 0; i < 8 && e.tx.Len() < target; i++ {
		have := e.mic.PopExact(e.micBlock)
		if !have && !generator && e.tx.Len() > len(e.txOut)/2 {
			break // radio still has a block; wait for mic audio
		}
		for j := range e.micBlock {
			v := 0.0
			if have {
				v = float64(e.micBlock[j])
			}
			e.txIn[2*j], e.txIn[2*j+1] = v, 0
		}
		if eff.Gate {
			e.gate.process(e.txIn, ts.GateThresholdDb)
		}
		rc := C.dsp_process_tx_block(C.int(cfg.TxChannel), (*C.double)(unsafe.Pointer(&e.txIn[0])),
			(*C.double)(unsafe.Pointer(&e.txOut[0])))
		if rc != 0 {
			e.errs.Add(1)
		}
		e.noteTxBlock(e.micBlock, have, !generator, e.txOut)
		e.tx.Push(e.txOut)
		if ts.Monitor {
			var buf [256]float32
			k := 0
			for j := 0; j < len(e.txOut)/2; j++ {
				buf[k] = float32(e.txOut[2*j] * ts.MonitorGain)
				k++
				if k == len(buf) {
					e.mon.Push(buf[:k])
					k = 0
				}
			}
			e.mon.Push(buf[:k])
		}
	}
}

// --- settings application (DSP thread) ---------------------------------------

func b2i(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (e *Engine) applyRx(s RxSettings) { e.applyRxCh(C.int(e.cfg.RxChannel), s) }

func (e *Engine) applyRxCh(ch C.int, s RxSettings) {
	idx := 0
	if ch != C.int(e.cfg.RxChannel) {
		idx = 1
	}
	prev := e.appliedRx[idx]
	full := !e.hasAppliedRx[idx]

	if full || s.Mode != prev.Mode {
		C.SetRXAMode(ch, C.int(s.Mode))
	}
	if full || s.Mode != prev.Mode || s.FilterLow != prev.FilterLow || s.FilterHigh != prev.FilterHigh {
		C.RXASetPassband(ch, C.double(s.FilterLow), C.double(s.FilterHigh))
		C.SetRXABandpassFreqs(ch, C.double(s.FilterLow), C.double(s.FilterHigh))
	}
	if full || s.CTUNShiftHz != prev.CTUNShiftHz {
		C.SetRXAShiftFreq(ch, C.double(s.CTUNShiftHz))
		C.RXANBPSetShiftFrequency(ch, C.double(s.CTUNShiftHz))
		C.SetRXAShiftRun(ch, b2i(s.CTUNShiftHz != 0))
	}

	if full || s.AGC != prev.AGC || s.AGCHangMs != prev.AGCHangMs || s.AGCDecayMs != prev.AGCDecayMs {
		switch s.AGC {
		case AGCOff, AGCLong, AGCSlow, AGCMed, AGCFast:
			C.SetRXAAGCMode(ch, C.int(s.AGC))
		case AGCCustom:
			C.SetRXAAGCMode(ch, C.int(AGCMed))
			C.SetRXAAGCHang(ch, C.int(s.AGCHangMs))
			C.SetRXAAGCDecay(ch, C.int(s.AGCDecayMs))
			if s.AGCHangMs > 0 {
				C.SetRXAAGCHangThreshold(ch, 0)
			}
		}
	}
	if full || s.AGCFixedGainDb != prev.AGCFixedGainDb {
		C.SetRXAAGCFixed(ch, C.double(s.AGCFixedGainDb))
	}
	if full || s.AGCMaxGainDb != prev.AGCMaxGainDb {
		top := min(max(s.AGCMaxGainDb, 0), 120)
		C.SetRXAAGCTop(ch, C.double(top))
	}
	if full || s.AGCSlope != prev.AGCSlope {
		C.SetRXAAGCSlope(ch, C.int(min(max(s.AGCSlope, 0), 20)*10))
	}

	if full || s.NR != prev.NR {
		C.SetRXAANRRun(ch, b2i(s.NR == NR1))
		C.SetRXAEMNRRun(ch, b2i(s.NR == NR2))
		C.SetRXARNNRRun(ch, b2i(s.NR == NR3))
		C.SetRXASBNRRun(ch, b2i(s.NR == NR4))
		if s.NR == NRNNR {
			C.SetRXANNRModel(ch, C.int(s.NNRModel))
		}
		C.SetRXANNRRun(ch, b2i(s.NR == NRNNR))
	} else if s.NR == NRNNR && s.NNRModel != prev.NNRModel {
		C.SetRXANNRModel(ch, C.int(s.NNRModel))
	}
	if full || s.EMNRGainMethod != prev.EMNRGainMethod {
		C.SetRXAEMNRgainMethod(ch, C.int(s.EMNRGainMethod))
	}
	if full || s.EMNRAERun != prev.EMNRAERun {
		C.SetRXAEMNRaeRun(ch, b2i(s.EMNRAERun))
	}
	if full || s.ANF != prev.ANF {
		C.SetRXAANFRun(ch, b2i(s.ANF))
	}
	if full || s.SNB != prev.SNB {
		C.SetRXASNBARun(ch, b2i(s.SNB))
	}
	if full || s.NBThreshold != prev.NBThreshold {
		C.SetEXTANBThreshold(ch, C.double(s.NBThreshold))
		C.SetEXTNOBThreshold(ch, C.double(s.NBThreshold))
	}
	if full || s.NB != prev.NB {
		C.SetEXTANBRun(ch, b2i(s.NB))
	}
	if full || s.NB2 != prev.NB2 {
		C.SetEXTNOBRun(ch, b2i(s.NB2))
	}

	if full || s.EQ != prev.EQ {
		var eq [11]C.int
		for i := range eq {
			eq[i] = C.int(s.EQ[i])
		}
		C.SetRXAGrphEQ10(ch, &eq[0])
	}
	if full || s.EQEnabled != prev.EQEnabled {
		C.SetRXAEQRun(ch, b2i(s.EQEnabled))
	}
	if full || s.AFGainDb != prev.AFGainDb {
		C.SetRXAPanelGain1(ch, C.double(math.Pow(10, s.AFGainDb/20)))
	}
	if full || s.FMSquelchThresh != prev.FMSquelchThresh {
		C.SetRXAFMSQThreshold(ch, C.double(s.FMSquelchThresh))
	}
	if full || s.Mode != prev.Mode || s.FMSquelch != prev.FMSquelch {
		C.SetRXAFMSQRun(ch, b2i(s.Mode == ModeFM && s.FMSquelch))
	}
	if full || s.NotchesEnabled != prev.NotchesEnabled {
		C.RXANBPSetNotchesRun(ch, b2i(s.NotchesEnabled))
	}

	e.appliedRx[idx] = s
	e.hasAppliedRx[idx] = true
}

func (e *Engine) applyNotches() {
	ch := C.int(e.cfg.RxChannel)
	e.mu.Lock()
	notches := append([]Notch(nil), e.notches...)
	center := e.centerHz
	e.mu.Unlock()
	var n C.int
	C.RXANBPGetNumNotches(ch, &n)
	for i := int(n) - 1; i >= 0; i-- {
		C.RXANBPDeleteNotch(ch, C.int(i))
	}
	C.RXANBPSetTuneFrequency(ch, C.double(center))
	for i, nt := range notches {
		C.RXANBPAddNotch(ch, C.int(i), C.double(nt.FreqHz), C.double(nt.WidthHz), b2i(nt.Active))
	}
}

func (e *Engine) applyTx(s TxSettings) {
	ch := C.int(e.cfg.TxChannel)
	prev := e.appliedTx
	full := !e.hasAppliedTx
	eff := s.Effective()

	if full || s.Mode != prev.Mode {
		C.SetTXAMode(ch, C.int(s.Mode))
	}
	if full || s.Mode != prev.Mode || s.FilterLow != prev.FilterLow || s.FilterHigh != prev.FilterHigh {
		lo, hi := s.FilterLow, s.FilterHigh
		switch {
		case s.Mode.LowerSideband():
			lo, hi = -s.FilterHigh, -s.FilterLow
		case s.Mode == ModeAM || s.Mode == ModeSAM || s.Mode == ModeDSB || s.Mode == ModeFM:
			lo, hi = -s.FilterHigh, s.FilterHigh
		}
		C.SetTXABandpassFreqs(ch, C.double(lo), C.double(hi))
	}
	if full || s.MicGainDb != prev.MicGainDb {
		C.SetTXAPanelGain1(ch, C.double(math.Pow(10, s.MicGainDb/20)))
	}
	if full || eff.PhaseRotator != prev.Effective().PhaseRotator {
		C.SetTXAPHROTRun(ch, b2i(eff.PhaseRotator))
	}

	if full || s.EQ != prev.EQ {
		var eq [11]C.int
		for i := range eq {
			eq[i] = C.int(s.EQ[i])
		}
		C.SetTXAGrphEQ10(ch, &eq[0])
	}
	if full || eff.EQ != prev.Effective().EQ {
		C.SetTXAEQRun(ch, b2i(eff.EQ))
	}

	if full || s.LevelerTopDb != prev.LevelerTopDb {
		C.SetTXALevelerTop(ch, C.double(s.LevelerTopDb))
	}
	if full || s.LevelerDecayMs != prev.LevelerDecayMs {
		C.SetTXALevelerDecay(ch, C.int(s.LevelerDecayMs))
	}
	if full || eff.Leveler != prev.Effective().Leveler {
		C.SetTXALevelerSt(ch, b2i(eff.Leveler))
	}

	if full || s.CFCPreset != prev.CFCPreset || (s.CFCPreset == CFCCustom && s.CFCCustom != prev.CFCCustom) {
		prof := CFCPresetProfile(s.CFCPreset)
		if s.CFCPreset == CFCCustom {
			prof = s.CFCCustom
		}
		C.SetTXACFCOMPprofile(ch, 10, (*C.double)(unsafe.Pointer(&prof.F[0])), (*C.double)(unsafe.Pointer(&prof.G[0])),
			(*C.double)(unsafe.Pointer(&prof.E[0])))
	}
	if full || s.CFCPrecompDb != prev.CFCPrecompDb {
		C.SetTXACFCOMPPrecomp(ch, C.double(s.CFCPrecompDb))
	}
	if full || eff.CFC != prev.Effective().CFC {
		C.SetTXACFCOMPPeqRun(ch, b2i(eff.CFC))
		C.SetTXACFCOMPRun(ch, b2i(eff.CFC))
	}

	if full || s.CompressorDb != prev.CompressorDb {
		C.SetTXACompressorGain(ch, C.double(min(max(s.CompressorDb, 0), 20)))
	}
	if full || eff.Compressor != prev.Effective().Compressor {
		C.SetTXACompressorRun(ch, b2i(eff.Compressor))
	}
	if full || eff.CESSB != prev.Effective().CESSB {
		C.SetTXAosctrlRun(ch, b2i(eff.CESSB))
	}

	if full || s.AMCarrierLevel != prev.AMCarrierLevel {
		C.SetTXAAMCarrierLevel(ch, C.double(s.AMCarrierLevel))
	}
	if full || s.FMDeviationHz != prev.FMDeviationHz {
		C.SetTXAFMDeviation(ch, C.double(s.FMDeviationHz))
	}

	// Post generator: TUNE carrier, two-tone test, or the CW tone.
	sign := 1.0
	if s.Mode.LowerSideband() {
		sign = -1
	}
	switch {
	case s.TwoTone:
		C.SetTXAPostGenMode(ch, 1)
		C.SetTXAPostGenTTFreq(ch, C.double(sign*700), C.double(sign*1900))
		C.SetTXAPostGenTTMag(ch, 0.49, 0.49)
		C.SetTXAPostGenRun(ch, 1)
	case s.Tune || s.Mode == ModeCWU || s.Mode == ModeCWL:
		f := s.TuneFreqHz
		if s.Mode == ModeCWU || s.Mode == ModeCWL {
			f = e.RxSettings().CWPitch
		}
		C.SetTXAPostGenMode(ch, 0)
		C.SetTXAPostGenToneFreq(ch, C.double(sign*f))
		C.SetTXAPostGenToneMag(ch, C.double(s.TuneLevel))
		C.SetTXAPostGenRun(ch, 1)
	default:
		C.SetTXAPostGenRun(ch, 0)
	}
	e.appliedTx = s
	e.hasAppliedTx = true
}

func (e *Engine) readMeters() {
	var rx [C.RXA_METERTYPE_LAST]C.double
	var tx [C.TXA_METERTYPE_LAST]C.double
	txch := C.int(-1)
	if e.appliedTxOn {
		txch = C.int(e.cfg.TxChannel)
	}
	C.dsp_read_meters(C.int(e.cfg.RxChannel), txch, &rx[0], &tx[0])
	var rx2 [C.RXA_METERTYPE_LAST]C.double
	if e.rx2Active {
		C.dsp_read_meters(C.int(e.cfg.Rx2Channel), -1, &rx2[0], nil)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	off := e.cfg.CalOffsetDb - e.lnaDb
	m := &e.meters
	if e.rx2Active {
		m.Rx2SdBm = float64(rx2[C.RXA_S_AV]) + off
		m.Rx2SPeakdBm = float64(rx2[C.RXA_S_PK]) + off
	}
	m.SdBm = float64(rx[C.RXA_S_AV]) + off
	m.SPeakdBm = float64(rx[C.RXA_S_PK]) + off
	m.ADCPk = float64(rx[C.RXA_ADC_PK])
	m.AGCGain = float64(rx[C.RXA_AGC_GAIN])
	if txch >= 0 {
		m.MicPk, m.MicAv = float64(tx[C.TXA_MIC_PK]), float64(tx[C.TXA_MIC_AV])
		m.EqPk = float64(tx[C.TXA_EQ_PK])
		m.LvlrPk, m.LvlrGain = float64(tx[C.TXA_LVLR_PK]), float64(tx[C.TXA_LVLR_GAIN])
		m.CFCPk, m.CFCGain = float64(tx[C.TXA_CFC_PK]), float64(tx[C.TXA_CFC_GAIN])
		m.CompPk = float64(tx[C.TXA_COMP_PK])
		m.ALCPk, m.ALCGain = float64(tx[C.TXA_ALC_PK]), float64(tx[C.TXA_ALC_GAIN])
		m.OutPk, m.OutAv = float64(tx[C.TXA_OUT_PK]), float64(tx[C.TXA_OUT_AV])
	} else {
		m.clearTx()
	}
}

// specLag is how far (samples) the waterfall rows' signal trails the newest
// IQ sample: half the FFT window plus part of the waterfall averaging time
// constant (the brightest trace of a moving carrier lags it).
// Calibrated by TestSpectrumLabelFollowsRetune.
func (e *Engine) specLag() int64 {
	if e.avgOff || e.avgPending { // unaveraged frames: the window centre
		return int64(e.cfg.FFTSize / 2)
	}
	return int64(e.cfg.FFTSize/2) + int64(0.55*wfTau*float64(e.cfg.RxRate))
}

// SetDecoderTap hands r the level (dB) of the CW tone RX1 hears at its pitch,
// one per RX block (CWBlockSeconds), while a CW mode is received; nil stops
// it. Never blocks the DSP thread.
func (e *Engine) SetDecoderTap(r *FloatRing) { e.decTap.Store(r) }

// CWBlockSeconds is how much IQ each CW tone level covers.
func (e *Engine) CWBlockSeconds() float64 { return float64(e.cfg.RxInSize) / float64(e.cfg.RxRate) }

// cwToneDb is the level (dB) of the RX block at the frequency RX1 hears at
// the CW pitch: one DFT bin of the IQ, taken before the AGC so that neither
// a pause nor the volume changes it (DSP thread). The frequency follows the
// IF spectrum's mapping (CTUN shift, sideband); the sign of the bin is
// checked by TestCWDecoderReadsSimulator in CWU and CWL.
func (e *Engine) cwToneDb(rs RxSettings) float64 {
	cfg := &e.cfg
	src := e.scratch
	if *cfg.ConjugateSpectrum {
		src = e.specBuf
	}
	f := rs.CTUNShiftHz + rs.CWPitch
	if rs.Mode.LowerSideband() {
		f = rs.CTUNShiftHz - rs.CWPitch
	}
	w := 2 * math.Pi * f / float64(cfg.RxRate)
	cs, sn := math.Cos(w), math.Sin(w)
	pr, pi := 1.0, 0.0
	var re, im float64
	n := cfg.RxInSize
	for k := 0; k < n; k++ {
		x, y := src[2*k], src[2*k+1]
		re += x*pr - y*pi
		im += x*pi + y*pr
		pr, pi = pr*cs-pi*sn, pr*sn+pi*cs
	}
	return 10 * math.Log10((re*re+im*im)/float64(n*n)+1e-20)
}
