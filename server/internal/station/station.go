// SPDX-License-Identifier: GPL-2.0-or-later

// Package station ties the HL2 Protocol 1 client, the WDSP engine and the TX
// safety watchdog into one radio that the API layer drives with commands.
package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/extcat"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// Config configures a station.
type Config struct {
	// Sim starts the built-in HL2 simulator on localhost (no RF anywhere).
	Sim bool
	// RadioAddr is the HL2 address (ip or ip:port). Empty = broadcast
	// discovery.
	RadioAddr  string
	SampleRate int // IQ rate (default 192000)
	Engine     dsp.Config
	Watchdog   dsp.WatchdogConfig
	// WaitForRadio keeps discovering (every 5 s) until a radio answers
	// instead of failing Start: the container comes up by itself when the
	// HL2 is switched on later.
	WaitForRadio bool
	// MaxDrive caps the TX drive (0..1 of full power; 0 = no cap). Requests
	// above it are clamped, never rejected (first TX tests, QRP).
	MaxDrive float64
	// Calibration of the HL2 power bridge (hl2.DefaultCalibration if zero).
	Calibration hl2.Calibration
	// MetersInterval is the telemetry / meter period (default 50 ms = 20 Hz).
	MetersInterval time.Duration
	// InitialHz is the starting VFO (default 7.100 MHz).
	InitialHz float64
	// IOBoardControl lets the station write to an HL2 IO board (band data,
	// antennas, ATU tune). Without it the board is only detected and read.
	IOBoardControl bool
	// SimIOBoard adds the IO board to the built-in simulator.
	SimIOBoard bool
	Bandplan   BandplanConfig
	HL2        hl2.HardwareConfig
	// StatePath is where the operating position is saved and resumed from
	// (persist.go); empty = not saved.
	StatePath string
	// TxLogDir keeps the TX log, a file per transmission with the levels
	// along the TX path (txsession.go, txlog.go); empty = summary line only.
	TxLogDir string
	Logf     func(format string, args ...any)
}

// HL2State exposes the live HL2 hardware settings and current open-collector
// pin mask in station state.
type HL2State struct {
	hl2.HardwareConfig
	ActiveOCMask byte `json:"active_oc_mask"`
}

// RadioInfo describes the connected radio.
type RadioInfo struct {
	Connected  bool   `json:"connected"`
	Sim        bool   `json:"sim"`
	Addr       string `json:"addr"`
	Firmware   string `json:"firmware"`
	SampleRate int    `json:"sample_rate"`
	Stream     string `json:"stream"`
	// Power: the radio power switch (power.go): "on", "off", "waiting"
	// (switched on at PowerOnAtMs, Unix ms); empty without a switch.
	Power       string `json:"power,omitempty"`
	PowerOnAtMs int64  `json:"power_on_at_ms,omitempty"`
	// PowerManual: "off" because an operator switched the radio off; it
	// stays off until switched on (not when a client connects).
	PowerManual bool `json:"power_manual,omitempty"`
}

// State is the complete operator-visible station state (sent as `state`
// on connect and as top-level `patch` diffs afterwards).
type State struct {
	Radio      RadioInfo      `json:"radio"`
	VFOA       float64        `json:"vfo_a"`
	VFOB       float64        `json:"vfo_b"`
	Split      bool           `json:"split"`
	CenterHz   float64        `json:"center_hz"` // HL2 NCO / panadapter centre
	CTUN       bool           `json:"ctun"`
	Mode       string         `json:"mode"`
	FilterLow  float64        `json:"filter_low"`
	FilterHi   float64        `json:"filter_high"`
	Band       string         `json:"band"`
	LNADb      int            `json:"lna_db"`
	Drive      float64        `json:"drive"`     // 0..1 of full power
	MaxDrive   float64        `json:"max_drive"` // drive cap (config `safety.max_drive`)
	PA         bool           `json:"pa"`
	Rx         dsp.RxSettings `json:"rx"`
	Tx         dsp.TxSettings `json:"tx"`
	MasterAFDb float64        `json:"master_af_db"`
	MasterMute bool           `json:"master_mute"`
	Notches    []dsp.Notch    `json:"notches"`
	MOX        bool           `json:"mox"`
	Tune       bool           `json:"tune"`
	TxOwner    string         `json:"tx_owner"`
	Interlock  string         `json:"interlock"`
	LastAlert  *dsp.Alert     `json:"last_alert,omitempty"`
	// Spectrum is the shared panadapter window (one analyzer for all
	// clients): zoom 1..32 and centre offset from the NCO.
	Spectrum   dsp.SpectrumView `json:"spectrum"`
	FullSpanHz float64          `json:"full_span_hz"` // usable IQ span at zoom 1
	// RX2 (T10A): a second DDC on VFO B with its own WDSP channel, mixed
	// into the stereo audio by each receiver's Pan.
	Rx2On   bool           `json:"rx2_enabled"`
	Rx2Mode string         `json:"rx2_mode"`
	Rx2     dsp.RxSettings `json:"rx2"`
	// PureSignal (T10B): HL2 runs 4 DDCs while armed, DDC2/DDC3 on the TX
	// frequency; WDSP calcc fits the PA while transmitting.
	PS        dsp.PSSettings `json:"ps"`
	PSTxLNADb int            `json:"ps_tx_lna_db"` // AD9866 PGA gain while transmitting with PS
	// T10C: EP4 wideband bandscope and the HL2 IO board.
	Wideband bool           `json:"wideband"`
	IOBoard  IOBoardState   `json:"ioboard"`
	ExtCAT   *extcat.State  `json:"ext_cat,omitempty"`
	CWX      CWXState       `json:"cwx"` // T10E: CW message being sent by the FPGA keyer
	Bandplan BandplanConfig `json:"bandplan"`
	HL2      HL2State       `json:"hl2"`
	// RIT / XIT: offsets of the RX1 demodulator and of the transmitter from
	// the dial frequency, each with its own switch (operating.go).
	RITOn bool    `json:"rit_on"`
	RITHz float64 `json:"rit_hz"`
	XITOn bool    `json:"xit_on"`
	XITHz float64 `json:"xit_hz"`
	// BandStack holds the band-stacking registers per band (operating.go).
	BandStack map[string]BandStack `json:"band_stack"`
	// Memories are the three quick memories of the top bar (empty: hz 0).
	Memories [MemorySlots]BandStackEntry `json:"memories"`
	// TX passbands remembered for phone and digital modes.
	TxFilterVoice TxFilter `json:"tx_filter_voice"`
	TxFilterDigi  TxFilter `json:"tx_filter_digi"`
}

// Meters is the 20 Hz telemetry snapshot.
type Meters struct {
	SdBm        float64         `json:"s_dbm"`
	SUnits      string          `json:"s_units"`
	S2dBm       *float64        `json:"s2_dbm,omitempty"` // RX2 S-meter (only while RX2 is on)
	S2Units     string          `json:"s2_units,omitempty"`
	PS          *dsp.PSInfo     `json:"ps,omitempty"` // PureSignal status (only while armed)
	ADCClip     bool            `json:"adc_clip"`
	TempC       float64         `json:"hl2_temp_c"`
	FwdW        float64         `json:"hl2_fwd_w"`
	RevW        float64         `json:"hl2_rev_w"`
	SWR         float64         `json:"hl2_swr"`
	SWRFoldback bool            `json:"swr_foldback,omitempty"`
	PAAmps      float64         `json:"hl2_pa_a"`
	TxMicDb     float64         `json:"tx_mic_db"`
	TxLvlrDb    float64         `json:"tx_lvlr_db"`
	TxCFCDb     float64         `json:"tx_cfc_db"`
	TxCompDb    float64         `json:"tx_comp_db"`
	TxCompGRDb  float64         `json:"tx_comp_gr_db"` // compression applied by the speech compressor (dB)
	TxALCDb     float64         `json:"tx_alc_db"`
	TxOutDb     float64         `json:"tx_out_db"`
	TxFifoMs    float64         `json:"tx_fifo_ms"`
	MOX         bool            `json:"mox"`
	Amp         json.RawMessage `json:"amp,omitempty"`
	Goroutines  int             `json:"-"`
}

// EventType names station events.
type EventType string

const (
	EventPatch  EventType = "patch"
	EventMeters EventType = "meters"
	EventAlert  EventType = "alert"
	EventAmp    EventType = "amp"
	EventCWText EventType = "cw_text" // CWText from the CW decoder
)

// Event is delivered to subscribers.
type Event struct {
	Type EventType
	Data any
}

// AmpHooks lets the amplifier module contribute telemetry and
// commands without the station importing it.
type AmpHooks struct {
	Telemetry func() json.RawMessage
	Command   func(cmd string, args json.RawMessage) error
}

// Station is one radio.
type Station struct {
	cfg Config

	sim    *hl2.Simulator
	client *hl2.Client
	engine *dsp.Engine
	wd     *dsp.Watchdog

	mu        sync.Mutex
	st        State
	amp       AmpHooks
	extCatCmd func(action string, args json.RawMessage) error
	txLog     txSession // guarded by mu
	atu       atuCycle  // guarded by mu
	// TX log files: the writer's queue, and the last file name's base and
	// number (guarded by mu).
	txLogCh          chan txLogJob
	txLogBase        string
	txLogSeq         int
	txHwMu           sync.Mutex // serializes HW PTT/engine sequencer steps without holding mu
	txSeqGen         uint64
	txSeqStop        chan struct{}
	swrFoldback      bool
	swrFoldbackDrive float64
	swrFoldbackAt    time.Time
	subs             map[int]chan Event
	subID            int
	// stateDirty: a saved field changed since the last write (persist.go).
	stateDirty bool
	saveErr    string
	// Sleep mode (sleep.go), guarded by mu: connected clients, the last time
	// one was connected or TX was in use, whether the stream is stopped.
	holds      int
	lastBusy   time.Time
	asleep     bool
	sleepAfter time.Duration
	power      powerCtl // the radio power switch (power.go)

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	ready  chan struct{}
}

// New prepares a station (call Start to connect).
func New(cfg Config) *Station {
	if cfg.SampleRate == 0 {
		cfg.SampleRate = 192000
	}
	if cfg.MetersInterval == 0 {
		cfg.MetersInterval = 50 * time.Millisecond
	}
	if cfg.InitialHz == 0 {
		cfg.InitialHz = 7_100_000
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	cfg.Engine.RxRate = cfg.SampleRate
	if !cfg.Engine.CalOffsetSet && cfg.Engine.CalOffsetDb == 0 {
		if cfg.Sim {
			cfg.Engine.CalOffsetDb = dsp.DefaultSimCalOffsetDb
		} else {
			cfg.Engine.CalOffsetDb = dsp.DefaultHL2CalOffsetDb
			if cfg.Engine.MinDb == 0 && cfg.Engine.MaxDb == 0 {
				cfg.Engine.MinDb, cfg.Engine.MaxDb = -145, 5
			}
		}
		cfg.Engine.CalOffsetSet = true
	}
	if cfg.MaxDrive <= 0 || cfg.MaxDrive > 1 {
		cfg.MaxDrive = 1
	}
	cfg.HL2 = hl2.CloneHardwareConfig(cfg.HL2)
	pa := false
	if cfg.HL2.PAEnabled != nil {
		pa = *cfg.HL2.PAEnabled
	}
	s := &Station{cfg: cfg, subs: map[int]chan Event{}, ready: make(chan struct{}), sleepAfter: sleepAfterFrom(cfg.HL2),
		txLogCh: make(chan txLogJob, 8)}
	rx, tx := dsp.DefaultRxSettings(), dsp.DefaultTxSettings()
	s.st = State{
		Radio: RadioInfo{Sim: cfg.Sim, SampleRate: cfg.SampleRate},
		VFOA:  cfg.InitialHz, VFOB: cfg.InitialHz, CenterHz: cfg.InitialHz,
		Mode: rx.Mode.String(), FilterLow: rx.FilterLow, FilterHi: rx.FilterHigh,
		Band: BandFor(cfg.InitialHz), LNADb: 20, Drive: min(0.5, cfg.MaxDrive), MaxDrive: cfg.MaxDrive, PA: pa,
		Rx: rx, Tx: tx, Notches: []dsp.Notch{},
		Rx2: dsp.DefaultRx2Settings(), Rx2Mode: dsp.DefaultRx2Settings().Mode.String(),
		PS: dsp.DefaultPSSettings(), PSTxLNADb: -12,
		IOBoard:  IOBoardState{ATU: "idle", Control: cfg.IOBoardControl},
		Bandplan: cfg.Bandplan.Normalize(),
		HL2:      HL2State{HardwareConfig: cfg.HL2},
		Spectrum: dsp.SpectrumView{Zoom: 1}, FullSpanHz: cfg.Engine.FullSpanHz(),
		BandStack:     defaultBandStacks(),
		TxFilterVoice: defaultTxFilterVoice, TxFilterDigi: defaultTxFilterDigi,
	}
	if cfg.StatePath != "" {
		s.loadState()
	}
	return s
}

// Start connects to the radio (or the simulator), starts the DSP engine,
// the watchdog and the telemetry loop.
func (s *Station) Start(ctx context.Context) error {
	s.ctx, s.cancel = context.WithCancel(ctx)
	addr, err := s.findRadio()
	if err != nil {
		return err
	}
	k := hl2.DefaultControls()
	k.SampleRate = s.cfg.SampleRate
	k.RxFreqHz[0] = uint32(s.st.CenterHz)
	k.TxFreqHz = uint32(math.Round(txHz(s.st)))
	k.RxFreqHz[2], k.RxFreqHz[3] = k.TxFreqHz, k.TxFreqHz
	k.TxLNAGainDB = s.st.PSTxLNADb
	k.LNAGainDB = s.st.LNADb
	k.PAEnabled = s.st.PA
	k.DriveLevel, k.IQScale = hl2.ComputeDrive(s.st.Drive)
	if s.cfg.HL2.N2ADR != nil {
		k.N2ADR = *s.cfg.HL2.N2ADR
	}
	if s.cfg.HL2.N2ADRHPF != nil {
		k.N2ADRHPF = *s.cfg.HL2.N2ADRHPF
	}
	k.OCEnabled = s.cfg.HL2.OCEnabled
	k.OCBands = hl2.CloneOCBands(s.cfg.HL2.OCBands)
	k.LowPwrTRDisable = s.cfg.HL2.LowPwrTRDisable
	k.BandVoltsPWM = s.cfg.HL2.BandVoltsPWM
	k.UserGPIO = s.cfg.HL2.UserGPIO & 0x0F
	if s.cfg.HL2.PTTHangMs != nil {
		k.PTTHangMs = *s.cfg.HL2.PTTHangMs
	}
	if s.cfg.HL2.TxLatencyMs != nil {
		k.TxLatencyMs = *s.cfg.HL2.TxLatencyMs
	}
	c, err := hl2.NewClient(hl2.Config{Radio: addr.Addr, Controls: k, Calibration: s.cfg.Calibration, Logf: s.cfg.Logf})
	if err != nil {
		return err
	}
	if err := c.Start(s.ctx); err != nil {
		return err
	}
	s.client = c
	s.mu.Lock()
	s.st.Radio.Addr = addr.Addr.String()
	s.st.Radio.Firmware = fmt.Sprintf("%d.%d", addr.VersionMajor, addr.VersionMinor)
	s.st.HL2.ActiveOCMask = c.ActiveOCMask()
	s.mu.Unlock()

	e, err := dsp.NewEngine(s.cfg.Engine, c.RxRing(0), c.TxRing())
	if err != nil {
		c.Close()
		return err
	}
	e.AttachRX2(c.RxRing(1))
	e.AttachPS(c.RxRing(2), c.RxRing(3))
	s.engine = e
	s.wd = dsp.NewWatchdog(s.cfg.Watchdog, nil, s.onWatchdogDrop)
	s.mu.Lock()
	st := s.st
	s.mu.Unlock()
	e.UpdateRx(func(r *dsp.RxSettings) { *r = st.Rx })
	e.UpdateRx2(func(r *dsp.RxSettings) { *r = st.Rx2 })
	e.UpdateTx(func(t *dsp.TxSettings) { *t = st.Tx })
	e.UpdatePS(func(p *dsp.PSSettings) { *p = st.PS })
	e.SetCenterHz(st.CenterHz)
	e.SetLNAGain(float64(st.LNADb))
	e.SetSpectrumView(st.Spectrum)
	e.SetMasterAF(st.MasterAFDb, st.MasterMute)
	e.SetNotches(st.Notches)
	s.applyShift(st)

	engErr := make(chan error, 1)
	s.wg.Add(9)
	go func() { defer s.wg.Done(); engErr <- e.Run(s.ctx) }()
	go func() { defer s.wg.Done(); s.wd.Run(s.ctx) }()
	go func() { defer s.wg.Done(); s.telemetryLoop() }()
	go func() { defer s.wg.Done(); s.widebandLoop() }()
	go func() { defer s.wg.Done(); s.ioboardLoop() }()
	go func() { defer s.wg.Done(); s.saveLoop() }()
	go func() { defer s.wg.Done(); s.sleepLoop() }()
	go func() { defer s.wg.Done(); s.txLogLoop() }()
	go func() { defer s.wg.Done(); s.cwDecodeLoop(e) }()
	s.logSleepAfter()
	select {
	case <-e.Ready():
	case err := <-engErr:
		s.Close()
		return fmt.Errorf("station: DSP engine: %w", err)
	case <-ctx.Done():
		return ctx.Err()
	}
	close(s.ready)
	return nil
}

func (s *Station) findRadio() (hl2.Radio, error) {
	opts := hl2.DiscoveryOptions{StopAtFirst: true, Timeout: 2 * time.Second}
	if s.cfg.Sim {
		sim, err := hl2.NewSimulator(hl2.SimConfig{IOBoard: s.cfg.SimIOBoard})
		if err != nil {
			return hl2.Radio{}, err
		}
		sim.Start(s.ctx)
		s.sim = sim
		opts.Host = sim.Addr()
	} else if s.cfg.RadioAddr != "" {
		ap, err := netip.ParseAddrPort(s.cfg.RadioAddr)
		if err != nil {
			a, err2 := netip.ParseAddr(s.cfg.RadioAddr)
			if err2 != nil {
				return hl2.Radio{}, fmt.Errorf("station: bad radio address %q", s.cfg.RadioAddr)
			}
			ap = netip.AddrPortFrom(a, 1024)
		}
		opts.Host = ap
	}
	var lastLog time.Time
	for attempt := 1; ; attempt++ {
		radios, err := hl2.Discover(s.ctx, opts)
		if err == nil && len(radios) > 0 {
			if attempt > 1 {
				s.cfg.Logf("station: %s answered after %d discovery attempts", radios[0].Addr, attempt)
			}
			return radios[0], nil
		}
		if err == nil {
			err = errors.New("station: no Hermes-Lite 2 found")
		}
		if !s.cfg.WaitForRadio || s.cfg.Sim || s.ctx.Err() != nil {
			return hl2.Radio{}, err
		}
		if time.Since(lastLog) > time.Minute {
			s.cfg.Logf("%v; still waiting (discovery every 5 s) - switch the HL2 on / check its network", err)
			lastLog = time.Now()
		}
		select {
		case <-s.ctx.Done():
			return hl2.Radio{}, s.ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// Ready is closed once the station is streaming.
func (s *Station) Ready() <-chan struct{} { return s.ready }

// Close drops TX and stops everything.
func (s *Station) Close() {
	if s.cancel == nil {
		return
	}
	s.SetPTT("", false, false)
	s.cancel()
	s.wg.Wait()
	s.saveState() // the last changes (the loop saves every few seconds)
	if s.client != nil {
		s.client.Close()
	}
	if s.sim != nil {
		s.sim.Close()
	}
	s.cancel = nil
}

// Engine exposes the DSP engine (audio / spectrum / mic for the RTC layer).
func (s *Station) Engine() *dsp.Engine { return s.engine }

// Simulator returns the built-in simulator (nil with a real radio).
func (s *Station) Simulator() *hl2.Simulator { return s.sim }

// LinkStats are the Protocol 1 counters of the radio link (zero before Start).
func (s *Station) LinkStats() hl2.Stats {
	if s.client == nil {
		return hl2.Stats{}
	}
	return s.client.Stats()
}

// Watchdog exposes the TX watchdog (heartbeats, interlock).
func (s *Station) Watchdog() *dsp.Watchdog { return s.wd }

// SetAmpHooks installs the amplifier integration.
func (s *Station) SetAmpHooks(h AmpHooks) { s.mu.Lock(); s.amp = h; s.mu.Unlock() }

// SetExtCATHook installs the external ATU/PA CAT command handler.
func (s *Station) SetExtCATHook(fn func(action string, args json.RawMessage) error) {
	s.mu.Lock()
	s.extCatCmd = fn
	s.mu.Unlock()
}

// SetExtCATState publishes the latest external ATU/PA CAT state to connected clients.
func (s *Station) SetExtCATState(es extcat.State) {
	_ = s.mutate(func(x *State) error {
		if !es.Enabled && x.ExtCAT == nil {
			return nil
		}
		cp := es
		x.ExtCAT = &cp
		return nil
	})
}

// ExtCATCommand forwards a browser command (tune, reset_trip, poll, raw) to extcat.
func (s *Station) ExtCATCommand(action string, args json.RawMessage) error {
	s.mu.Lock()
	fn := s.extCatCmd
	s.mu.Unlock()
	if fn == nil {
		return errors.New("no external ATU/PA CAT configured")
	}
	return fn(action, args)
}

// State returns a copy of the station state.
func (s *Station) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncRadioLocked() // the copy carries the live stream state, already published
	st := s.st
	st.Notches = append([]dsp.Notch(nil), s.st.Notches...)
	st.IOBoard.Registers = append([]int(nil), s.st.IOBoard.Registers...)
	if s.st.ExtCAT != nil {
		cp := *s.st.ExtCAT
		st.ExtCAT = &cp
	}
	st.HL2 = HL2State{HardwareConfig: hl2.CloneHardwareConfig(s.st.HL2.HardwareConfig), ActiveOCMask: s.st.HL2.ActiveOCMask}
	if s.client != nil {
		st.HL2.ActiveOCMask = s.client.ActiveOCMask()
	}
	if s.wd != nil {
		st.Interlock = s.wd.Interlock()
	}
	return st
}

func streamName(v hl2.State) string {
	switch v {
	case hl2.StateRunning:
		return "running"
	case hl2.StateStarting:
		return "starting"
	case hl2.StateSleeping:
		return "sleeping"
	}
	return "stopped"
}

// syncRadio publishes a `radio` patch when the stream state changed
// (connected / starting / sleeping), so open clients see it live.
func (s *Station) syncRadio() {
	s.mu.Lock()
	s.syncRadioLocked()
	s.mu.Unlock()
}

// syncRadioLocked brings the published stream state (s.st.Radio) up to the
// live one and publishes the `radio` patch when it changed. State() calls it
// too: a snapshot showing a state the ticks never published (a sleep shorter
// than one tick) would otherwise get no patch when the stream came back to
// the state last published. Called with s.mu held.
func (s *Station) syncRadioLocked() {
	if s.client == nil {
		return
	}
	cs := s.client.State()
	conn, stream := cs == hl2.StateRunning, streamName(cs)
	if s.st.Radio.Connected == conn && s.st.Radio.Stream == stream {
		return
	}
	s.st.Radio.Connected, s.st.Radio.Stream = conn, stream
	s.publishRadioLocked()
}

// publishRadioLocked sends s.st.Radio as the `radio` patch (s.mu held).
func (s *Station) publishRadioLocked() {
	if b, err := json.Marshal(s.st.Radio); err == nil {
		s.publishLocked(Event{Type: EventPatch, Data: map[string]json.RawMessage{"radio": b}})
	}
}

// Subscribe returns an event channel; cancel releases it. Slow
// subscribers lose events (never block the station).
func (s *Station) Subscribe() (<-chan Event, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subID++
	id := s.subID
	ch := make(chan Event, 64)
	s.subs[id] = ch
	return ch, func() {
		s.mu.Lock()
		if c, ok := s.subs[id]; ok {
			delete(s.subs, id)
			close(c)
		}
		s.mu.Unlock()
	}
}

func (s *Station) publishLocked(ev Event) {
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// mutate applies fn to the state and broadcasts the changed top-level
// fields as a patch.
func (s *Station) mutate(fn func(st *State) error) error {
	s.mu.Lock()
	before := s.st
	if err := fn(&s.st); err != nil {
		s.st = before
		s.mu.Unlock()
		return err
	}
	after := s.st
	patch := diffState(before, after)
	if len(patch) > 0 {
		s.publishLocked(Event{Type: EventPatch, Data: patch})
		for k := range patch {
			if savedKeys[k] {
				s.stateDirty = true
				break
			}
		}
	}
	s.mu.Unlock()
	return nil
}

func diffState(a, b State) map[string]json.RawMessage {
	am, bm := toMap(a), toMap(b)
	out := map[string]json.RawMessage{}
	for k, v := range bm {
		if string(am[k]) != string(v) {
			out[k] = v
		}
	}
	for k := range am {
		if _, ok := bm[k]; !ok {
			out[k] = json.RawMessage("null")
		}
	}
	return out
}

func toMap(st State) map[string]json.RawMessage {
	b, _ := json.Marshal(st)
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(b, &m)
	return m
}

// --- tuning -------------------------------------------------------------------

// ctunSpan is the fraction of the visible span the CTUN VFO may use
// before the NCO is re-centred.
const ctunSpan = 0.92

// SetFreq tunes VFO A (vfo "a") or B. Without CTUN the NCO follows the VFO;
// with CTUN the NCO stays put while the VFO moves inside 92% of the span.
func (s *Station) SetFreq(vfo string, hz float64) error {
	if hz < 10_000 || hz > 60_000_000 {
		return fmt.Errorf("frequency %.0f Hz out of range", hz)
	}
	var st State
	err := s.mutate(func(x *State) error {
		if vfo == "b" {
			x.VFOB = hz
			st = *x // split TX / RX2 follow VFO B below
			return nil
		}
		x.VFOA = hz
		if !x.CTUN || math.Abs(rxHz(*x)-x.CenterHz) > s.ctunHalf() {
			x.CenterHz = hz
		}
		prevBand := x.Band
		x.Band = BandFor(hz)
		if x.Band != prevBand && x.IOBoard.Present && x.IOBoard.Control && !x.MOX && len(x.HL2.AntBands) > 0 {
			key := hl2.BandKeyForFreq(uint32(hz))
			if ba, ok := x.HL2.AntBands[key]; ok {
				if ba.RxAnt >= 0 && ba.RxAnt <= 15 {
					x.IOBoard.RxAnt = ba.RxAnt
				}
				if ba.TxAnt >= 0 && ba.TxAnt <= 15 && !txAntBlocked(x.HL2.BlockTxAnts, ba.TxAnt) {
					x.IOBoard.TxAnt = ba.TxAnt
				}
				if ba.RFInput >= 0 && ba.RFInput <= 2 {
					x.IOBoard.RFInput = ba.RFInput
				}
			}
		}
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	if vfo != "b" {
		s.retune(st)
	} else {
		if st.Split {
			s.setTxNCOs(st)
		}
		if st.Rx2On && s.client != nil {
			s.client.SetRxFreq(1, uint32(st.VFOB))
		}
	}
	s.checkBandplanWhileTX()
	return nil
}

// ctunHalf is how far (Hz) the RX frequency may sit from the NCO with CTUN
// before the NCO is re-centred.
func (s *Station) ctunHalf() float64 {
	return float64(s.cfg.SampleRate) * (1 - 2*s.cfg.Engine.ClipFractionOrDefault()) / 2 * ctunSpan
}

func (s *Station) checkBandplanWhileTX() {
	s.mu.Lock()
	mox := s.st.MOX
	hz := txHz(s.st)
	bp := s.st.Bandplan
	s.mu.Unlock()
	if !mox {
		return
	}
	if err := BandplanError(bp, hz); err != nil && s.wd != nil {
		s.wd.ForceDrop(dsp.AlertBandplan, err.Error())
	}
}

// --- RX2 ------------------------------------------------------------------------

// SetRX2 switches the second receiver: the HL2 streams two DDCs (DDC1 on
// VFO B; the stream restarts once) and the engine mixes RX2 into the
// stereo audio.
func (s *Station) SetRX2(on bool) error {
	if s.client == nil || s.engine == nil {
		return errors.New("station not running")
	}
	var st State
	err := s.mutate(func(x *State) error {
		if x.MOX && x.Rx2On != on {
			return errors.New("set_rx2: unkey first (the radio stream restarts)")
		}
		x.Rx2On = on
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	if on {
		s.client.SetRxFreq(1, uint32(st.VFOB))
	}
	if err := s.client.SetNumRx(numRx(st)); err != nil {
		_ = s.mutate(func(x *State) error { x.Rx2On = !on; return nil })
		return err
	}
	s.engine.EnableRX2(on)
	return nil
}

// SetRx2Mode sets the RX2 demodulator (and its default passband).
func (s *Station) SetRx2Mode(name string) error {
	m, err := dsp.ParseMode(name)
	if err != nil {
		return err
	}
	var st State
	_ = s.mutate(func(x *State) error {
		x.Rx2.Mode = m
		x.Rx2.FilterLow, x.Rx2.FilterHigh = dsp.DefaultFilter(m, x.Rx2.CWPitch)
		x.Rx2Mode = m.String()
		st = *x
		return nil
	})
	s.pushRx2(st)
	return nil
}

// SetRx2Filter sets the RX2 passband.
func (s *Station) SetRx2Filter(low, high float64) error {
	if high <= low || math.Abs(low) > 24000 || math.Abs(high) > 24000 {
		return fmt.Errorf("bad filter %.0f..%.0f", low, high)
	}
	var st State
	_ = s.mutate(func(x *State) error { x.Rx2.FilterLow, x.Rx2.FilterHigh = low, high; st = *x; return nil })
	s.pushRx2(st)
	return nil
}

// SetRx2DSP merges a partial RxSettings JSON object into the RX2 settings.
func (s *Station) SetRx2DSP(patch json.RawMessage) error {
	var st State
	err := s.mutate(func(x *State) error {
		rx := x.Rx2
		if err := json.Unmarshal(patch, &rx); err != nil {
			return fmt.Errorf("set_rx2_dsp: %w", err)
		}
		if !okOut(rx.Out) {
			return fmt.Errorf("set_rx2_dsp: Out %q: want L, R, LR or empty", rx.Out)
		}
		rx.CTUNShiftHz = 0
		x.Rx2 = rx
		x.Rx2Mode = rx.Mode.String()
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	s.pushRx2(st)
	return nil
}

func (s *Station) pushRx2(st State) {
	if s.engine != nil {
		s.engine.UpdateRx2(func(r *dsp.RxSettings) { *r = st.Rx2 })
	}
}

// SetCTUN toggles click-tune: the NCO stays fixed and the demodulator is
// shifted inside the IQ band.
func (s *Station) SetCTUN(on bool) error {
	var st State
	_ = s.mutate(func(x *State) error {
		x.CTUN = on
		if !on {
			x.CenterHz = x.VFOA
		}
		st = *x
		return nil
	})
	s.retune(st)
	return nil
}

// SetSpectrumView sets the panadapter zoom / pan (clamped to the band).
func (s *Station) SetSpectrumView(v dsp.SpectrumView) error {
	v = s.cfg.Engine.ClampView(v)
	_ = s.mutate(func(x *State) error { x.Spectrum = v; return nil })
	if s.engine != nil {
		s.engine.SetSpectrumView(v)
	}
	return nil
}

// SetSplit makes TX use VFO B.
func (s *Station) SetSplit(on bool) error {
	var st State
	_ = s.mutate(func(x *State) error { x.Split = on; st = *x; return nil })
	s.retune(st)
	s.checkBandplanWhileTX()
	return nil
}

func (s *Station) retune(st State) {
	if s.client == nil || s.engine == nil {
		return
	}
	s.client.SetRxFreq(0, uint32(math.Round(st.CenterHz)))
	s.setTxNCOs(st)
	s.engine.SetCenterHz(st.CenterHz)
	s.applyShift(st)
	s.syncOCMask()
}

// applyShift points the demodulator at the RX frequency (VFO A plus RIT)
// inside the IQ band.
func (s *Station) applyShift(st State) {
	if s.engine == nil {
		return
	}
	shift := rxHz(st) - st.CenterHz
	_ = s.mutate(func(x *State) error {
		x.Rx.CTUNShiftHz = rxHz(*x) - x.CenterHz
		shift = x.Rx.CTUNShiftHz
		return nil
	})
	s.engine.UpdateRx(func(r *dsp.RxSettings) { r.CTUNShiftHz = shift })
}

// SetMode switches RX and TX mode (filters reset to the mode defaults).
func (s *Station) SetMode(name string) error {
	m, err := dsp.ParseMode(name)
	if err != nil {
		return err
	}
	var st State
	err = s.mutate(func(x *State) error {
		if x.CWX.Active {
			return errors.New("CW message in progress: stop it before changing mode")
		}
		x.Rx.Mode = m
		x.Rx.FilterLow, x.Rx.FilterHigh = dsp.DefaultFilter(m, x.Rx.CWPitch)
		x.Tx.Mode = m
		// the TX passband remembered for the mode family (SetTxFilter)
		if m.Digital() {
			x.Tx.FilterLow, x.Tx.FilterHigh = x.TxFilterDigi.Low, x.TxFilterDigi.High
		} else if m != dsp.ModeCWU && m != dsp.ModeCWL {
			x.Tx.FilterLow, x.Tx.FilterHigh = x.TxFilterVoice.Low, x.TxFilterVoice.High
		}
		x.Mode = m.String()
		x.FilterLow, x.FilterHi = x.Rx.FilterLow, x.Rx.FilterHigh
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	s.pushDSP(st)
	return nil
}

// SetFilter sets the RX passband (baseband Hz, signed as the mode needs).
func (s *Station) SetFilter(low, high float64) error {
	if high <= low || math.Abs(low) > 24000 || math.Abs(high) > 24000 {
		return fmt.Errorf("bad filter %.0f..%.0f", low, high)
	}
	var st State
	_ = s.mutate(func(x *State) error {
		x.Rx.FilterLow, x.Rx.FilterHigh = low, high
		x.FilterLow, x.FilterHi = low, high
		st = *x
		return nil
	})
	s.pushDSP(st)
	return nil
}

// SetLNA sets the HL2 LNA gain (-12..+48 dB).
func (s *Station) SetLNA(db int) error {
	if db < -12 || db > 48 {
		return fmt.Errorf("LNA gain %d dB out of range -12..48", db)
	}
	_ = s.mutate(func(x *State) error { x.LNADb = db; return nil })
	if s.client != nil {
		s.client.SetLNAGain(db)
	}
	if s.engine != nil {
		s.engine.SetLNAGain(float64(db))
	}
	return nil
}

// SetDrive sets TX power as a fraction of full scale (0..1).
func (s *Station) SetDrive(frac float64, pa *bool) error {
	if frac < 0 || frac > 1 {
		return fmt.Errorf("drive %.2f outside 0..1", frac)
	}
	s.mu.Lock()
	maxDrive := s.cfg.MaxDrive
	s.mu.Unlock()
	frac = min(frac, maxDrive)
	_ = s.mutate(func(x *State) error {
		x.Drive = frac
		if pa != nil {
			x.PA = *pa
		}
		return nil
	})
	if s.client != nil {
		s.client.SetPower(frac)
		if pa != nil {
			s.client.SetPAEnabled(*pa)
		}
	}
	return nil
}

// SetMasterAF updates the master receive gain (-40..+20 dB) and mute.
func (s *Station) SetMasterAF(db *float64, mute *bool) error {
	var gain float64
	var m bool
	_ = s.mutate(func(x *State) error {
		if db != nil && !math.IsNaN(*db) {
			x.MasterAFDb = min(max(*db, -40), 20)
		}
		if mute != nil {
			x.MasterMute = *mute
		}
		gain, m = x.MasterAFDb, x.MasterMute
		return nil
	})
	if s.engine != nil {
		s.engine.SetMasterAF(gain, m)
	}
	return nil
}

// SetDSP merges a partial RxSettings JSON object into the RX settings.
func (s *Station) SetDSP(patch json.RawMessage) error {
	var st State
	err := s.mutate(func(x *State) error {
		rx := x.Rx
		if err := json.Unmarshal(patch, &rx); err != nil {
			return fmt.Errorf("set_dsp: %w", err)
		}
		if !okOut(rx.Out) {
			return fmt.Errorf("set_dsp: Out %q: want L, R, LR or empty", rx.Out)
		}
		rx.CTUNShiftHz = x.Rx.CTUNShiftHz // owned by the tuning logic
		x.Rx = rx
		x.Mode = rx.Mode.String()
		x.FilterLow, x.FilterHi = rx.FilterLow, rx.FilterHigh
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	s.pushDSP(st)
	return nil
}

// SetTxAudio merges a partial TxSettings JSON object into the TX settings.
func (s *Station) SetTxAudio(patch json.RawMessage) error {
	var st State
	err := s.mutate(func(x *State) error {
		tx := x.Tx
		if err := json.Unmarshal(patch, &tx); err != nil {
			return fmt.Errorf("set_tx_audio: %w", err)
		}
		tx.Tune, tx.TwoTone = x.Tx.Tune, x.Tx.TwoTone // keyed only via set_tune
		tx.Mode = x.Tx.Mode                           // set_mode owns the mode
		tx.CompressorDb = math.Max(0, math.Min(20, tx.CompressorDb))
		newFilter := tx.FilterLow != x.Tx.FilterLow || tx.FilterHigh != x.Tx.FilterHigh
		if newFilter {
			if err := validTxFilter(tx.FilterLow, tx.FilterHigh); err != nil {
				return fmt.Errorf("set_tx_audio: %w", err)
			}
		}
		x.Tx = tx
		if newFilter {
			rememberTxFilter(x)
		}
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	s.pushDSP(st)
	return nil
}

// SetNotches replaces the manual notches (absolute RF Hz).
func (s *Station) SetNotches(n []dsp.Notch) error {
	_ = s.mutate(func(x *State) error { x.Notches = append([]dsp.Notch{}, n...); return nil })
	if s.engine != nil {
		s.engine.SetNotches(n)
	}
	return nil
}

// SetBandplan updates the IARU region and out-of-band TX lock live.
func (s *Station) SetBandplan(bp BandplanConfig) {
	bp = bp.Normalize()
	_ = s.mutate(func(x *State) error { x.Bandplan = bp; return nil })
	s.checkBandplanWhileTX()
}

// ApplyHL2Config applies HL2 hardware, filter-board OC matrix, and calibration
// settings live without restarting the radio stream.
func (s *Station) ApplyHL2Config(h hl2.HardwareConfig, baseCal float64) {
	h = hl2.CloneHardwareConfig(h)
	if s.engine != nil {
		s.engine.SetCalOffset(baseCal + h.SMeterCalDb)
	}
	if s.client != nil {
		cal := hl2.DefaultCalibration()
		if h.BridgeVolt > 0 {
			cal.BridgeVolt = h.BridgeVolt
		}
		if h.SWRMinFwdW > 0 {
			cal.SWRMinFwdW = h.SWRMinFwdW
		}
		s.client.SetCalibration(cal)
		n2adr, n2adrHPF := true, true
		if h.N2ADR != nil {
			n2adr = *h.N2ADR
		}
		if h.N2ADRHPF != nil {
			n2adrHPF = *h.N2ADRHPF
		}
		s.client.SetN2ADR(n2adr, n2adrHPF)
		s.client.SetOCConfig(h.OCEnabled, h.OCBands)
		s.client.SetHardwareOptions(h.LowPwrTRDisable, h.BandVoltsPWM, h.UserGPIO)
		hang, lat := 4, 15
		if h.PTTHangMs != nil {
			hang = *h.PTTHangMs
		}
		if h.TxLatencyMs != nil {
			lat = *h.TxLatencyMs
		}
		s.client.SetTxBuffer(hang, lat)
		if h.PAEnabled != nil {
			s.client.SetPAEnabled(*h.PAEnabled)
		}
	}
	_ = s.mutate(func(x *State) error {
		x.HL2.HardwareConfig = h
		if h.PAEnabled != nil {
			x.PA = *h.PAEnabled
		}
		if s.client != nil {
			x.HL2.ActiveOCMask = s.client.ActiveOCMask()
		}
		if x.IOBoard.Present && x.IOBoard.Control && !x.MOX && len(h.AntBands) > 0 {
			key := hl2.BandKeyForFreq(uint32(x.VFOA))
			if ba, ok := h.AntBands[key]; ok {
				if ba.RxAnt >= 0 && ba.RxAnt <= 15 {
					x.IOBoard.RxAnt = ba.RxAnt
				}
				if ba.TxAnt >= 0 && ba.TxAnt <= 15 && !txAntBlocked(h.BlockTxAnts, ba.TxAnt) {
					x.IOBoard.TxAnt = ba.TxAnt
				}
				if ba.RFInput >= 0 && ba.RFInput <= 2 {
					x.IOBoard.RFInput = ba.RFInput
				}
			}
		}
		return nil
	})
	s.setSleepAfter(sleepAfterFrom(h))
}

// ApplySafetyConfig updates TX safety limits live.
func (s *Station) ApplySafetyConfig(w dsp.WatchdogConfig, maxDrive float64) {
	if s.wd != nil {
		s.wd.UpdateConfig(w)
	}
	if maxDrive <= 0 || maxDrive > 1 {
		maxDrive = 1
	}
	var clamped bool
	var newDrive float64
	_ = s.mutate(func(x *State) error {
		s.cfg.MaxDrive = maxDrive
		x.MaxDrive = maxDrive
		if x.Drive > maxDrive {
			x.Drive = maxDrive
			newDrive = maxDrive
			clamped = true
		}
		return nil
	})
	if clamped && s.client != nil {
		s.client.SetPower(newDrive)
	}
}

func (s *Station) syncOCMask() {
	if s.client == nil {
		return
	}
	mask := s.client.ActiveOCMask()
	_ = s.mutate(func(x *State) error {
		x.HL2.ActiveOCMask = mask
		return nil
	})
}

func (s *Station) pushDSP(st State) {
	if s.engine == nil {
		return
	}
	s.engine.UpdateRx(func(r *dsp.RxSettings) { shift := r.CTUNShiftHz; *r = st.Rx; r.CTUNShiftHz = shift })
	s.engine.UpdateTx(func(t *dsp.TxSettings) { *t = st.Tx })
}

// --- TX -------------------------------------------------------------------------

// ErrTxOwned is returned when another operator holds TX.
var ErrTxOwned = errors.New("TX is held by another operator")

// SetPTT keys (MOX) or unkeys the transmitter for owner. tune selects the
// TUNE carrier instead of microphone audio. Keying is refused while the
// watchdog blocks TX (interlock, over-temperature).
func (s *Station) SetPTT(owner string, on, tune bool) error {
	return s.key(owner, on, tune, false)
}

// SetTwoTone keys TUNE with the two-tone test signal (700 + 1900 Hz, each at
// half the tune level) instead of the single carrier: the signal PureSignal
// calibrates on and the usual IMD check. Unkey with SetPTT(owner, false, ..).
func (s *Station) SetTwoTone(owner string, on bool) error {
	return s.key(owner, on, true, true)
}

func (s *Station) key(owner string, on, tune, twoTone bool) error {
	if s.client == nil || s.engine == nil {
		return errors.New("station not running")
	}
	if on {
		if err := s.wd.CanTransmit(); err != nil {
			return err
		}
		var st State
		var seqGen uint64
		var seqCh chan struct{}
		var fresh bool
		var pttOutMs, rfDelayMs int
		err := s.mutate(func(x *State) error {
			if !s.poweredLocked() {
				return ErrRadioOff
			}
			if x.MOX && x.TxOwner != owner {
				return ErrTxOwned
			}
			if x.CWX.Active {
				return errors.New("CW message in progress: stop it first")
			}
			if err := BandplanError(x.Bandplan, txHz(*x)); err != nil {
				return err
			}
			if x.IOBoard.Present && txAntBlocked(x.HL2.BlockTxAnts, x.IOBoard.TxAnt) {
				return fmt.Errorf("TX blocked on antenna port %d", x.IOBoard.TxAnt+1)
			}
			fresh = !x.MOX
			x.MOX, x.Tune, x.TxOwner = true, tune, owner
			x.Tx.Tune, x.Tx.TwoTone = tune, tune && twoTone
			if fresh {
				s.swrFoldback = false
				s.swrFoldbackDrive = 0
				s.swrFoldbackAt = time.Time{}
				s.txLog = s.newTxSession(x, txKind(tune, twoTone))
				if s.txSeqStop != nil {
					close(s.txSeqStop)
				}
				s.txSeqGen++
				s.txSeqStop = make(chan struct{})
			}
			seqGen, seqCh = s.txSeqGen, s.txSeqStop
			pttOutMs, rfDelayMs = clampSeqMs(x.HL2.PTTOutDelayMs), clampSeqMs(x.HL2.RFDelayMs)
			st = *x
			return nil
		})
		if err != nil {
			return err
		}
		if fresh && (pttOutMs > 0 || rfDelayMs > 0) {
			s.keySequenced(st, tune, seqGen, seqCh, pttOutMs, rfDelayMs)
			return nil
		}
		s.txHwMu.Lock()
		if s.txSeqStill(seqGen) {
			s.engine.UpdateTx(func(t *dsp.TxSettings) { t.Tune, t.TwoTone = st.Tx.Tune, st.Tx.TwoTone })
			s.engine.SetMOX(true)
			s.engine.Sync(func() {})
			s.wd.SetTX(true)
			s.client.SetTune(tune)
			s.client.SetMOX(true)
			s.syncOCMask()
		}
		s.txHwMu.Unlock()
		return nil
	}
	s.unkey(owner, nil)
	return nil
}

func clampSeqMs(v int) int {
	if v <= 0 {
		return 0
	}
	if v > 250 {
		return 250
	}
	return v
}

func waitSeqCancel(ch <-chan struct{}, d time.Duration, done <-chan struct{}) bool {
	if d <= 0 {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ch:
		return false
	case <-done:
		return false
	}
}

func (s *Station) txSeqStill(gen uint64) bool {
	s.mu.Lock()
	ok := s.txSeqGen == gen
	s.mu.Unlock()
	return ok
}

func (s *Station) keySequenced(st State, tune bool, seqGen uint64, seqCh <-chan struct{}, pttOutMs, rfDelayMs int) {
	s.txHwMu.Lock()
	ok := s.txSeqStill(seqGen)
	if ok {
		s.syncOCMask()
		if pttOutMs == 0 {
			s.client.SetTune(tune)
			s.client.SetMOX(true)
			s.wd.SetTX(true)
		}
	}
	s.txHwMu.Unlock()
	if !ok {
		return
	}
	if pttOutMs > 0 {
		if !waitSeqCancel(seqCh, time.Duration(pttOutMs)*time.Millisecond, s.ctx.Done()) {
			return
		}
		s.txHwMu.Lock()
		ok = s.txSeqStill(seqGen)
		if ok {
			s.client.SetTune(tune)
			s.client.SetMOX(true)
			s.wd.SetTX(true)
		}
		s.txHwMu.Unlock()
		if !ok {
			return
		}
	}
	if rfDelayMs > 0 {
		if !waitSeqCancel(seqCh, time.Duration(rfDelayMs)*time.Millisecond, s.ctx.Done()) {
			return
		}
	}
	s.txHwMu.Lock()
	if s.txSeqStill(seqGen) {
		s.engine.UpdateTx(func(t *dsp.TxSettings) { t.Tune, t.TwoTone = st.Tx.Tune, st.Tx.TwoTone })
		s.engine.SetMOX(true)
		s.engine.Sync(func() {})
		s.wd.SetTX(true)
	}
	s.txHwMu.Unlock()
}

// unkey drops TX. owner "" (or the current owner) always succeeds.
func (s *Station) unkey(owner string, alert *dsp.Alert) {
	var done txSession
	var cwx bool
	var st State
	var skipped bool
	var unkeyGen uint64
	var keyUpMs int
	var unkeyCh chan struct{}
	var hadFoldback bool
	var restoreDrive float64
	_ = s.mutate(func(x *State) error {
		if owner != "" && alert == nil && x.MOX && x.TxOwner != "" && x.TxOwner != owner {
			skipped = true
			return nil
		}
		if s.txSeqStop != nil {
			close(s.txSeqStop)
			s.txSeqStop = nil
		}
		s.txSeqGen++
		unkeyGen = s.txSeqGen
		hadFoldback, restoreDrive = s.swrFoldback, x.Drive
		s.swrFoldback, s.swrFoldbackDrive, s.swrFoldbackAt = false, 0, time.Time{}
		if alert == nil && x.HL2.KeyUpDelayMs > 0 {
			keyUpMs = clampSeqMs(x.HL2.KeyUpDelayMs)
			unkeyCh = make(chan struct{})
			s.txSeqStop = unkeyCh
		}
		done, s.txLog = s.txLog, txSession{}
		if done.active {
			done.head.File = s.txLogNameLocked(done.head)
		}
		x.MOX, x.Tune, x.TxOwner = false, false, ""
		x.Tx.Tune, x.Tx.TwoTone = false, false
		cwx, x.CWX.Active = x.CWX.Active, false
		st = *x
		if alert != nil {
			a := *alert
			x.LastAlert = &a
		}
		return nil
	})
	if skipped {
		return
	}
	if keyUpMs > 0 && alert == nil {
		s.txHwMu.Lock()
		if s.engine != nil {
			s.engine.SetMOX(false)
			s.engine.UpdateTx(func(t *dsp.TxSettings) { t.Tune, t.TwoTone = false, false })
		}
		if s.wd != nil {
			s.wd.SetTX(false)
		}
		if hadFoldback && s.client != nil {
			s.client.SetPower(restoreDrive)
		}
		s.txHwMu.Unlock()
		if waitSeqCancel(unkeyCh, time.Duration(keyUpMs)*time.Millisecond, s.ctx.Done()) {
			s.txHwMu.Lock()
			if s.txSeqStill(unkeyGen) && s.client != nil {
				s.client.SetMOX(false)
				s.client.SetTune(false)
				if cwx {
					s.client.SetCWX(false, 0)
					s.setTxNCOs(st)
				}
				s.syncOCMask()
			}
			s.txHwMu.Unlock()
		}
	} else {
		s.txHwMu.Lock()
		if s.client != nil {
			s.client.SetMOX(false) // also flushes the TX IQ ring
			s.client.SetTune(false)
			if hadFoldback {
				s.client.SetPower(restoreDrive)
			}
			if cwx {
				s.client.SetCWX(false, 0) // drops the rest of the key stream
				s.setTxNCOs(st)           // back from the CW carrier offset
			}
			s.syncOCMask()
		}
		if s.engine != nil {
			s.engine.SetMOX(false)
			s.engine.UpdateTx(func(t *dsp.TxSettings) { t.Tune, t.TwoTone = false, false })
		}
		if s.wd != nil {
			s.wd.SetTX(false)
		}
		s.txHwMu.Unlock()
	}
	if done.active {
		h := done.finish(alert, time.Now())
		s.cfg.Logf("%s", txLogLine(h))
		s.queueTxLog(txLogJob{head: h, samples: done.samples})
	}
}

// ReleaseOwner drops TX if owner holds it (operator disconnected).
func (s *Station) ReleaseOwner(owner string) bool {
	s.mu.Lock()
	held := s.st.MOX && s.st.TxOwner == owner
	s.mu.Unlock()
	if held {
		s.wd.ForceDrop(dsp.AlertDeadman, "operator disconnected while transmitting")
	}
	return held
}

// TxHeartbeat feeds the deadman from the operator holding TX.
func (s *Station) TxHeartbeat(owner string) {
	s.mu.Lock()
	ok := s.st.MOX && s.st.TxOwner == owner
	s.mu.Unlock()
	if ok {
		s.wd.FeedTxHeartbeat()
	}
}

// MicAllowed reports whether owner's microphone may reach the TX chain.
func (s *Station) MicAllowed(owner string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.MOX && !s.st.Tune && !s.st.CWX.Active && s.st.TxOwner == owner && owner != ""
}

// ForceDropTX latches an external interlock (amplifier fault, e-stop).
func (s *Station) ForceDropTX(reason string) { s.wd.ForceDropTX(reason) }

// ClearInterlock releases the interlock.
func (s *Station) ClearInterlock() {
	s.wd.ClearInterlock()
	_ = s.mutate(func(x *State) error { x.Interlock = ""; return nil })
}

func (s *Station) onWatchdogDrop(a dsp.Alert) {
	s.cfg.Logf("TX dropped by watchdog: %s: %s", a.Kind, a.Reason)
	s.unkey("", &a)
	il := s.wd.Interlock()
	_ = s.mutate(func(x *State) error { x.Interlock = il; return nil })
	s.mu.Lock()
	s.publishLocked(Event{Type: EventAlert, Data: a})
	s.mu.Unlock()
}

// Transmitting reports MOX (TUNE implies MOX).
func (s *Station) Transmitting() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.st.MOX }

// PublishAmp broadcasts an amplifier telemetry change as an `amp` event.
func (s *Station) PublishAmp(t any) {
	s.mu.Lock()
	s.publishLocked(Event{Type: EventAmp, Data: t})
	s.mu.Unlock()
}

// AmpCommand forwards an amplifier command.
func (s *Station) AmpCommand(cmd string, args json.RawMessage) error {
	s.mu.Lock()
	h := s.amp
	s.mu.Unlock()
	if h.Command == nil {
		return errors.New("no amplifier configured")
	}
	return h.Command(cmd, args)
}

// --- telemetry ---------------------------------------------------------------------

func (s *Station) telemetryLoop() {
	t := time.NewTicker(s.cfg.MetersInterval)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.syncRadio()
		m := s.Meters()
		if m.MOX {
			s.checkTXSWR(m)
			s.traceTx(m)
		}
		s.wd.UpdateTempC(m.TempC)
		s.mu.Lock()
		s.publishLocked(Event{Type: EventMeters, Data: m})
		s.mu.Unlock()
	}
}

func (s *Station) checkTXSWR(m Meters) {
	if s.wd == nil {
		return
	}
	wcfg := s.wd.Config()
	if wcfg.SWRProtectionDisabled {
		s.wd.UpdateSWR(1.0)
		return
	}
	s.mu.Lock()
	mox := s.st.MOX
	tune := s.st.Tune
	baseDrive := s.st.Drive
	foldback := s.swrFoldback
	foldDrive := s.swrFoldbackDrive
	foldAt := s.swrFoldbackAt
	s.mu.Unlock()
	if !mox {
		return
	}
	if tune && wcfg.SWRTuneIgnoreW > 0 && m.FwdW <= wcfg.SWRTuneIgnoreW {
		s.wd.UpdateSWR(1.0)
		return
	}
	// Open or disconnected antenna: nearly all forward power comes right back.
	if !tune && m.FwdW >= 2.0 && (m.FwdW-m.RevW) < 0.25 && m.SWR >= 8.0 {
		s.wd.ForceDrop(dsp.AlertSWR, fmt.Sprintf("Open antenna / full reflection (FWD %.2f W, REV %.2f W, SWR %.1f)", m.FwdW, m.RevW, m.SWR))
		return
	}
	// Automatic SWR power foldback: limit / (swr + 1) like Thetis, paced for telemetry settle.
	if wcfg.SWRWindBack && m.SWR > wcfg.SWRLimit && m.FwdW >= 0.25 {
		cur := baseDrive
		if foldback && foldDrive > 0 {
			cur = foldDrive
		}
		ratio := wcfg.SWRLimit / (m.SWR + 1.0)
		if ratio > 0.85 {
			ratio = 0.85
		}
		if ratio < 0.1 {
			ratio = 0.1
		}
		next := math.Round(cur*ratio*1000) / 1000
		if next < 0.05 {
			next = 0.05
		}
		if !foldback || (time.Since(foldAt) >= 180*time.Millisecond && next < cur-0.005) {
			s.mu.Lock()
			if s.st.MOX {
				s.swrFoldback = true
				s.swrFoldbackDrive = next
				s.swrFoldbackAt = time.Now()
			}
			s.mu.Unlock()
			if s.client != nil {
				s.client.SetPower(next)
			}
			s.cfg.Logf("SWR foldback: SWR %.2f > %.2f, drive %.0f%% -> %.0f%%", m.SWR, wcfg.SWRLimit, cur*100, next*100)
		}
		if m.SWR <= wcfg.SWRLimit*1.5 && next > 0.05 {
			s.wd.UpdateSWR(1.0)
			return
		}
	}
	s.wd.UpdateSWR(m.SWR)
}

// Meters returns the current meter snapshot.
func (s *Station) Meters() Meters {
	var m Meters
	if s.client == nil || s.engine == nil {
		return m
	}
	tel := s.client.Telemetry()
	dm := s.engine.Meters()
	s.mu.Lock()
	mox := s.st.MOX
	txs := s.st.Tx
	amp := s.amp.Telemetry
	psOn := s.st.PS.Enabled
	foldback := s.swrFoldback
	s.mu.Unlock()
	m = Meters{
		SdBm: round1(dm.SdBm), SUnits: SUnits(dm.SdBm), ADCClip: tel.ADCClip,
		S2dBm: s2dBm(dm), S2Units: s2Units(dm),
		TempC: round1(tel.TempC), FwdW: round2(tel.FwdWAvg), RevW: round2(tel.RevWAvg), SWR: round2(tel.SWR), SWRFoldback: foldback,
		PAAmps: round2(tel.PACurrentA), TxFifoMs: round1(tel.TxFifoMs), MOX: mox,
		TxMicDb: -200, TxLvlrDb: 0, TxCFCDb: 0, TxCompDb: -200, TxALCDb: 0, TxOutDb: -200,
	}
	if mox {
		// a gain meter without a reading yet (-400, the first tick of a
		// transmission) is no gain change
		gain := func(v float64) float64 {
			if v < -300 {
				return 0
			}
			return round1(v)
		}
		m.TxMicDb, m.TxLvlrDb, m.TxCFCDb = round1(dm.MicPk), gain(dm.LvlrGain), gain(dm.CFCGain)
		m.TxCompDb, m.TxALCDb, m.TxOutDb = round1(dm.CompPk), gain(dm.ALCGain), round1(dm.OutPk)
		m.TxCompGRDb = round1(compressionDb(txs, dm))
	}
	if amp != nil {
		m.Amp = amp()
	}
	if psOn {
		pi := s.engine.PSInfo()
		m.PS = &pi
	}
	return m
}

// compressionDb estimates the gain reduction of the speech compressor:
// level going in (the last active stage before it) plus the compressor
// gain, minus what comes out.
func compressionDb(tx dsp.TxSettings, m dsp.Meters) float64 {
	eff := tx.Effective()
	if !eff.Compressor || m.CompPk < -300 {
		return 0
	}
	pre := m.MicPk
	for _, v := range []struct {
		on bool
		pk float64
	}{{eff.EQ, m.EqPk}, {eff.Leveler, m.LvlrPk}, {eff.CFC, m.CFCPk}} {
		if v.on && v.pk > -300 {
			pre = v.pk
		}
	}
	if pre < -300 {
		return 0
	}
	return math.Max(0, math.Min(40, pre+tx.CompressorDb-m.CompPk))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func s2dBm(dm dsp.Meters) *float64 {
	if dm.Rx2SdBm <= -199 {
		return nil
	}
	v := round1(dm.Rx2SdBm)
	return &v
}

func s2Units(dm dsp.Meters) string {
	if dm.Rx2SdBm <= -199 {
		return ""
	}
	return SUnits(dm.Rx2SdBm)
}

// SUnits renders dBm as S-units (S9 = -73 dBm, 6 dB per unit).
func SUnits(dbm float64) string {
	if math.IsNaN(dbm) || math.IsInf(dbm, 0) || dbm <= -190 {
		return "—"
	}
	if dbm < -124 {
		return "S0"
	}
	if dbm < -72.5 {
		s := int(math.Round((dbm+73)/6)) + 9
		s = min(max(s, 1), 9)
		return fmt.Sprintf("S%d", s)
	}
	over := int(math.Round(dbm + 73))
	if over <= 0 {
		return "S9"
	}
	return fmt.Sprintf("S9+%d", over)
}

// --- bands ------------------------------------------------------------------------------

// Band is an amateur band with a default frequency and mode.
type Band struct {
	Name      string
	Low, High float64
	Default   float64
	Mode      string
}

var bands = []Band{
	{"160m", 1_800_000, 2_000_000, 1_840_000, "LSB"},
	{"80m", 3_500_000, 3_800_000, 3_700_000, "LSB"},
	{"60m", 5_351_500, 5_366_500, 5_357_000, "USB"},
	{"40m", 7_000_000, 7_200_000, 7_100_000, "LSB"},
	{"30m", 10_100_000, 10_150_000, 10_120_000, "CWU"},
	{"20m", 14_000_000, 14_350_000, 14_200_000, "USB"},
	{"17m", 18_068_000, 18_168_000, 18_130_000, "USB"},
	{"15m", 21_000_000, 21_450_000, 21_300_000, "USB"},
	{"12m", 24_890_000, 24_990_000, 24_950_000, "USB"},
	{"10m", 28_000_000, 29_700_000, 28_500_000, "USB"},
	{"6m", 50_000_000, 54_000_000, 50_150_000, "USB"},
}

// Bands lists the supported bands.
func Bands() []Band {
	out := append([]Band(nil), bands...)
	sort.Slice(out, func(i, j int) bool { return out[i].Low < out[j].Low })
	return out
}

// BandFor names the band containing hz ("" outside the ham bands).
func BandFor(hz float64) string {
	for _, b := range bands {
		if hz >= b.Low && hz <= b.High {
			return b.Name
		}
	}
	return ""
}

func bandByName(n string) (Band, bool) {
	for _, b := range bands {
		if b.Name == n {
			return b, true
		}
	}
	return Band{}, false
}
