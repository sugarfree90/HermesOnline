// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/cmplx"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// SignalKind selects how a simulated signal is modulated.
type SignalKind int

const (
	SignalCarrier SignalKind = iota // steady carrier
	SignalCW                        // keyed carrier ("CQ" rhythm)
	SignalSSB                       // two-tone USB with a syllabic envelope
)

// SimSignal is a test signal at an absolute RF frequency. Because receivers
// see it at (FreqHz - NCO), it moves when the VFO is retuned.
type SimSignal struct {
	FreqHz float64
	DBm    float64 // level at the antenna (S9 = -73 dBm)
	Kind   SignalKind
}

// DefaultSimSignals covers 80/40/20 m with S9+20 carriers, CW and SSB.
func DefaultSimSignals() []SimSignal {
	return []SimSignal{
		{3_573_000, -73, SignalCW},
		{3_700_000, -63, SignalSSB},
		{7_074_000, -83, SignalCW},
		{7_100_000, -53, SignalCarrier}, // S9+20
		{7_120_000, -79, SignalCW},
		{7_150_000, -73, SignalSSB},
		{14_074_000, -85, SignalCW},
		{14_200_000, -53, SignalCarrier},
		{14_230_000, -70, SignalSSB},
	}
}

// SimConfig configures the simulator.
type SimConfig struct {
	Addr         string // UDP listen address (default "127.0.0.1:0")
	MAC          net.HardwareAddr
	VersionMajor byte // default 74
	VersionMinor byte // default 2
	NumRx        int  // receivers advertised in discovery (default 4)
	Signals      []SimSignal
	Calibration  Calibration
	// NoiseDBm is the noise floor at the antenna referred to 48 kHz
	// bandwidth (default -120 dBm).
	NoiseDBm float64
	Seed     uint64
	// IOBoard simulates the N2ADR HL2 IO board (Pico at I2C 0x1D, ID
	// register at 0x41) on I2C bus 2.
	IOBoard bool
}

// SimStats counts simulator traffic.
type SimStats struct {
	Discoveries  uint64
	Starts       uint64
	Stops        uint64
	EP2Packets   uint64
	EP2SeqErrors uint64
	EP6Sent      uint64
	BadPackets   uint64
}

// SimState is a snapshot of what the simulator received over EP2 and what
// it reports back.
type SimState struct {
	Running    bool
	Peer       netip.AddrPort
	Controls   Controls
	FilterMask byte // last register 0x00 C2 >> 1
	TxPeak     float64
	Telemetry  Telemetry
}

// Simulator is an in-process Hermes-Lite 2 speaking Protocol 1 over UDP.
type Simulator struct {
	cfg  SimConfig
	conn *net.UDPConn

	mu         sync.Mutex
	ctrl       Controls
	filterMask byte
	peer       netip.AddrPort
	running    bool
	paused     bool
	runGen     uint64
	tel        Telemetry
	swr        float64
	forceClip  bool
	tempC      float64
	txPeak     float64 // smoothed |IQ| peak of received TX samples
	ep2Expect  uint32
	ep2Have    bool
	txq        []float64 // TX IQ FIFO (48 kHz, interleaved) for the PureSignal paths
	cwxDown    bool      // CWX key state of the last sample
	cwxN       int64     // CWX key-stream samples seen while armed
	cwxEdges   []CWXEdge
	cwxLevel   float64   // fraction of key-down samples in the last packet
	cwxOn      time.Time // CW transmitter (key or hold) on until
	paCap      []complex128
	paPos      int
	paN        int
	i2cResp    []CC // command responses waiting for an EP6 status slot
	i2cBusyN   int  // answer the next N requests "busy"
	i2cReqs    int
	pico       [256]byte
	wideband   bool
	atuSince   time.Time // MOX time while the simulated tuner asks for RF

	discoveries, starts, stops, ep2, ep2SeqErr, ep6, bad atomic.Uint64

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewSimulator binds the simulator socket.
func NewSimulator(cfg SimConfig) (*Simulator, error) {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	if cfg.MAC == nil {
		cfg.MAC = net.HardwareAddr{0x00, 0x1C, 0xC0, 0xA2, 0x13, 0x37}
	}
	if cfg.VersionMajor == 0 {
		cfg.VersionMajor = 74
	}
	if cfg.VersionMinor == 0 {
		cfg.VersionMinor = 2
	}
	if cfg.NumRx == 0 {
		cfg.NumRx = 4
	}
	if cfg.Signals == nil {
		cfg.Signals = DefaultSimSignals()
	}
	if cfg.Calibration.BridgeVolt == 0 {
		cfg.Calibration = DefaultCalibration()
	}
	if cfg.NoiseDBm == 0 {
		cfg.NoiseDBm = -120
	}
	if cfg.Seed == 0 {
		cfg.Seed = 0x9E3779B97F4A7C15
	}
	a, err := net.ResolveUDPAddr("udp4", cfg.Addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", a)
	if err != nil {
		return nil, fmt.Errorf("hl2 sim: %w", err)
	}
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)
	s := &Simulator{cfg: cfg, conn: conn, ctrl: DefaultControls(), swr: 1.0, tempC: 30, paCap: make([]complex128, 1<<16)}
	s.pico[9], s.pico[10] = 1, 3 // Pico firmware 1.3
	s.ctrl.SampleRate, s.ctrl.NumRx = 48000, 1
	s.tel = Telemetry{TxAllow: true, FirmwareMajor: cfg.VersionMajor}
	return s, nil
}

// Addr is where clients should send (discovery and P1 traffic).
func (s *Simulator) Addr() netip.AddrPort {
	ap := s.conn.LocalAddr().(*net.UDPAddr).AddrPort()
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

// Start runs the simulator until Close or ctx ends.
func (s *Simulator) Start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.wg.Add(2)
	go func() { defer s.wg.Done(); s.recvLoop(ctx) }()
	go func() { defer s.wg.Done(); s.genLoop(ctx) }()
}

// Close stops the simulator.
func (s *Simulator) Close() error {
	if s.cancel != nil {
		s.cancel()
	}
	err := s.conn.Close()
	s.wg.Wait()
	return err
}

// SetSWR injects a load mismatch (1.0 = perfect match).
func (s *Simulator) SetSWR(swr float64) { s.mu.Lock(); s.swr = max(swr, 1); s.mu.Unlock() }

// SetADCClip forces the ADC overload flag.
func (s *Simulator) SetADCClip(on bool) { s.mu.Lock(); s.forceClip = on; s.mu.Unlock() }

// SetTempC sets the PA temperature (it keeps drifting with TX duty).
func (s *Simulator) SetTempC(c float64) { s.mu.Lock(); s.tempC = c; s.mu.Unlock() }

// Pause stops EP6 output without a stop command (simulates a link drop).
func (s *Simulator) Pause(on bool) { s.mu.Lock(); s.paused = on; s.mu.Unlock() }

// Stats returns traffic counters.
func (s *Simulator) Stats() SimStats {
	return SimStats{
		Discoveries: s.discoveries.Load(), Starts: s.starts.Load(), Stops: s.stops.Load(),
		EP2Packets: s.ep2.Load(), EP2SeqErrors: s.ep2SeqErr.Load(), EP6Sent: s.ep6.Load(), BadPackets: s.bad.Load(),
	}
}

// State returns a snapshot of the simulated radio.
func (s *Simulator) State() SimState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SimState{Running: s.running, Peer: s.peer, Controls: s.ctrl, FilterMask: s.filterMask, TxPeak: s.txPeak, Telemetry: s.tel}
}

// --- receive side ----------------------------------------------------------

func (s *Simulator) recvLoop(ctx context.Context) {
	var buf [2048]byte
	var f EP2Frame
	reply := make([]byte, DiscoveryReply)
	for ctx.Err() == nil {
		n, from, err := s.conn.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		p := buf[:n]
		if n < 4 || p[0] != 0xEF || p[1] != 0xFE {
			s.bad.Add(1)
			continue
		}
		switch {
		case p[2] == 0x02 && n >= DiscoverySize: // discovery
			s.discoveries.Add(1)
			s.mu.Lock()
			busy := s.running
			s.mu.Unlock()
			r := Radio{MAC: s.cfg.MAC, Busy: busy, BoardID: BoardHermesLite, VersionMajor: s.cfg.VersionMajor,
				VersionMinor: s.cfg.VersionMinor, NumRx: s.cfg.NumRx}
			_, _ = s.conn.WriteToUDPAddrPort(BuildDiscoveryReply(reply, r), from)
		case p[2] == 0x04 && n >= StartStopSize: // start / stop
			s.mu.Lock()
			if p[3]&StartIQ != 0 {
				if !s.running || s.peer != from {
					s.starts.Add(1)
					s.running, s.peer = true, from
					s.runGen++
				}
				s.wideband = p[3]&StartWideband != 0
			} else {
				if s.running {
					s.stops.Add(1)
				}
				s.running = false
				s.ep2Have = false
			}
			s.mu.Unlock()
		case p[2] == 0x01 && n == PacketSize && p[3] == EP2:
			if err := ParseEP2(p, &f); err != nil {
				s.bad.Add(1)
				continue
			}
			s.ep2.Add(1)
			s.applyEP2(&f)
		default:
			s.bad.Add(1)
		}
	}
}

func (s *Simulator) applyEP2(f *EP2Frame) {
	peak := 0.0
	for _, v := range f.IQ {
		peak = max(peak, math.Abs(v))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ep2Have && f.Seq != s.ep2Expect {
		s.ep2SeqErr.Add(1)
	}
	s.ep2Expect, s.ep2Have = f.Seq+1, true
	for _, cc := range f.CC {
		if cc[0]&0x80 != 0 && (cc[0]>>1)&0x3F == RegI2C2 {
			s.ctrl.MOX = cc[0]&1 != 0
			s.i2cLocked(binary.BigEndian.Uint32(cc[1:5]))
			continue
		}
		prevRate, prevNrx := s.ctrl.SampleRate, s.ctrl.NumRx
		s.ctrl.DecodeCC(cc)
		if (cc[0]>>1)&0x3F == RegConfig {
			s.filterMask = cc[2] >> 1
			if s.running && (prevRate != s.ctrl.SampleRate || prevNrx != s.ctrl.NumRx) {
				s.runGen++ // re-pace the generator
			}
		}
	}
	if s.pico[7] == 0xEE && s.ctrl.MOX { // simulated ATU: tuned after 1 s of carrier
		if s.atuSince.IsZero() {
			s.atuSince = time.Now()
		} else if time.Since(s.atuSince) > time.Second {
			s.pico[7] = 0
		}
	}
	s.applyCWX(f)
	if s.ctrl.MOX {
		s.txPeak = 0.8*s.txPeak + 0.2*peak
		if len(s.txq) < 2*simTxFIFO {
			s.txq = append(s.txq, f.IQ[:]...)
		}
	} else {
		s.txPeak = 0
		s.txq = s.txq[:0]
	}
}

// --- PureSignal model ----------------------------------------------------------

const (
	simTxFIFO = 9600 // TX samples buffered for the DAC model (200 ms)
	// SimPSRefPeak is the DDC3 (TX DAC) level of a full-scale TX IQ sample:
	// the HL2 hardware peak to give PureSignal (SetPSHWPeak).
	SimPSRefPeak = 0.233
	// simPSFbGain scales the PA output into DDC2 at -12 dB TX PGA gain so a
	// full-drive two-tone gives a WDSP feedback level around 150 of 256.
	simPSFbGain = 0.175
)

// simPA is the simulated HL2 PA: Saleh-type AM/AM compression (-1.9 dB at
// full drive) and AM/PM (14 degrees at full drive), enough IMD for
// PureSignal to have something to correct.
func simPA(x complex128) complex128 {
	r := cmplx.Abs(x)
	if r == 0 {
		return 0
	}
	a := r / (1 + 0.25*r*r)
	ph := cmplx.Phase(x) + 0.25*r*r
	return cmplx.Rect(a, ph)
}

// PAOutput returns the last n simulated PA output samples (at the RX rate,
// baseband around the TX frequency) captured while PureSignal + MOX.
func (s *Simulator) PAOutput(n int) []complex128 {
	s.mu.Lock()
	defer s.mu.Unlock()
	n = min(n, s.paN, len(s.paCap))
	out := make([]complex128, n)
	for i := range out {
		out[i] = s.paCap[(s.paPos-n+i+len(s.paCap))%len(s.paCap)]
	}
	return out
}

// ResetPAOutput clears the PA capture.
func (s *Simulator) ResetPAOutput() { s.mu.Lock(); s.paN = 0; s.mu.Unlock() }

// psDAC interpolates the 48 kHz TX stream to the RX rate.
type psDAC struct {
	ph        float64
	prev, cur complex128
	buf       []float64
	pos       int
}

func (d *psDAC) next(step float64) complex128 {
	d.ph += step
	for d.ph >= 1 {
		d.ph--
		d.prev = d.cur
		if d.pos+1 < len(d.buf) {
			d.cur = complex(d.buf[d.pos], d.buf[d.pos+1])
			d.pos += 2
		} else {
			d.cur = 0 // FIFO underrun: DAC idle
		}
	}
	return d.prev + (d.cur-d.prev)*complex(d.ph, 0)
}

// --- generate side -----------------------------------------------------------

type simOsc struct{ re, im float64 }

func (s *Simulator) genLoop(ctx context.Context) {
	var (
		pkt    [PacketSize]byte
		seq    uint32
		gen    uint64 = math.MaxUint64
		t0     time.Time
		sent   int64
		addr   byte
		rng    = s.cfg.Seed
		osc    [MaxReceivers][]simOsc
		sigT   float64 // seconds of signal time (for keying envelopes)
		lastTs = time.Now()
		dac    psDAC
		ep4Seq uint32
		wb     simWideband
	)
	for r := range osc {
		osc[r] = make([]simOsc, 2*len(s.cfg.Signals))
		for i := range osc[r] {
			osc[r][i] = simOsc{1, 0}
		}
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.mu.Lock()
		running, paused, peer, g := s.running, s.paused, s.peer, s.runGen
		k := s.ctrl
		s.mu.Unlock()
		now := time.Now()
		s.updateThermal(now.Sub(lastTs).Seconds())
		lastTs = now
		if !running {
			gen = math.MaxUint64
			continue
		}
		if g != gen { // (re)start: HL2 resets the EP6 sequence number on run
			gen, t0, sent, seq = g, now, 0, 0
		}
		nrx := min(max(k.NumRx, 1), MaxReceivers)
		spp := SamplesPerPacket(nrx)
		due := int64(now.Sub(t0).Seconds() * float64(k.SampleRate) / float64(spp))
		if due-sent > 200 { // stalled (debugger, overload): skip ahead
			sent = due - 200
		}
		if paused {
			sent = due
			continue
		}
		s.mu.Lock()
		wide := s.wideband
		s.mu.Unlock()
		code, _ := SampleRateCode(k.SampleRate)
		bsEvery := int64(nrx) << code // usopenhpsdr1.v set_bs_cnt
		for ; sent < due; sent++ {
			s.buildEP6(pkt[:], seq, &k, nrx, &addr, &rng, &osc, &sigT, &dac)
			seq++
			if _, err := s.conn.WriteToUDPAddrPort(pkt[:], peer); err == nil {
				s.ep6.Add(1)
			}
			if wide && sent%bsEvery == bsEvery-1 {
				s.buildEP4(pkt[:], ep4Seq, &k, &wb, &rng)
				ep4Seq++
				_, _ = s.conn.WriteToUDPAddrPort(pkt[:], peer)
			}
		}
	}
}

// updateThermal advances PA temperature, power and FIFO readings.
func (s *Simulator) updateThermal(dt float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.ctrl
	t := &s.tel
	fwd := 0.0
	if k.MOX && k.PAEnabled {
		a := StepGain(k.DriveLevel) * s.txPeak
		fwd = 5.0 * a * a // HL2: ~5 W at full drive into the PA
	}
	if s.cwxLevel > 0 && k.PAEnabled { // FPGA CW carrier: full scale times the drive step
		a := StepGain(k.DriveLevel)
		fwd = 5.0 * a * a * s.cwxLevel
	}
	g := (s.swr - 1) / (s.swr + 1)
	rev := fwd * g * g
	if k.MOX && k.PAEnabled {
		s.tempC += dt * (0.4 + 0.6*fwd/5.0)
		t.PACurrentA = 0.25 + 0.15*fwd
		t.TxFifoMs = float64(k.TxLatencyMs)
	} else {
		s.tempC -= dt * 0.2 * (s.tempC - 30) / 10
		t.PACurrentA = 0
		t.TxFifoMs = 0
		if k.MOX {
			t.TxFifoMs = float64(k.TxLatencyMs)
		}
	}
	s.tempC = min(max(s.tempC, -10), 100)
	t.TempC = s.tempC
	t.FwdW, t.RevW = fwd, rev
	t.TempRaw = RawForTempC(s.tempC)
	t.FwdRaw = s.cfg.Calibration.RawForWatts(fwd)
	t.RevRaw = s.cfg.Calibration.RawForWatts(rev)
	t.BiasRaw = RawForPACurrentA(t.PACurrentA)
	t.PTT = false
}

func xorshift(x *uint64) float64 {
	*x ^= *x << 13
	*x ^= *x >> 7
	*x ^= *x << 17
	return float64(*x>>11)/float64(1<<53) - 0.5 // uniform [-0.5, 0.5)
}

func gauss(x *uint64) float64 { // sum of 4 uniforms, unit variance
	return (xorshift(x) + xorshift(x) + xorshift(x) + xorshift(x)) * math.Sqrt(3)
}

const simFullScaleDBm = -10.0 // ADC full scale referred to the antenna at 0 dB LNA

const maxSimSignals = 16 // signals beyond this are ignored

func put24(b []byte, v float64) bool {
	clip := false
	if v >= 1 {
		v, clip = 8388607.0/8388608.0, true
	} else if v < -1 {
		v, clip = -1, true
	}
	x := int32(math.Round(v * 8388608.0))
	x = min(x, 8388607)
	b[0], b[1], b[2] = byte(x>>16), byte(x>>8), byte(x)
	return clip
}

// cwPattern alternates key-down / key-up lengths in 60 ms dits ("C Q").
var cwPattern = [...]int{3, 1, 1, 1, 3, 1, 1, 3, 3, 1, 3, 1, 1, 1, 3}

func cwKey(t float64) bool { // ~20 wpm, repeating every 3 s
	pattern := cwPattern[:]
	u := int(math.Mod(t, 3.0) / 0.06)
	i := 0
	for p, l := range pattern {
		if u < i+l {
			return p%2 == 0
		}
		i += l
	}
	return false
}

func (s *Simulator) buildEP6(pkt []byte, seq uint32, k *Controls, nrx int, addr *byte, rng *uint64,
	osc *[MaxReceivers][]simOsc, sigT *float64, dac *psDAC) {
	pkt[0], pkt[1], pkt[2], pkt[3] = 0xEF, 0xFE, 0x01, EP6
	binary.BigEndian.PutUint32(pkt[4:8], seq)
	rate := float64(k.SampleRate)
	spr := SamplesPerSubframe(nrx)
	stride := 6*nrx + 2
	gainDB := float64(k.LNAGainDB)
	noise := math.Pow(10, (s.cfg.NoiseDBm+gainDB-simFullScaleDBm)/20) * math.Sqrt(rate/48000) / math.Sqrt2

	s.mu.Lock()
	tel := s.tel
	forceClip := s.forceClip
	// PureSignal + MOX (radio.v: mix2_2.adc = tx_data_dac): DDC1 and DDC3
	// see the TX DAC, DDC2 the PA output through the TX-time PGA gain.
	ps := k.PureSignal && k.MOX && nrx == 4
	if ps {
		need := 2 * (SamplesPerPacket(nrx)*TxRate/int(rate) + 2)
		take := min(need, len(s.txq))
		// keep the unread tail of the previous packet's DAC samples
		dac.buf = append(dac.buf[:0], dac.buf[dac.pos:]...)
		dac.buf = append(dac.buf, s.txq[:take]...)
		s.txq = s.txq[:copy(s.txq, s.txq[take:])]
		dac.pos = 0
	} else {
		dac.buf, dac.pos, dac.ph, dac.prev, dac.cur = dac.buf[:0], 0, 0, 0, 0
	}
	s.mu.Unlock()
	drive := StepGain(k.DriveLevel)
	if !k.PAEnabled {
		drive *= 0.05 // PA off: only the driver stage
	}
	fbGain := simPSFbGain * math.Pow(10, float64(k.TxLNAGainDB-MinLNAGainDB)/20)
	var paOut []complex128
	if ps {
		paOut = make([]complex128, 0, SamplesPerPacket(nrx))
	}

	// Per-packet precompute: which signals each receiver hears, their
	// amplitude and per-sample phasor rotation for each tone.
	type tone struct {
		cs, sn float64
		idx    int // oscillator slot
	}
	type active struct {
		amp   float64
		kind  SignalKind
		tones [2]tone
		nt    int
	}
	var act [MaxReceivers][maxSimSignals]active
	var nact [MaxReceivers]int
	for r := 0; r < nrx; r++ {
		nco := float64(k.RxFreqHz[r])
		for si, sg := range s.cfg.Signals {
			if si >= maxSimSignals {
				break
			}
			offHz := sg.FreqHz - nco
			if math.Abs(offHz) > rate*0.48 {
				continue
			}
			a := active{amp: math.Pow(10, (sg.DBm+gainDB-simFullScaleDBm)/20), kind: sg.Kind, nt: 1}
			freqs := [2]float64{offHz, 0}
			if sg.Kind == SignalSSB {
				freqs = [2]float64{offHz + 700, offHz + 1900}
				a.nt = 2
			}
			for ti := 0; ti < a.nt; ti++ {
				sn, cs := math.Sincos(2 * math.Pi * freqs[ti] / rate)
				a.tones[ti] = tone{cs: cs, sn: sn, idx: 2*si + ti}
			}
			act[r][nact[r]] = a
			nact[r]++
		}
	}

	clipped := false
	dt := 1 / rate
	for sub := 0; sub < 2; sub++ {
		off := subframe0 + sub*SubframeSize
		b := pkt[off : off+SubframeSize]
		b[0], b[1], b[2] = 0x7F, 0x7F, 0x7F
		d := b[8:]
		for i := 0; i < spr; i++ {
			rec := d[i*stride : i*stride+stride]
			key := cwKey(*sigT)
			env := 0.6 + 0.4*math.Sin(2*math.Pi*3**sigT) // SSB syllabic envelope
			for r := 0; r < nrx; r++ {
				vi, vq := noise*gauss(rng), noise*gauss(rng)
				for ai := 0; ai < nact[r]; ai++ {
					a := &act[r][ai]
					amp := a.amp
					switch a.kind {
					case SignalCW:
						if !key {
							amp = 0
						}
					case SignalSSB:
						amp *= env / 2
					}
					for ti := 0; ti < a.nt; ti++ {
						t := &a.tones[ti]
						o := &osc[r][t.idx]
						o.re, o.im = o.re*t.cs-o.im*t.sn, o.re*t.sn+o.im*t.cs
						vi += amp * o.re
						// HL2 wire convention (as WDSP RXA expects it): a
						// signal above the NCO arrives as (cos, -sin).
						vq -= amp * o.im
					}
				}
				c1 := put24(rec[6*r:], vi)
				c2 := put24(rec[6*r+3:], vq)
				clipped = clipped || c1 || c2
			}
			if ps {
				x := dac.next(float64(TxRate) / rate)
				y := simPA(x * complex(drive, 0))
				paOut = append(paOut, y)
				ref := x * SimPSRefPeak
				fb := y * complex(fbGain, 0)
				for _, r := range [...]int{1, 3} {
					put24(rec[6*r:], real(ref))
					put24(rec[6*r+3:], imag(ref))
				}
				put24(rec[12:], real(fb)+noise*gauss(rng))
				put24(rec[15:], imag(fb)+noise*gauss(rng))
			}
			rec[6*nrx], rec[6*nrx+1] = 0, 0 // mic
			*sigT += dt
		}
		tel.ADCClip = forceClip || clipped
		cc := StatusCC(*addr, &tel)
		s.mu.Lock()
		if len(s.i2cResp) > 0 {
			cc = s.i2cResp[0]
			s.i2cResp = s.i2cResp[1:]
		}
		s.mu.Unlock()
		copy(b[3:8], cc[:])
		*addr = (*addr + 1) & 3
	}
	if ps && len(paOut) > 0 {
		s.mu.Lock()
		for _, y := range paOut {
			s.paCap[s.paPos] = y
			s.paPos = (s.paPos + 1) % len(s.paCap)
		}
		s.paN = min(s.paN+len(paOut), len(s.paCap))
		s.mu.Unlock()
	}
	// keep oscillators on the unit circle
	for r := 0; r < nrx; r++ {
		for i := range osc[r] {
			o := &osc[r][i]
			m := math.Hypot(o.re, o.im)
			if m > 0 {
				o.re, o.im = o.re/m, o.im/m
			}
		}
	}
}

// --- I2C bus 2 ----------------------------------------------------------------

// SetI2CBusy makes the next n I2C requests answer "busy" (address 0x3F).
func (s *Simulator) SetI2CBusy(n int) { s.mu.Lock(); s.i2cBusyN = n; s.mu.Unlock() }

// PicoReg returns a register of the simulated IO board.
func (s *Simulator) PicoReg(r byte) byte { s.mu.Lock(); defer s.mu.Unlock(); return s.pico[r] }

// SetPicoReg sets a register of the simulated IO board (status inputs etc).
func (s *Simulator) SetPicoReg(r, v byte) { s.mu.Lock(); s.pico[r] = v; s.mu.Unlock() }

// I2CRequests counts I2C requests received (busy answers included).
func (s *Simulator) I2CRequests() int { s.mu.Lock(); defer s.mu.Unlock(); return s.i2cReqs }

// i2cLocked executes one bus-2 request (s.mu held) and queues the answer.
func (s *Simulator) i2cLocked(cmd uint32) {
	s.i2cReqs++
	resp := CC{0x80 | RegI2C2<<1}
	if s.i2cBusyN > 0 {
		s.i2cBusyN--
		resp[0] = 0x80 | RegI2CBusy<<1
		binary.BigEndian.PutUint32(resp[1:5], cmd)
		s.i2cResp = append(s.i2cResp, resp)
		return
	}
	op, addr, reg, val := cmd>>24, byte(cmd>>16)&0x7F, byte(cmd>>8), byte(cmd)
	data := cmd // a write echoes the command
	if op == i2cCmdRead {
		data = 0
		for i := 3; i >= 0; i-- {
			var v byte
			switch {
			case s.cfg.IOBoard && addr == 0x41:
				v = 0xF1 // IO board hardware ID, revision 1
			case s.cfg.IOBoard && addr == 0x1D:
				v = s.pico[reg+byte(i)]
			}
			data = data<<8 | uint32(v)
		}
	} else if op == i2cCmdWrite && s.cfg.IOBoard && addr == 0x1D {
		s.pico[reg] = val
		if reg == 7 && val == 1 {
			s.pico[7], s.atuSince = 0xEE, time.Time{} // tuner: "give me RF"
		}
	}
	binary.BigEndian.PutUint32(resp[1:5], data)
	if len(s.i2cResp) < 8 {
		s.i2cResp = append(s.i2cResp, resp)
	}
}

// --- EP4 wideband ---------------------------------------------------------------

type simWideband struct {
	osc []simOsc // one phasor per signal at 76.8 MHz
	rot []simOsc
}

// buildEP4 synthesises 512 raw ADC samples (all signals as real carriers at
// their absolute frequency) in the gateware's EP4 format.
func (s *Simulator) buildEP4(pkt []byte, seq uint32, k *Controls, wb *simWideband, rng *uint64) {
	pkt[0], pkt[1], pkt[2], pkt[3] = 0xEF, 0xFE, 0x01, EP4
	binary.BigEndian.PutUint32(pkt[4:8], seq)
	n := min(len(s.cfg.Signals), maxSimSignals)
	if len(wb.osc) != n {
		wb.osc, wb.rot = make([]simOsc, n), make([]simOsc, n)
		for i := 0; i < n; i++ {
			sn, cs := math.Sincos(2 * math.Pi * s.cfg.Signals[i].FreqHz / WidebandRate)
			wb.osc[i], wb.rot[i] = simOsc{1, 0}, simOsc{cs, sn}
		}
	}
	gainDB := float64(k.LNAGainDB)
	amps := make([]float64, n)
	for i := 0; i < n; i++ {
		amps[i] = math.Pow(10, (s.cfg.Signals[i].DBm+gainDB-simFullScaleDBm)/20)
	}
	// thermal noise across the full 38.4 MHz (the RX noise is per 48 kHz)
	noise := math.Pow(10, (s.cfg.NoiseDBm+gainDB-simFullScaleDBm)/20) * math.Sqrt(WidebandRate/2/48000)
	for i := 0; i < widebandPerPkt; i++ {
		v := noise * gauss(rng)
		for j := 0; j < n; j++ {
			o, r := &wb.osc[j], wb.rot[j]
			o.re, o.im = o.re*r.re-o.im*r.im, o.re*r.im+o.im*r.re
			v += amps[j] * o.re
		}
		x := int16(min(max(math.Round(v*2048), -2048), 2047)) << 4
		binary.LittleEndian.PutUint16(pkt[widebandPayload+2*i:], uint16(x))
	}
	for j := range wb.osc {
		m := math.Hypot(wb.osc[j].re, wb.osc[j].im)
		wb.osc[j].re, wb.osc[j].im = wb.osc[j].re/m, wb.osc[j].im/m
	}
}

// --- CWX model -------------------------------------------------------------------

// CWXEdge is a key transition in the simulated CWX stream: At counts 48 kHz
// key-stream samples since the simulator started.
type CWXEdge struct {
	At   int64
	Down bool
}

// applyCWX follows the FPGA's CWX input (register 0x0F latch, MOX off):
// I[0] keys the carrier, I[3] holds TX between elements. Caller holds s.mu.
func (s *Simulator) applyCWX(f *EP2Frame) {
	if !s.ctrl.CWX || s.ctrl.MOX {
		if s.cwxDown {
			s.cwxEdge(false)
		}
		s.cwxLevel = 0
		return
	}
	keyed, hold := 0, false
	for _, v := range f.RawI {
		down := v&CWXKeyBit != 0
		hold = hold || down || v&CWXHoldBit != 0
		if down != s.cwxDown {
			s.cwxEdge(down)
		}
		if down {
			keyed++
		}
		s.cwxN++
	}
	s.cwxLevel = float64(keyed) / TxSamplesPerPkt
	if hold {
		s.cwxOn = time.Now().Add(time.Duration(s.ctrl.CWHangMs) * time.Millisecond)
	}
}

func (s *Simulator) cwxEdge(down bool) {
	s.cwxDown = down
	if len(s.cwxEdges) < 8192 {
		s.cwxEdges = append(s.cwxEdges, CWXEdge{At: s.cwxN, Down: down})
	}
}

// CWXEdges returns the key transitions seen so far.
func (s *Simulator) CWXEdges() []CWXEdge {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CWXEdge(nil), s.cwxEdges...)
}

// CWXTransmitting reports whether the simulated FPGA is in CW TX (key down,
// hold, or within the hang time).
func (s *Simulator) CWXTransmitting() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwxDown || time.Now().Before(s.cwxOn)
}
