// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// State of the Protocol 1 connection.
type State int32

const (
	StateStopped  State = iota // not started / closed
	StateStarting              // stop -> prime EP2 -> start, waiting for EP6
	StateRunning               // EP6 flowing
	StateSleeping              // stream stopped on purpose (Sleep) until Wake
)

func (s State) String() string {
	switch s {
	case StateStopped:
		return "stopped"
	case StateStarting:
		return "starting"
	case StateRunning:
		return "running"
	case StateSleeping:
		return "sleeping"
	}
	return fmt.Sprintf("State(%d)", int32(s))
}

// Config configures a Client.
type Config struct {
	// Radio is the HL2 address (port 1024), from Discover or HL2_HOST.
	Radio netip.AddrPort
	// LocalAddr optionally binds the client socket ("" = any).
	LocalAddr string
	// Controls is the initial radio state (DefaultControls if zero).
	Controls Controls
	// Calibration of the power bridge (DefaultCalibration if zero).
	Calibration Calibration
	// RxRingSamples per receiver (default 65536 complex samples).
	RxRingSamples int
	// TxRingSamples at 48 kHz (default 24000 = 500 ms).
	TxRingSamples int
	// RxTimeout: silence after which the client restarts the stream
	// (default 2 s).
	RxTimeout time.Duration
	// StartTimeout per start attempt before retrying (default 1 s).
	StartTimeout time.Duration
	// Wideband also requests EP4 bandscope data.
	Wideband bool
	// Logf receives state changes (nil = silent).
	Logf func(format string, args ...any)
}

// Stats are cumulative counters.
type Stats struct {
	EP6Packets      uint64
	EP6Lost         uint64 // sequence gaps
	EP6OutOfOrder   uint64
	EP6Bad          uint64 // malformed packets from the radio
	EP4Packets      uint64
	EP2Packets      uint64
	TxUnderruns     uint64 // EP2 packets sent short of TX samples while MOX
	Restarts        uint64
	Sleeps          uint64               // times Sleep stopped the stream
	RxDropped       [MaxReceivers]uint64 // ring overflow (DSP too slow)
	TxDropped       uint64
	I2CTimeouts     uint64
	I2CBusy         uint64 // "busy" answers (request re-sent)
	WidebandBlocks  uint64 // complete 2048-sample EP4 blocks delivered
	WidebandDropped uint64 // blocks dropped (consumer slow / sequence gap)
}

// Client is a Protocol 1 client for one HL2.
//
// Concurrency: rxLoop only decodes EP6 and pushes into rings; txLoop only
// builds and sends EP2 when RX credit says a packet is due; the controller
// goroutine runs the start/stop state machine. None of them waits on DSP,
// WebRTC or WebSocket consumers.
type Client struct {
	cfg  Config
	conn *net.UDPConn

	state atomic.Int32
	gen   atomic.Uint64 // bumped on every (re)start; rxLoop resets per gen
	// accept gates rxLoop: false while stopping/priming so late packets of
	// the previous stream cannot mark the new one as running.
	accept atomic.Bool

	ctrlMu    sync.Mutex
	ctrl      Controls
	rxDirty   uint8 // receivers whose NCO changed: sent ahead of the carousel (ctrlMu)
	restartCh chan struct{}

	// Sleep mode: sleepWanted is the requested state; sleepCh / wakeCh only
	// make the controller look at it again.
	sleepWanted     atomic.Bool
	sleepCh, wakeCh chan struct{}
	sleeps          atomic.Uint64

	activeRate atomic.Int64
	activeNrx  atomic.Int32

	rx [MaxReceivers]*IQRing
	tx *IQRing

	telMu sync.Mutex
	tel   Telemetry
	cal   Calibration
	// highest instantaneous bridge readings since TakePowerPeaks (TX log)
	fwdPk, revPk float64

	lastRx    atomic.Int64 // unix nanos of last EP6
	runningCh chan struct{}

	// EP2 sender state, guarded by txMu (txLoop and the controller's
	// priming both send EP2).
	txMu     sync.Mutex
	ep2Seq   uint32
	ep2Buf   [PacketSize]byte
	txIQ     [2 * TxSamplesPerPkt]float64
	carousel []byte
	carIdx   int
	cwx      cwxState

	txPending atomic.Int64
	txWake    chan struct{}

	ep6, ep6Lost, ep6OOO, ep6Bad, ep4, ep2, txUnder, restarts atomic.Uint64

	// I2C bus 2 (i2c.go)
	i2cSem                chan struct{}
	i2cMu                 sync.Mutex
	i2cPend               *i2cReq
	i2cQuiet, i2cLastSend time.Time
	i2cTimeouts, i2cBusy  atomic.Uint64

	// EP4 wideband bandscope (wideband.go)
	wideband          atomic.Bool
	wbOut, wbFree     chan []float32
	wbBuf             []float32
	wbN               int
	wbSeq             uint32
	wbBlocks, wbDrops atomic.Uint64

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewClient validates cfg and returns an unstarted client.
func NewClient(cfg Config) (*Client, error) {
	if !cfg.Radio.IsValid() {
		return nil, errors.New("hl2: radio address required")
	}
	if cfg.Controls.SampleRate == 0 {
		cfg.Controls = DefaultControls()
	}
	if _, err := SampleRateCode(cfg.Controls.SampleRate); err != nil {
		return nil, err
	}
	if cfg.Controls.NumRx < 1 || cfg.Controls.NumRx > MaxReceivers {
		return nil, ErrNumRx
	}
	if cfg.Calibration.BridgeVolt == 0 {
		cfg.Calibration = DefaultCalibration()
	}
	if cfg.RxRingSamples <= 0 {
		cfg.RxRingSamples = 1 << 16
	}
	if cfg.TxRingSamples <= 0 {
		cfg.TxRingSamples = TxRate / 2
	}
	if cfg.RxTimeout <= 0 {
		cfg.RxTimeout = 2 * time.Second
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = time.Second
	}
	c := &Client{
		cfg:       cfg,
		ctrl:      cfg.Controls,
		restartCh: make(chan struct{}, 1),
		sleepCh:   make(chan struct{}, 1),
		wakeCh:    make(chan struct{}, 1),
		runningCh: make(chan struct{}, 1),
		txWake:    make(chan struct{}, 1),
		tx:        NewIQRing(cfg.TxRingSamples),
		i2cSem:    make(chan struct{}, 1),
		wbOut:     make(chan []float32, WidebandQueue),
		wbFree:    make(chan []float32, WidebandQueue+2),
	}
	for i := 0; i < WidebandQueue+2; i++ {
		c.wbFree <- make([]float32, WidebandBlock)
	}
	c.wideband.Store(cfg.Wideband)
	for r := range c.rx {
		c.rx[r] = NewIQRing(cfg.RxRingSamples)
	}
	c.tel = Telemetry{SWR: 1, TxAllow: true}
	c.cal = cfg.Calibration
	c.ctrl.OCBands = CloneOCBands(cfg.Controls.OCBands)
	c.carousel = c.ctrl.Carousel(make([]byte, 0, 32))
	return c, nil
}

func (c *Client) logf(format string, args ...any) {
	if c.cfg.Logf != nil {
		c.cfg.Logf(format, args...)
	}
}

// Start opens the socket and runs the connection until Close or ctx ends.
func (c *Client) Start(ctx context.Context) error {
	c.ctrlMu.Lock()
	if c.cancel != nil {
		c.ctrlMu.Unlock()
		return errors.New("hl2: client already started")
	}
	c.ctrlMu.Unlock()
	laddr := &net.UDPAddr{}
	if c.cfg.LocalAddr != "" {
		a, err := net.ResolveUDPAddr("udp4", c.cfg.LocalAddr)
		if err != nil {
			return err
		}
		laddr = a
	}
	conn, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		return fmt.Errorf("hl2: socket: %w", err)
	}
	if conn.SetReadBuffer(4<<20) != nil {
		_ = conn.SetReadBuffer(1 << 20)
	}
	_ = conn.SetWriteBuffer(64 << 10)
	c.conn = conn

	ctx, cancel := context.WithCancel(ctx)
	c.ctrlMu.Lock()
	c.cancel = cancel
	c.ctrlMu.Unlock()
	c.wg.Add(3)
	go func() { defer c.wg.Done(); c.rxLoop(ctx) }()
	go func() { defer c.wg.Done(); c.txLoop(ctx) }()
	go func() { defer c.wg.Done(); c.controller(ctx) }()
	return nil
}

// Close stops the stream (EF FE 04 00), ends all goroutines and closes the
// socket.
func (c *Client) Close() error {
	c.ctrlMu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.ctrlMu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	err := c.conn.Close() // wake rxLoop immediately instead of waiting for ReadDeadline
	c.wg.Wait()
	return err
}

// State returns the connection state.
func (c *Client) State() State { return State(c.state.Load()) }

// RxRing returns receiver r's IQ ring (interleaved I,Q at the RX rate).
func (c *Client) RxRing(r int) *IQRing { return c.rx[r] }

// TxRing returns the TX IQ ring (interleaved I,Q at 48 kHz, |x| <= 1)
// that txLoop drains into EP2 while MOX is on.
func (c *Client) TxRing() *IQRing { return c.tx }

// ActiveSampleRate / ActiveNumRx are the values of the running stream.
func (c *Client) ActiveSampleRate() int { return int(c.activeRate.Load()) }
func (c *Client) ActiveNumRx() int      { return int(c.activeNrx.Load()) }

// Telemetry returns the latest decoded status.
func (c *Client) Telemetry() Telemetry {
	c.telMu.Lock()
	t := c.tel
	c.telMu.Unlock()
	return t
}

// TakePowerPeaks returns the highest instantaneous forward and reflected
// power since the previous call and starts over. The smoothed readings and
// a 20 Hz meter tick both miss the short peaks of speech.
func (c *Client) TakePowerPeaks() (fwdW, revW float64) {
	c.telMu.Lock()
	fwdW, revW = c.fwdPk, c.revPk
	c.fwdPk, c.revPk = 0, 0
	c.telMu.Unlock()
	return fwdW, revW
}

// Stats returns cumulative counters.
func (c *Client) Stats() Stats {
	s := Stats{
		EP6Packets: c.ep6.Load(), EP6Lost: c.ep6Lost.Load(), EP6OutOfOrder: c.ep6OOO.Load(),
		EP6Bad: c.ep6Bad.Load(), EP4Packets: c.ep4.Load(), EP2Packets: c.ep2.Load(),
		TxUnderruns: c.txUnder.Load(), Restarts: c.restarts.Load(), Sleeps: c.sleeps.Load(), TxDropped: c.tx.Dropped(),
		I2CTimeouts: c.i2cTimeouts.Load(), I2CBusy: c.i2cBusy.Load(),
		WidebandBlocks: c.wbBlocks.Load(), WidebandDropped: c.wbDrops.Load(),
	}
	for r := range c.rx {
		s.RxDropped[r] = c.rx[r].Dropped()
	}
	return s
}

// --- controls -----------------------------------------------------------

// Controls returns a copy of the current radio state.
func (c *Client) Controls() Controls {
	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()
	out := c.ctrl
	out.OCBands = CloneOCBands(c.ctrl.OCBands)
	return out
}

func (c *Client) update(fn func(*Controls)) {
	c.ctrlMu.Lock()
	fn(&c.ctrl)
	c.ctrlMu.Unlock()
}

// SetRxFreq tunes receiver r's NCO.
func (c *Client) SetRxFreq(r int, hz uint32) {
	if r >= 0 && r < MaxReceivers {
		c.ctrlMu.Lock()
		if c.ctrl.RxFreqHz[r] != hz {
			c.ctrl.RxFreqHz[r] = hz
			c.rxDirty |= 1 << r
		}
		c.ctrlMu.Unlock()
	}
}

// SetTxFreq tunes the TX NCO.
func (c *Client) SetTxFreq(hz uint32) { c.update(func(k *Controls) { k.TxFreqHz = hz }) }

// SetMOX keys or unkeys the transmitter. Unkeying discards queued TX IQ.
func (c *Client) SetMOX(on bool) {
	c.update(func(k *Controls) { k.MOX = on })
	if !on {
		c.tx.Reset()
	}
}

// SetPower sets output power as a fraction 0..1 (hybrid drive).
func (c *Client) SetPower(frac float64) {
	lvl, s := ComputeDrive(frac)
	c.update(func(k *Controls) { k.DriveLevel, k.IQScale = lvl, s })
}

// SetPAEnabled switches the HL2 PA.
func (c *Client) SetPAEnabled(on bool) { c.update(func(k *Controls) { k.PAEnabled = on }) }

// SetLNAGain sets RX LNA gain (-12..+48 dB).
func (c *Client) SetLNAGain(db int) {
	c.update(func(k *Controls) { k.LNAGainDB = min(max(db, MinLNAGainDB), MaxLNAGainDB) })
}

// SetPureSignal sets the PureSignal enable bit and the TX-time PGA gain.
// The receiver count (4 for PureSignal) is set separately with SetNumRx.
func (c *Client) SetPureSignal(on bool, txLNADB int) {
	c.update(func(k *Controls) {
		k.PureSignal = on
		k.TxLNAGainDB = min(max(txLNADB, MinLNAGainDB), MaxLNAGainDB)
	})
}

// SetN2ADR enables the N2ADR filter outputs and the 3 MHz HPF.
func (c *Client) SetN2ADR(enabled, hpf bool) {
	c.update(func(k *Controls) { k.N2ADR, k.N2ADRHPF = enabled, hpf })
}

// SetTune updates whether the current transmission is a TUNE carrier (used to
// apply per-band OC Tune bits).
func (c *Client) SetTune(on bool) {
	c.update(func(k *Controls) { k.Tune = on })
}

// SetOCConfig configures custom per-band Open Collector filter masks.
func (c *Client) SetOCConfig(enabled bool, bands map[string]BandOC) {
	cloned := CloneOCBands(bands)
	c.update(func(k *Controls) { k.OCEnabled = enabled; k.OCBands = cloned })
}

// SetHardwareOptions updates HL2 hardware register options (low-power T/R
// disable, Band Volts PWM, and 4-bit MCP23008 user GPIO).
func (c *Client) SetHardwareOptions(lowPwrTR, bandVoltsPWM bool, userGPIO byte) {
	c.update(func(k *Controls) {
		k.LowPwrTRDisable = lowPwrTR
		k.BandVoltsPWM = bandVoltsPWM
		k.UserGPIO = userGPIO & 0x0F
	})
}

// ActiveOCMask returns the 7-bit open-collector pin state currently active.
func (c *Client) ActiveOCMask() byte {
	c.ctrlMu.Lock()
	defer c.ctrlMu.Unlock()
	return c.ctrl.ActiveOCMask()
}

// SetCalibration updates the power/SWR bridge calibration live.
func (c *Client) SetCalibration(cal Calibration) {
	if cal.BridgeVolt <= 0 {
		cal.BridgeVolt = DefaultCalibration().BridgeVolt
	}
	if cal.RefVoltage <= 0 {
		cal.RefVoltage = DefaultCalibration().RefVoltage
	}
	if cal.EMAAlpha <= 0 || cal.EMAAlpha >= 1 {
		cal.EMAAlpha = DefaultCalibration().EMAAlpha
	}
	if cal.SWRMinFwdW <= 0 {
		cal.SWRMinFwdW = DefaultCalibration().SWRMinFwdW
	}
	c.telMu.Lock()
	c.cal = cal
	c.telMu.Unlock()
}

// SetTxBuffer sets PTT hang time and TX buffer latency (ms).
func (c *Client) SetTxBuffer(pttHangMs, latencyMs int) {
	c.update(func(k *Controls) { k.PTTHangMs, k.TxLatencyMs = pttHangMs, latencyMs })
}

// SetSampleRate changes the RX rate; the stream restarts.
func (c *Client) SetSampleRate(rate int) error {
	if _, err := SampleRateCode(rate); err != nil {
		return err
	}
	c.update(func(k *Controls) { k.SampleRate = rate })
	c.requestRestart()
	return nil
}

// SetNumRx changes the receiver count; the stream restarts.
func (c *Client) SetNumRx(n int) error {
	if n < 1 || n > MaxReceivers {
		return ErrNumRx
	}
	c.update(func(k *Controls) { k.NumRx = n })
	c.requestRestart()
	return nil
}

func (c *Client) requestRestart() { poke(c.restartCh) }

// Sleep stops the stream: the radio then sends nothing and, as EP2 is paced
// by EP6, neither does the client. The controls are kept and go out again
// when Wake restarts the stream. Never call it while transmitting.
func (c *Client) Sleep() {
	c.sleepWanted.Store(true)
	poke(c.sleepCh)
}

// Wake restarts a stream stopped by Sleep (no-op otherwise).
func (c *Client) Wake() {
	c.sleepWanted.Store(false)
	poke(c.wakeCh)
}

// poke leaves one token in ch without blocking.
func poke(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// --- controller ---------------------------------------------------------

func (c *Client) sendStartStop(flags byte) {
	var b [StartStopSize]byte
	_, _ = c.conn.WriteToUDPAddrPort(BuildStartStop(b[:], flags), c.cfg.Radio)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (c *Client) controller(ctx context.Context) {
	defer func() {
		c.state.Store(int32(StateStopped))
		c.sendStartStop(0)
		c.sendStartStop(0)
	}()
	first := true
	for ctx.Err() == nil {
		if c.sleepWanted.Load() {
			if !c.doze(ctx) {
				return
			}
			first = true // waking up is not a restart
			continue
		}
		if !first {
			c.restarts.Add(1)
		}
		first = false
		switch c.startStream(ctx) {
		case exitDone:
			return
		case exitSleep:
			first = true // going to sleep is not a restart
			continue
		case exitRestart: // no EP6: try again after a pause
			if !sleepCtx(ctx, 500*time.Millisecond) {
				return
			}
			continue
		}
		switch c.supervise(ctx) {
		case exitDone:
			return
		case exitSleep:
			first = true
		}
	}
}

// loopExit says why startStream or supervise returned.
type loopExit int

const (
	exitDone    loopExit = iota // ctx ended
	exitRunning                 // startStream: EP6 is flowing
	exitRestart                 // start failed or stream lost: start again
	exitSleep                   // Sleep was requested
)

// doze stops the stream and waits until Wake; false when ctx ended.
func (c *Client) doze(ctx context.Context) bool {
	c.accept.Store(false)
	c.state.Store(int32(StateSleeping))
	c.sendStartStop(0)
	c.sendStartStop(0)
	c.sleeps.Add(1)
	c.logf("hl2: stream stopped (sleep)")
	for c.sleepWanted.Load() {
		select {
		case <-ctx.Done():
			return false
		case <-c.wakeCh:
		}
	}
	c.logf("hl2: waking up")
	return true
}

// startStream: stop x2, prime 4 EP2 frames, then start until EP6 arrives.
func (c *Client) startStream(ctx context.Context) loopExit {
	c.state.Store(int32(StateStarting))
	c.accept.Store(false)
	k := c.Controls()
	c.activeRate.Store(int64(k.SampleRate))
	c.activeNrx.Store(int32(k.NumRx))
	c.txMu.Lock()
	c.carousel = k.Carousel(c.carousel)
	c.carIdx = 0
	c.txMu.Unlock()
	c.gen.Add(1)
	select { // drop a stale "running" token
	case <-c.runningCh:
	default:
	}

	c.sendStartStop(0)
	if !sleepCtx(ctx, 2*time.Millisecond) {
		return exitDone
	}
	c.sendStartStop(0)
	if !sleepCtx(ctx, 10*time.Millisecond) {
		return exitDone
	}
	for i := 0; i < 4; i++ { // EP2 with rate / receiver count before start
		c.sendEP2()
		if !sleepCtx(ctx, 2*time.Millisecond) {
			return exitDone
		}
	}
	flags := byte(StartIQ)
	if c.wideband.Load() {
		flags |= StartWideband
	}
	c.logf("hl2: starting %s rate=%d nrx=%d", c.cfg.Radio, k.SampleRate, k.NumRx)
	deadline := time.NewTimer(c.cfg.StartTimeout)
	defer deadline.Stop()
	resend := time.NewTicker(20 * time.Millisecond)
	defer resend.Stop()
	c.accept.Store(true)
	c.sendStartStop(flags)
	for {
		select {
		case <-ctx.Done():
			return exitDone
		case <-c.runningCh:
			c.logf("hl2: running")
			return exitRunning
		case <-resend.C:
			c.sendStartStop(flags)
		case <-c.sleepCh:
			if c.sleepWanted.Load() {
				return exitSleep // no radio to wait for while asleep
			}
		case <-deadline.C:
			c.logf("hl2: no EP6 within %v, retrying", c.cfg.StartTimeout)
			return exitRestart
		}
	}
}

// supervise watches a running stream (exitDone, exitRestart or exitSleep).
func (c *Client) supervise(ctx context.Context) loopExit {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return exitDone
		case <-c.restartCh:
			c.logf("hl2: restart requested")
			return exitRestart
		case <-c.sleepCh:
			if c.sleepWanted.Load() {
				return exitSleep
			}
		case <-tick.C:
			if time.Since(time.Unix(0, c.lastRx.Load())) > c.cfg.RxTimeout {
				c.logf("hl2: no EP6 for %v, reconnecting", c.cfg.RxTimeout)
				return exitRestart
			}
		}
	}
}

// --- RX -------------------------------------------------------------------

func (c *Client) rxLoop(ctx context.Context) {
	var (
		buf     [2048]byte
		frame   EP6Frame
		dec     = NewTelemetryDecoder(c.cfg.Calibration)
		myGen   uint64
		haveSeq bool
		expect  uint32
		credit  int64
		radio   = c.cfg.Radio.Addr().Unmap()
	)
	for ctx.Err() == nil {
		_ = c.conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		n, from, err := c.conn.ReadFromUDPAddrPort(buf[:])
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if from.Addr().Unmap() != radio {
			continue
		}
		st := State(c.state.Load())
		if st == StateStopped || !c.accept.Load() {
			continue
		}
		pkt := buf[:n]
		if n != PacketSize || pkt[0] != 0xEF || pkt[1] != 0xFE || pkt[2] != 0x01 {
			if n >= 3 && pkt[0] == 0xEF && pkt[1] == 0xFE && pkt[2] <= 0x03 {
				continue // late discovery reply
			}
			c.ep6Bad.Add(1)
			continue
		}
		if pkt[3] == EP4 {
			c.ep4.Add(1)
			c.wbAccept(pkt)
			continue
		}
		if pkt[3] != EP6 {
			continue
		}
		if g := c.gen.Load(); g != myGen {
			myGen, haveSeq, credit = g, false, 0
		}
		nrx := int(c.activeNrx.Load())
		rate := c.activeRate.Load()
		if err := ParseEP6(pkt, nrx, &frame); err != nil {
			c.ep6Bad.Add(1)
			continue
		}
		if haveSeq {
			if d := int32(frame.Seq - expect); d > 0 {
				c.ep6Lost.Add(uint64(d))
			} else if d < 0 {
				c.ep6OOO.Add(1)
			}
		}
		expect, haveSeq = frame.Seq+1, true
		c.ep6.Add(1)
		c.lastRx.Store(time.Now().UnixNano())
		if st == StateStarting && c.state.CompareAndSwap(int32(StateStarting), int32(StateRunning)) {
			select {
			case c.runningCh <- struct{}{}:
			default:
			}
		}

		for r := 0; r < nrx; r++ {
			c.rx[r].Push(frame.IQ[r][:2*frame.N])
		}

		c.telMu.Lock()
		dec.Cal = c.cal
		for _, cc := range frame.CC {
			dec.Apply(cc)
			c.fwdPk, c.revPk = max(c.fwdPk, dec.T.FwdW), max(c.revPk, dec.T.RevW)
		}
		c.tel = dec.T
		c.telMu.Unlock()
		c.i2cAccept(frame.CC[0])
		c.i2cAccept(frame.CC[1])

		// RX-paced TX: one EP2 per 126 TX samples' worth of RX time.
		credit += int64(frame.N) * TxRate
		need := int64(TxSamplesPerPkt) * rate
		due := int64(0)
		for credit >= need {
			credit -= need
			due++
		}
		if due > 0 {
			c.txPending.Add(due)
			select {
			case c.txWake <- struct{}{}:
			default:
			}
		}
	}
}

// --- TX -------------------------------------------------------------------

func (c *Client) txLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.txWake:
			for n := c.txPending.Swap(0); n > 0; n-- {
				c.sendEP2()
			}
		}
	}
}

// sendEP2 builds and sends one EP2 packet: two carousel C&C words and 126
// TX samples (zeros unless MOX).
func (c *Client) sendEP2() {
	c.txMu.Lock()
	defer c.txMu.Unlock()

	c.ctrlMu.Lock()
	mox, scale, cwx := c.ctrl.MOX, c.ctrl.IQScale, c.ctrl.CWX
	a0 := c.carousel[c.carIdx%len(c.carousel)]
	a1 := c.carousel[(c.carIdx+1)%len(c.carousel)]
	cc0, cc1 := c.ctrl.EncodeCC(a0), c.ctrl.EncodeCC(a1)
	// A retune goes out in this packet rather than in its carousel slot
	// (up to ~20 ms later): the spectrum labels count on a short, steady
	// delay. The displaced word a1 goes out next packet.
	fresh := false
	if c.rxDirty != 0 {
		r := byte(0)
		for c.rxDirty&(1<<r) == 0 {
			r++
		}
		c.rxDirty &^= 1 << r
		if a1 != RegRx0Freq+r {
			a1, fresh = RegRx0Freq+r, true
			cc1 = c.ctrl.EncodeCC(a1)
		}
	}
	c.ctrlMu.Unlock()
	if icc, ok := c.i2cTake(mox); ok {
		cc0 = icc // step by 1 so the displaced carousel slot a0 goes out next packet
		a0 = 0xFF
		c.carIdx = (c.carIdx + 1) % len(c.carousel)
	} else {
		c.carIdx = (c.carIdx + 2) % len(c.carousel)
	}
	if fresh { // the displaced carousel word a1 goes out next
		c.carIdx = (c.carIdx - 1 + len(c.carousel)) % len(c.carousel)
	}

	if cwx && !mox {
		if keys, ok := c.cwxFill(); ok {
			BuildEP2Keys(c.ep2Buf[:], c.ep2Seq, cc0, cc1, keys)
			c.ep2Seq++
			if _, err := c.conn.WriteToUDPAddrPort(c.ep2Buf[:], c.cfg.Radio); err == nil {
				c.ep2.Add(1)
			}
			return
		}
	}
	iq := c.txIQ[:]
	if mox {
		if got := c.tx.Pop(iq); got < TxSamplesPerPkt {
			c.txUnder.Add(1)
			clear(iq[2*got:])
		}
	} else {
		scale = 0 // never radiate stale samples
	}
	BuildEP2(c.ep2Buf[:], c.ep2Seq, cc0, cc1, iq, scale)
	c.ep2Seq++
	if _, err := c.conn.WriteToUDPAddrPort(c.ep2Buf[:], c.cfg.Radio); err == nil {
		c.ep2.Add(1)
		c.cwxSent(a0, cwx)
		c.cwxSent(a1, cwx)
	}
}
