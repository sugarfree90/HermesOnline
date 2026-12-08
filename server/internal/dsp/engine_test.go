// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"context"
	"math"
	"math/cmplx"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// The WDSP channels are process-global: engine tests never run in parallel.

type testRig struct {
	e      *Engine
	rx     *hl2.IQRing
	tx     *hl2.IQRing
	cancel context.CancelFunc
	done   chan error
	phase  float64
	rng    *rand.Rand
}

func startEngine(t *testing.T, cfg Config) *testRig {
	t.Helper()
	cfg.defaults()
	r := &testRig{rx: hl2.NewIQRing(cfg.RxRate * 4), tx: hl2.NewIQRing(AudioRate * 4), rng: rand.New(rand.NewSource(1))}
	e, err := NewEngine(cfg, r.rx, r.tx)
	if err != nil {
		t.Fatal(err)
	}
	r.e = e
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.done = make(chan error, 1)
	start := time.Now()
	go func() { r.done <- e.Run(ctx) }()
	select {
	case <-e.Ready():
	case err := <-r.done:
		t.Fatalf("engine exited: %v", err)
	case <-time.After(10 * time.Minute):
		t.Fatal("engine did not open channels")
	}
	t.Logf("engine ready in %v", time.Since(start).Round(time.Millisecond))
	t.Cleanup(r.stop)
	return r
}

func (r *testRig) stop() {
	if r.cancel == nil {
		return
	}
	r.cancel()
	<-r.done
	r.cancel = nil
}

// feedTone pushes seconds of a tone offsetHz above the NCO with amplitude
// amp, plus faint noise, in the HL2 wire convention (as the simulator and
// the real radio deliver it, and as WDSP RXA expects it): a signal above
// the NCO is (I, Q) = (cos, -sin).
func (r *testRig) feedTone(t *testing.T, offsetHz, amp, seconds float64) {
	t.Helper()
	cfg := r.e.Config()
	n := int(seconds*float64(cfg.RxRate)) / cfg.RxInSize * cfg.RxInSize
	blk := make([]float64, 2*cfg.RxInSize)
	w := 2 * math.Pi * offsetHz / float64(cfg.RxRate)
	for done := 0; done < n; done += cfg.RxInSize {
		for i := 0; i < cfg.RxInSize; i++ {
			s, c := math.Sincos(r.phase)
			r.phase = math.Mod(r.phase+w, 2*math.Pi)
			blk[2*i] = amp*c + 1e-6*r.rng.NormFloat64()
			blk[2*i+1] = -amp*s + 1e-6*r.rng.NormFloat64()
		}
		r.rx.Push(blk)
		for r.rx.Len() > cfg.RxRate { // keep the ring from overflowing
			time.Sleep(2 * time.Millisecond)
		}
	}
	r.drain(t)
}

// drain waits until the engine consumed all queued IQ.
func (r *testRig) drain(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for r.rx.Len() >= r.e.Config().RxInSize {
		if time.Now().After(deadline) {
			t.Fatal("engine stalled")
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.e.Sync(func() {})
}

// takeAudio returns the queued RX audio, left channel (RX1; with RX2 off
// both channels carry RX1).
func (r *testRig) takeAudio() []float32 { return channel(r.takeStereo(), 0) }

func (r *testRig) takeStereo() []float32 {
	a := r.e.Audio()
	out := make([]float32, a.Len()&^1)
	a.PopExact(out)
	return out
}

// channel extracts channel c (0 = L, 1 = R) of interleaved stereo.
func channel(x []float32, c int) []float32 {
	out := make([]float32, len(x)/2)
	for i := range out {
		out[i] = x[2*i+c]
	}
	return out
}

// tonePower returns the Goertzel power of x at f (rate fs), normalised.
func tonePower(x []float32, f, fs float64) float64 {
	w := 2 * math.Pi * f / fs
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + c*s1 - s2
		s2, s1 = s1, s0
	}
	p := s1*s1 + s2*s2 - c*s1*s2
	return p / float64(len(x)*len(x))
}

func meanSquare(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return s / float64(max(len(x), 1))
}

func db(x float64) float64 { return 10 * math.Log10(x+1e-30) }

func TestRXToneUSB(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.UpdateRx(func(s *RxSettings) {
		s.Mode = ModeUSB
		s.FilterLow, s.FilterHigh = DefaultFilter(ModeUSB, s.CWPitch)
		s.AGC = AGCOff
		s.AGCFixedGainDb = 20
		s.AFGainDb = 0
	})
	const amp = 0.01 // -40 dBFS
	r.feedTone(t, 1000, amp, 1.0)
	r.takeAudio()
	r.feedTone(t, 1000, amp, 1.0)
	time.Sleep(120 * time.Millisecond) // meters refresh at 20 Hz
	usb := r.takeAudio()
	m := r.e.Meters()
	if len(usb) < AudioRate/2 {
		t.Fatalf("only %d audio samples for 1 s of IQ", len(usb))
	}
	p1k := tonePower(usb, 1000, AudioRate)
	total := meanSquare(usb)
	t.Logf("USB: %d samples, 1 kHz %.1f dB, total %.1f dB, 2 kHz %.1f dB, 500 Hz %.1f dB; S_AV %.1f dBm, S_PK %.1f dBm",
		len(usb), db(p1k), db(total), db(tonePower(usb, 2000, AudioRate)), db(tonePower(usb, 500, AudioRate)), m.SdBm, m.SPeakdBm)
	// A pure tone's Goertzel power is AÂ˛/4 against a mean square of AÂ˛/2.
	if purity := db(2 * p1k / total); purity < -1 {
		t.Errorf("1 kHz holds %.1f dB of the audio, want a clean tone", purity)
	}
	want := 20*math.Log10(amp) + r.e.Config().CalOffsetDb
	if math.Abs(m.SdBm-want) > 3 {
		t.Errorf("S-meter %.1f dBm, want %.1f Â±3", m.SdBm, want)
	}

	// The same tone in LSB is outside the passband.
	r.e.SetRxMode(ModeLSB)
	r.feedTone(t, 1000, amp, 0.5)
	r.takeAudio()
	r.feedTone(t, 1000, amp, 1.0)
	lsb := r.takeAudio()
	rej := db(meanSquare(usb)) - db(meanSquare(lsb))
	t.Logf("LSB rejection of a +1 kHz tone: %.1f dB", rej)
	if rej < 40 {
		t.Errorf("LSB rejects the upper tone by only %.1f dB", rej)
	}

	// ...and a -1 kHz tone is demodulated in LSB as 1 kHz audio.
	r.feedTone(t, -1000, amp, 0.5)
	r.takeAudio()
	r.feedTone(t, -1000, amp, 1.0)
	lsb2 := r.takeAudio()
	if p := db(2 * tonePower(lsb2, 1000, AudioRate) / meanSquare(lsb2)); p < -1 {
		t.Errorf("LSB -1 kHz tone: 1 kHz holds only %.1f dB", p)
	}
	if r.e.Errors() != 0 {
		t.Errorf("%d fexchange0 errors", r.e.Errors())
	}
}

func rssBytes(t *testing.T) int64 {
	b, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		t.Skip("no /proc/self/statm")
	}
	f := strings.Fields(string(b))
	pages, _ := strconv.ParseInt(f[1], 10, 64)
	return pages * int64(os.Getpagesize())
}

func rnnoiseModel(t *testing.T) string {
	p, _ := filepath.Abs("../../../native/assets/rnnoise-default.bin")
	if _, err := os.Stat(p); err != nil {
		t.Logf("RNNoise model not found (%v); NR3 runs with the built-in model", err)
		return ""
	}
	return p
}

func TestRXModeSwitching(t *testing.T) {
	r := startEngine(t, Config{RNNoiseModel: rnnoiseModel(t)})
	modes := []Mode{ModeUSB, ModeLSB, ModeCWU, ModeAM, ModeFM}
	nrs := []NRMode{NROff, NR1, NR2, NR3, NR4, NRNNR}
	agcs := []AGCMode{AGCOff, AGCLong, AGCSlow, AGCMed, AGCFast, AGCCustom}
	pass := func() {
		for _, m := range modes {
			r.e.SetRxMode(m)
			for i, nr := range nrs {
				agc := agcs[i%len(agcs)]
				r.e.UpdateRx(func(s *RxSettings) {
					s.NR, s.AGC = nr, agc
					s.NNRModel = NNRVoiceStandard
					if m == ModeCWU {
						s.NNRModel = NNRCWStandard
					}
					s.ANF = i%2 == 0
					s.SNB = i%3 == 0
					s.NB, s.NB2 = i == 1, i == 2
					s.EQEnabled = i == 4
				})
				r.feedTone(t, 1000, 0.01, 0.05)
			}
			for _, agc := range agcs {
				r.e.UpdateRx(func(s *RxSettings) { s.AGC = agc; s.AGCHangMs = 100 })
				r.feedTone(t, 1200, 0.003, 0.02)
			}
		}
		r.takeAudio()
	}
	// Warm-up: every NR engine allocates once and the allocators reach
	// their high-water mark; after that RSS must stay flat.
	for i := 0; i < 3; i++ {
		pass()
	}
	const passes = 6
	var rss [passes + 1]int64
	rss[0] = rssBytes(t)
	for i := 1; i <= passes; i++ {
		pass()
		runtime.GC()
		rss[i] = rssBytes(t)
	}
	mib := func(b int64) float64 { return float64(b) / (1 << 20) }
	// Compare the second half against the first: a leak keeps climbing,
	// allocator noise does not.
	firstHalf := mib(rss[passes/2] - rss[0])
	secondHalf := mib(rss[passes] - rss[passes/2])
	t.Logf("RSS after warm-up %.1f MiB; per pass: %v MiB; growth first half %.2f, second half %.2f MiB (%d fexchange errors)",
		mib(rss[0]), func() []string {
			s := make([]string, 0, passes)
			for i := 1; i <= passes; i++ {
				s = append(s, strconv.FormatFloat(mib(rss[i]), 'f', 1, 64))
			}
			return s
		}(), firstHalf, secondHalf, r.e.Errors())
	if secondHalf > 4 {
		t.Errorf("RSS still growing %.1f MiB per %d passes of mode / NR / AGC switching", secondHalf, passes/2)
	}
}

// txCapture runs the TX chain with a mic tone and returns the IQ.
func txCapture(t *testing.T, r *testRig, toneHz, seconds float64) []float64 {
	t.Helper()
	r.tx.Reset()
	mic := make([]float32, AudioFrameSamples)
	ph := 0.0
	var iq []float64
	buf := make([]float64, 2*1024)
	end := time.Now().Add(time.Duration(seconds * float64(time.Second)))
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Before(end) {
		<-tick.C
		for i := range mic {
			mic[i] = float32(0.3 * math.Sin(ph))
			ph += 2 * math.Pi * toneHz / AudioRate
		}
		r.e.PushMic(mic)
		for {
			n := r.tx.Pop(buf)
			if n == 0 {
				break
			}
			iq = append(iq, buf[:2*n]...)
		}
	}
	return iq
}

// sidebandPower returns the IQ power f above and f below the carrier, in
// the HL2 / WDSP convention (above = (cos, -sin), i.e. the -f DFT bin).
func sidebandPower(iq []float64, f, fs float64) (pos, neg float64) {
	neg, pos = dftPower(iq, f, fs)
	return pos, neg
}

// dftPower returns the power in the standard +f and -f DFT bins.
func dftPower(iq []float64, f, fs float64) (pos, neg float64) {
	n := len(iq) / 2
	var sp, sn complex128
	for i := 0; i < n; i++ {
		x := complex(iq[2*i], iq[2*i+1])
		ang := 2 * math.Pi * f * float64(i) / fs
		sp += x * cmplx.Exp(complex(0, -ang))
		sn += x * cmplx.Exp(complex(0, ang))
	}
	nn := float64(n * n)
	return real(sp*cmplx.Conj(sp)) / nn, real(sn*cmplx.Conj(sn)) / nn
}

func TestTXSpeechChainUSB(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.UpdateTx(func(s *TxSettings) {
		s.Mode = ModeUSB
		s.Leveler, s.CFC, s.Compressor, s.CESSB = true, true, true, true
		s.CFCPreset = CFCDXPunch
		s.CompressorDb = 10
	})
	r.e.SetMOX(true)
	txCapture(t, r, 1000, 0.3) // settle
	iq := txCapture(t, r, 1000, 1.0)
	time.Sleep(120 * time.Millisecond)
	m := r.e.Meters()
	r.e.SetMOX(false)
	if len(iq) < 2*AudioRate/2 {
		t.Fatalf("only %d TX IQ samples in 1 s", len(iq)/2)
	}
	tail := iq[len(iq)/2:]
	pos, neg := sidebandPower(tail, 1000, AudioRate)
	t.Logf("USB TX: %d samples, +1 kHz %.1f dB, -1 kHz %.1f dB (suppression %.1f dB)", len(iq)/2, db(pos), db(neg), db(pos)-db(neg))
	t.Logf("meters: MIC pk %.1f av %.1f, LVLR gain %.1f, CFC pk %.1f gain %.1f, COMP pk %.1f, ALC pk %.1f gain %.1f, OUT pk %.1f",
		m.MicPk, m.MicAv, m.LvlrGain, m.CFCPk, m.CFCGain, m.CompPk, m.ALCPk, m.ALCGain, m.OutPk)
	if db(pos)-db(neg) < 40 {
		t.Errorf("opposite sideband only %.1f dB down", db(pos)-db(neg))
	}
	if db(pos) < -40 {
		t.Errorf("+1 kHz output too weak (%.1f dB)", db(pos))
	}
	for name, v := range map[string]float64{"MIC_PK": m.MicPk, "COMP_PK": m.CompPk, "ALC_PK": m.ALCPk} {
		if v < -100 || v > 10 {
			t.Errorf("%s meter %.1f dB not live", name, v)
		}
	}

	// DIGU: every speech processor bypassed, the tone still lands at +1 kHz.
	r.e.UpdateTx(func(s *TxSettings) { s.Mode = ModeDIGU; s.FilterLow, s.FilterHigh = 100, 3100 })
	eff := r.e.TxSettings().Effective()
	if eff.Leveler || eff.CFC || eff.Compressor || eff.CESSB || eff.PhaseRotator || eff.EQ {
		t.Fatalf("DIGU did not bypass the speech chain: %+v", eff)
	}
	r.e.SetMOX(true)
	txCapture(t, r, 1000, 0.3)
	iq = txCapture(t, r, 1000, 0.6)
	time.Sleep(120 * time.Millisecond)
	md := r.e.Meters()
	r.e.SetMOX(false)
	pos, neg = sidebandPower(iq[len(iq)/2:], 1000, AudioRate)
	t.Logf("DIGU TX: +1 kHz %.1f dB, -1 kHz %.1f dB; meters CFC pk %.1f COMP pk %.1f LVLR gain %.1f",
		db(pos), db(neg), md.CFCPk, md.CompPk, md.LvlrGain)
	if db(pos)-db(neg) < 40 {
		t.Errorf("DIGU opposite sideband only %.1f dB down", db(pos)-db(neg))
	}
	if md.CompPk > -300 || md.CFCPk > -300 {
		t.Errorf("DIGU: COMP/CFC meters active (%.1f / %.1f), processors not bypassed", md.CompPk, md.CFCPk)
	}
}

func TestTXTuneSideband(t *testing.T) {
	r := startEngine(t, Config{})
	for _, m := range []Mode{ModeUSB, ModeLSB} {
		r.e.UpdateTx(func(s *TxSettings) { s.Mode = m; s.Tune = true; s.TuneFreqHz = 1000; s.TuneLevel = 0.5 })
		r.e.SetMOX(true)
		txCapture(t, r, 0, 0.2)
		iq := txCapture(t, r, 0, 0.5)
		r.e.SetMOX(false)
		up, lo := sidebandPower(iq, 1000, AudioRate)
		t.Logf("%s TUNE: +1 kHz %.1f dB, -1 kHz %.1f dB", m, db(up), db(lo))
		want, other := up, lo
		if m == ModeLSB {
			want, other = lo, up
		}
		if db(want)-db(other) < 40 || db(want) < -20 {
			t.Errorf("%s TUNE carrier on the wrong side (want %.1f dB, other %.1f dB)", m, db(want), db(other))
		}
	}
	r.e.UpdateTx(func(s *TxSettings) { s.Tune = false })
}

// The TX log levels: the browser microphone before any gain, the IQ
// envelope out of WDSP, and blocks filled with silence when keyed without
// microphone audio. TUNE calibrates the IQ measurement: the envelope is the
// tone magnitude.
func TestTXLevels(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.UpdateTx(func(s *TxSettings) { s.Mode = ModeUSB; s.MicGainDb = 0 })
	r.e.SetMOX(true)

	// keyed, no microphone audio yet: the radio still gets blocks, all silent
	end := time.Now().Add(300 * time.Millisecond)
	buf := make([]float64, 2*1024)
	for time.Now().Before(end) {
		r.tx.Pop(buf)
		time.Sleep(10 * time.Millisecond)
	}
	lv := r.e.TakeTxLevels()
	t.Logf("no mic: %d silent / %d mic blocks, out pk %.4f", lv.SilentBlocks, lv.MicBlocks, lv.OutPeak)
	if lv.SilentBlocks == 0 || lv.MicBlocks != 0 || lv.MicPeak != 0 || lv.MicSamples != 0 {
		t.Errorf("keyed without mic audio: %d silent / %d mic blocks, mic peak %.3f", lv.SilentBlocks, lv.MicBlocks, lv.MicPeak)
	}

	txCapture(t, r, 1000, 0.3) // settle
	r.e.TakeTxLevels()
	txCapture(t, r, 1000, 0.6)
	time.Sleep(60 * time.Millisecond)
	lv = r.e.TakeTxLevels()
	t.Logf("voice: mic pk %.3f rms %.3f (%d blocks, %d silent), out pk %.3f rms %.3f", lv.MicPeak, lv.MicRMS,
		lv.MicBlocks, lv.SilentBlocks, lv.OutPeak, lv.OutRMS)
	if math.Abs(lv.MicPeak-0.3) > 0.006 || math.Abs(lv.MicRMS-0.3/math.Sqrt2) > 0.01 || lv.MicBlocks == 0 || lv.MicSamples == 0 {
		t.Errorf("mic tone 0.3: peak %.3f rms %.3f over %d blocks", lv.MicPeak, lv.MicRMS, lv.MicBlocks)
	}
	if lv.OutPeak < 0.01 || lv.OutPeak > 1.01 || lv.OutRMS <= 0 || lv.OutRMS > lv.OutPeak {
		t.Errorf("TX IQ out of WDSP: peak %.3f rms %.3f", lv.OutPeak, lv.OutRMS)
	}
	r.e.SetMOX(false)

	r.e.UpdateTx(func(s *TxSettings) { s.Tune = true; s.TuneFreqHz = 1000; s.TuneLevel = 0.5 })
	r.e.SetMOX(true)
	txCapture(t, r, 0, 0.2)
	r.e.TakeTxLevels()
	txCapture(t, r, 0, 0.4)
	lv = r.e.TakeTxLevels()
	r.e.SetMOX(false)
	r.e.UpdateTx(func(s *TxSettings) { s.Tune = false })
	t.Logf("TUNE 0.5: out pk %.3f rms %.3f, %d silent blocks (not counted for a generator)", lv.OutPeak, lv.OutRMS, lv.SilentBlocks)
	if math.Abs(lv.OutPeak-0.5) > 0.03 || math.Abs(lv.OutRMS-0.5) > 0.03 || lv.SilentBlocks != 0 {
		t.Errorf("TUNE at 0.5: IQ envelope peak %.3f rms %.3f, silent blocks %d", lv.OutPeak, lv.OutRMS, lv.SilentBlocks)
	}
}

// Unkeying flushes the TX channel: the next transmission starts silent
// instead of with the tail of the last one (the TUNE carrier here), and
// turning TX off does not stall the DSP thread (WDSP's 100 ms timeout).
func TestTXStartsClean(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.UpdateTx(func(s *TxSettings) { s.Mode = ModeUSB; s.Tune = true; s.TuneFreqHz = 1000; s.TuneLevel = 0.5 })
	r.e.SetMOX(true)
	tune := txCapture(t, r, 0, 0.3)
	start := time.Now()
	r.e.SetMOX(false)
	r.e.UpdateTx(func(s *TxSettings) { s.Tune = false })
	r.e.Sync(func() {})
	off := time.Since(start)
	r.e.SetMOX(true)
	iq := txCapture(t, r, 0, 0.3) // keyed, the microphone silent
	r.e.SetMOX(false)
	peak := func(x []float64) (pk float64) {
		for i := 0; i+1 < len(x); i += 2 {
			pk = max(pk, math.Hypot(x[i], x[i+1]))
		}
		return pk
	}
	t.Logf("TUNE peak %.3f; unkeyed in %v; next transmission (silence) peak %.5f over %d samples",
		peak(tune), off.Round(time.Millisecond), peak(iq), len(iq)/2)
	if peak(tune) < 0.4 || len(iq) < 2*AudioRate/10 {
		t.Fatalf("no TUNE carrier (%.3f) or no TX IQ (%d)", peak(tune), len(iq)/2)
	}
	if p := peak(iq); p > 0.001 {
		t.Errorf("the transmission after TUNE starts with %.3f of the carrier", p)
	}
	if off > 90*time.Millisecond {
		t.Errorf("turning TX off took %v", off)
	}
}

func TestTXSilentWhenNotKeyed(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.PushMic(make([]float32, AudioRate/10))
	time.Sleep(100 * time.Millisecond)
	if n := r.tx.Len(); n != 0 {
		t.Fatalf("TX IQ produced without MOX: %d samples", n)
	}
}

func TestAnalyzerPeak(t *testing.T) {
	r := startEngine(t, Config{})
	cfg := r.e.Config()
	r.e.SetCenterHz(7_100_000)
	const off = 24000.0
	// drain any frames from before the tone
	r.feedTone(t, off, 0.01, 0.5)
	for len(r.e.Spectrum()) > 0 {
		<-r.e.Spectrum()
	}
	r.feedTone(t, off, 0.01, 0.5)
	var f *SpectrumFrame
	select {
	case f = <-r.e.Spectrum():
	case <-time.After(2 * time.Second):
		t.Fatal("no spectrum frame")
	}
	for len(r.e.Spectrum()) > 0 {
		f = <-r.e.Spectrum()
	}
	if len(f.Pan) != cfg.Pixels || len(f.Wf) != cfg.Pixels {
		t.Fatalf("frame widths pan %d wf %d", len(f.Pan), len(f.Wf))
	}
	peak := func(x []uint8) int {
		best := 0
		for i, v := range x {
			if v > x[best] {
				best = i
			}
		}
		return best
	}
	span := f.SpanHz
	want := (off + span/2) / span * float64(cfg.Pixels)
	pp, wp := peak(f.Pan), peak(f.Wf)
	t.Logf("center %.0f Hz, span %.0f Hz, +%.0f Hz tone: pan peak px %d (%.1f dBm), wf peak px %d, want %.1f; noise floor %.1f dBm",
		f.CenterHz, span, off, pp, f.PanDbm[pp], wp, want, f.NoiseFloorDbm)
	if f.CenterHz != 7_100_000 {
		t.Errorf("frame labelled %.0f Hz", f.CenterHz)
	}
	if math.Abs(float64(pp)-want) > 1.5 || math.Abs(float64(wp)-want) > 1.5 {
		t.Errorf("peak at pan %d / wf %d, want %.1f", pp, wp, want)
	}
	if f.PanDbm[pp] < -70 || f.PanDbm[pp] > -40 {
		t.Errorf("peak level %.1f dBm, want ~-50", f.PanDbm[pp])
	}

	// Retune: frames straddling the change are suppressed and new frames
	// carry the new center.
	r.e.SetCenterHz(7_150_000)
	r.feedTone(t, -off, 0.01, 0.5)
	for len(r.e.Spectrum()) > 0 {
		f = <-r.e.Spectrum()
	}
	pp = peak(f.Pan)
	want = (-off + span/2) / span * float64(cfg.Pixels)
	t.Logf("after retune: center %.0f, peak px %d want %.1f", f.CenterHz, pp, want)
	if f.CenterHz != 7_150_000 || math.Abs(float64(pp)-want) > 1.5 {
		t.Errorf("after retune frame center %.0f peak %d, want 7150000 / %.1f", f.CenterHz, pp, want)
	}
}

// Dragging the panorama retunes in small steps (no analyzer reset): every
// frame must be labelled with the frequency its IQ was taken at, so a
// carrier stays at its own frequency in the waterfall instead of riding
// along with the drag and snapping back when it stops.
func TestSpectrumLabelFollowsRetune(t *testing.T) {
	r := startEngine(t, Config{RetuneDelayS: -1}) // IQ goes straight in: no radio latency
	cfg := r.e.Config()
	const tone = 7_105_000.0
	center := 7_100_000.0
	r.e.SetCenterHz(center)
	r.feedTone(t, tone-center, 0.01, 0.6)
	for len(r.e.Spectrum()) > 0 {
		<-r.e.Spectrum()
	}
	var frames []*SpectrumFrame
	stop := make(chan struct{})
	got := make(chan []*SpectrumFrame)
	go func() {
		var fs []*SpectrumFrame
		for {
			select {
			case f := <-r.e.Spectrum():
				fs = append(fs, f)
			case <-stop:
				for len(r.e.Spectrum()) > 0 {
					fs = append(fs, <-r.e.Spectrum())
				}
				got <- fs
				return
			}
		}
	}()
	const stepHz, stepS = 500.0, 0.02 // 25 kHz/s, like a quick drag
	start := time.Now()               // fed at the radio's pace: the analyzer computes its FFTs on its own thread
	for i := 0; i < 60; i++ {
		center += stepHz
		r.e.SetCenterHz(center)
		r.e.Sync(func() {})
		r.feedTone(t, tone-center, 0.01, stepS)
		time.Sleep(time.Until(start.Add(time.Duration(float64(i+1) * stepS * float64(time.Second)))))
	}
	// then the tuning stops: the waterfall must come back
	for i := 0; i < 20; i++ {
		r.feedTone(t, tone-center, 0.01, stepS)
		time.Sleep(time.Until(start.Add(time.Duration(float64(60+i+1) * stepS * float64(time.Second)))))
	}
	close(stop)
	frames = <-got
	if len(frames) < 30 {
		t.Fatalf("%d frames during the drag", len(frames))
	}
	carrierHz := func(f *SpectrumFrame, px []uint8) float64 {
		best := 0
		for i, v := range px {
			if v > px[best] {
				best = i
			}
		}
		return f.CenterHz - f.SpanHz/2 + (float64(best)+0.5)/float64(cfg.Pixels)*f.SpanHz
	}
	px := float64(frames[0].SpanHz) / float64(cfg.Pixels)
	var worst, sum, signed, wfWorst float64
	n, rows, held, after := 0, 0, 0, 0
	for i, f := range frames[3:] { // the first ones may still hold the settle period
		// the panadapter keeps following the drag, labelled by its IQ
		e := carrierHz(f, f.Pan) - tone
		sum += math.Abs(e)
		signed += e
		worst = max(worst, math.Abs(e))
		n++
		// a waterfall row either waits or shows the carrier where it is:
		// never a ghost at the bin it had before the retune
		if f.Wf == nil {
			held++
			continue
		}
		rows++
		if i+3 >= len(frames)-15 {
			after++
		}
		wfWorst = max(wfWorst, math.Abs(carrierHz(f, f.Wf)-tone))
	}
	mean := sum / float64(n)
	t.Logf("%d frames, %.0f Hz/px: pan carrier off by %.0f Hz on average (signed %+.0f), %.0f Hz at worst; waterfall rows %d (held %d, %d after the drag), worst %.0f Hz",
		len(frames), px, mean, signed/float64(n), worst, rows, held, after, wfWorst)
	if mean > 2.5*px || worst > 8*px {
		t.Errorf("panadapter mislabelled while retuning: mean %.0f Hz, worst %.0f Hz (%.0f Hz/px)", mean, worst, px)
	}
	if wfWorst > 2*px {
		t.Errorf("a waterfall row put the carrier %.0f Hz off (%.0f Hz/px): smeared rows", wfWorst, px)
	}
	if held == 0 {
		t.Error("no waterfall row was held back during a 25 kHz/s drag")
	}
	if after < 5 {
		t.Errorf("only %d waterfall rows after the drag stopped", after)
	}
}

func TestSpectrumZoomPan(t *testing.T) {
	r := startEngine(t, Config{})
	cfg := r.e.Config()
	r.e.SetCenterHz(7_100_000)
	const tone = 24000.0
	v := r.e.SetSpectrumView(SpectrumView{Zoom: 4, PanHz: 20000})
	if v.Zoom != 4 || v.PanHz != 20000 {
		t.Fatalf("view clamped to %+v", v)
	}
	r.feedTone(t, tone, 0.01, 0.5)
	for len(r.e.Spectrum()) > 0 {
		<-r.e.Spectrum()
	}
	r.feedTone(t, tone, 0.01, 0.5)
	var f *SpectrumFrame
	for len(r.e.Spectrum()) > 0 {
		f = <-r.e.Spectrum()
	}
	if f == nil {
		t.Fatal("no frame")
	}
	wantSpan := cfg.FullSpanHz() / 4
	if math.Abs(f.SpanHz-wantSpan) > 1 || math.Abs(f.CenterHz-7_120_000) > 1 {
		t.Fatalf("frame center %.1f span %.1f, want 7120000 / %.1f", f.CenterHz, f.SpanHz, wantSpan)
	}
	best := 0
	for i, x := range f.Pan {
		if x > f.Pan[best] {
			best = i
		}
	}
	want := (tone - 20000 + f.SpanHz/2) / f.SpanHz * float64(cfg.Pixels)
	t.Logf("zoom 4 pan +20k: center %.0f span %.0f, tone px %d (%.1f dBm), want %.1f", f.CenterHz, f.SpanHz, best, f.PanDbm[best], want)
	if math.Abs(float64(best)-want) > 2 {
		t.Errorf("tone at px %d, want %.1f", best, want)
	}

	// Clamping: the window never leaves the usable band.
	c := cfg.ClampView(SpectrumView{Zoom: 100, PanHz: 1e9})
	if c.Zoom != MaxZoom || math.Abs(c.PanHz-(cfg.FullSpanHz()-cfg.FullSpanHz()/MaxZoom)/2) > 1e-6 {
		t.Errorf("clamp gave %+v", c)
	}
	if z := cfg.ClampView(SpectrumView{Zoom: 0.2, PanHz: 5000}); z.Zoom != 1 || z.PanHz != 0 {
		t.Errorf("zoom 1 must not pan: %+v", z)
	}
}

func TestRXAGCLoudness(t *testing.T) {
	r := startEngine(t, Config{})
	const amp = 0.000224 // -73 dBFS (typical S9 input before AGC)
	r.feedTone(t, 1000, amp, 0.8)
	r.takeAudio()
	r.feedTone(t, 1000, amp, 0.8)
	audio := r.takeAudio()
	rmsDb := db(meanSquare(audio))
	t.Logf("AGCMed +90 dB output RMS for -73 dBFS tone: %.1f dBFS", rmsDb)
	if rmsDb < -15 {
		t.Fatalf("RX audio too quiet (%.1f dBFS); AGC max_gain clobbered?", rmsDb)
	}
}

func TestIFSpectrumUSBAndLSB(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.SetCenterHz(7_100_000)

	check := func(mode Mode, toneOff float64) {
		r.e.SetRxMode(mode)
		r.feedTone(t, toneOff, 0.01, 0.4)
		for len(r.e.IFSpectrum()) > 0 {
			<-r.e.IFSpectrum()
		}
		r.feedTone(t, toneOff, 0.01, 0.4)
		var f *SpectrumFrame
		select {
		case f = <-r.e.IFSpectrum():
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: no IF spectrum frame", mode)
		}
		for len(r.e.IFSpectrum()) > 0 {
			f = <-r.e.IFSpectrum()
		}
		if !f.IF || len(f.Pan) != IFPixels || f.SpanHz != 2*IFMinHalfSpanHz {
			t.Fatalf("%s: bad IF frame %+v", mode, f)
		}
		best := 0
		for i, v := range f.Pan {
			if v > f.Pan[best] {
				best = i
			}
		}
		// RF order: an LSB station 1500 Hz below the carrier shows left of centre
		want := (toneOff + IFMinHalfSpanHz) / (2 * IFMinHalfSpanHz) * float64(IFPixels)
		t.Logf("%s IF peak px=%d want=%.1f", mode, best, want)
		if math.Abs(float64(best)-want) > 3 {
			t.Errorf("%s IF peak at px %d, want %.1f", mode, best, want)
		}
	}
	check(ModeUSB, 1500)
	check(ModeLSB, -1500)
}

func TestOutGains(t *testing.T) {
	for _, c := range []struct {
		out    string
		pan    float64
		stereo bool
		l, r   float64
	}{
		{"L", 0.5, true, 1, 0}, {"R", 0.5, false, 0, 1}, {"LR", 0, true, 1, 1},
		{"", 0, true, 1, 0}, {"", 1, true, 0, 1}, {"", 0, false, 1, 1},
	} {
		if l, r := outGains(c.out, c.pan, c.stereo); l != c.l || r != c.r {
			t.Errorf("outGains(%q, %v, %v) = %v, %v; want %v, %v", c.out, c.pan, c.stereo, l, r, c.l, c.r)
		}
	}
}

// TestRxOutRight routes RX1 to the right speaker only: the left channel is silent.
func TestRxOutRight(t *testing.T) {
	r := startEngine(t, Config{})
	r.e.UpdateRx(func(s *RxSettings) {
		s.Mode = ModeUSB
		s.FilterLow, s.FilterHigh = DefaultFilter(ModeUSB, s.CWPitch)
		s.AGC = AGCOff
		s.AGCFixedGainDb = 20
		s.AFGainDb = 0
		s.Out = "R"
	})
	r.feedTone(t, 1000, 0.01, 0.5)
	r.takeStereo()
	r.feedTone(t, 1000, 0.01, 0.5)
	st := r.takeStereo()
	left, right := meanSquare(channel(st, 0)), meanSquare(channel(st, 1))
	t.Logf("left %.1f dB, right %.1f dB", db(left), db(right))
	if right < 1e-8 || left > right*1e-6 {
		t.Errorf("Out R: left %.1f dB, right %.1f dB, want only the right channel", db(left), db(right))
	}
}

// pushTone queues seconds of a tone without waiting for the engine (IQ
// still on its way when something happens).
func (r *testRig) pushTone(offsetHz, amp, seconds float64) {
	cfg := r.e.Config()
	n := int(seconds*float64(cfg.RxRate)) / cfg.RxInSize * cfg.RxInSize
	blk := make([]float64, 2*n)
	w := 2 * math.Pi * offsetHz / float64(cfg.RxRate)
	for i := 0; i < n; i++ {
		s, c := math.Sincos(r.phase)
		r.phase = math.Mod(r.phase+w, 2*math.Pi)
		blk[2*i] = amp*c + 1e-6*r.rng.NormFloat64()
		blk[2*i+1] = -amp*s + 1e-6*r.rng.NormFloat64()
	}
	r.rx.Push(blk)
}

// TestNoLeakAfterUnkey: while keyed the receiver hears our own signal (the
// leak). IQ taken while keyed that reaches the engine after the unkey (queued,
// and the radio's tail) must not paint a bright row or IF frame afterwards.
func TestNoLeakAfterUnkey(t *testing.T) {
	r := startEngine(t, Config{})
	const leak, quiet = 0.3, 0.0
	r.e.SetMOX(true)
	r.feedTone(t, 3000, leak, 0.4)
	r.pushTone(3000, leak, 0.03) // queued at the unkey
	r.e.SetMOX(false)
	r.e.Sync(func() {})
	for len(r.e.Spectrum()) > 0 {
		<-r.e.Spectrum()
	}
	for len(r.e.IFSpectrum()) > 0 {
		<-r.e.IFSpectrum()
	}
	stop := make(chan struct{})
	done := make(chan [2][]*SpectrumFrame)
	go func() {
		var main, ifs []*SpectrumFrame
		for {
			select {
			case f := <-r.e.Spectrum():
				main = append(main, f)
			case f := <-r.e.IFSpectrum():
				ifs = append(ifs, f)
			case <-stop:
				done <- [2][]*SpectrumFrame{main, ifs}
				return
			}
		}
	}()
	r.pushTone(3000, leak, 0.04) // the radio's unkey tail
	start := time.Now()
	for i := 0; i < 40; i++ { // at the radio's pace
		r.feedTone(t, 3000, quiet, 0.02)
		time.Sleep(time.Until(start.Add(time.Duration(i+1) * 20 * time.Millisecond)))
	}
	time.Sleep(50 * time.Millisecond)
	close(stop)
	got := <-done
	level := func(f *SpectrumFrame, px []uint8) float64 {
		m := math.Inf(-1)
		for _, v := range px {
			m = max(m, float64(f.MinDb)+float64(v)*float64(f.MaxDb-f.MinDb)/255)
		}
		return m
	}
	rows, ifs := 0, 0
	worstWf, worstIF := math.Inf(-1), math.Inf(-1)
	for _, f := range got[0] {
		if !f.TX && f.Wf != nil {
			rows++
			worstWf = max(worstWf, level(f, f.Wf))
		}
	}
	for _, f := range got[1] {
		if !f.TX {
			ifs++
			worstIF = max(worstIF, level(f, f.Pan))
		}
	}
	t.Logf("after the unkey: %d waterfall rows (loudest %.1f dB), %d IF frames (loudest %.1f dB)", rows, worstWf, ifs, worstIF)
	if rows < 5 || ifs < 5 {
		t.Fatalf("only %d waterfall rows / %d IF frames after the unkey", rows, ifs)
	}
	// the leak at 0.3 FS shows near the top; the quiet band near the bottom
	if worstWf > -80 {
		t.Errorf("a waterfall row after the unkey reached %.1f dB: the TX leak flashed", worstWf)
	}
	if worstIF > -80 {
		t.Errorf("an IF frame after the unkey reached %.1f dB: the TX leak flashed", worstIF)
	}
}

// While the VFO is dragged, an IF frame either waits or shows the tone at its
// own frequency (frame label + offset): never a ghost left at the offset it
// had before the retune. Frames come back once the tuning stops.
func TestIFSpectrumFollowsRetune(t *testing.T) {
	r := startEngine(t, Config{RetuneDelayS: -1})
	r.e.SetRxMode(ModeUSB)
	const tone = 7_101_500.0
	center := 7_100_000.0
	r.e.SetCenterHz(center)
	r.feedTone(t, tone-center, 0.01, 0.6)
	for len(r.e.IFSpectrum()) > 0 {
		<-r.e.IFSpectrum()
	}
	stop := make(chan struct{})
	got := make(chan []*SpectrumFrame)
	go func() {
		var fs []*SpectrumFrame
		for {
			select {
			case f := <-r.e.IFSpectrum():
				fs = append(fs, f)
			case <-stop:
				for len(r.e.IFSpectrum()) > 0 {
					fs = append(fs, <-r.e.IFSpectrum())
				}
				got <- fs
				return
			}
		}
	}()
	const stepHz, stepS = 50.0, 0.02 // 2.5 kHz/s: the tone crosses the window
	start := time.Now()
	for i := 0; i < 50; i++ {
		center += stepHz
		r.e.SetCenterHz(center)
		r.e.Sync(func() {})
		r.feedTone(t, tone-center, 0.01, stepS)
		time.Sleep(time.Until(start.Add(time.Duration(float64(i+1) * stepS * float64(time.Second)))))
	}
	for i := 0; i < 25; i++ {
		r.feedTone(t, tone-center, 0.01, stepS)
		time.Sleep(time.Until(start.Add(time.Duration(float64(50+i+1) * stepS * float64(time.Second)))))
	}
	close(stop)
	frames := <-got
	worst, after := 0.0, 0
	for _, f := range frames {
		best := 0
		for i, v := range f.Pan {
			if v > f.Pan[best] {
				best = i
			}
		}
		audio := -f.SpanHz/2 + (float64(best)+0.5)/float64(len(f.Pan))*f.SpanHz
		worst = max(worst, math.Abs(f.CenterHz+audio-tone))
		if math.Abs(f.CenterHz-center) < 1 {
			after++
		}
	}
	px := 2 * IFMinHalfSpanHz / float64(IFPixels)
	t.Logf("%d IF frames, worst tone error %.0f Hz (%.0f Hz/px), %d at the final tuning", len(frames), worst, px, after)
	if worst > 3*px {
		t.Errorf("an IF frame put the tone %.0f Hz off (%.0f Hz/px): smeared by the retune", worst, px)
	}
	if after < 3 {
		t.Errorf("only %d IF frames after the tuning stopped", after)
	}
}
