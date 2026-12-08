// SPDX-License-Identifier: GPL-2.0-or-later

package cat

// TCI: the ExpertSDR "Transceiver Control Interface", a WebSocket text
// protocol ("command:arg,arg;") that loggers, SDC, N1MM+, Log4OM and
// band-following programs use instead of a serial CAT port. The station
// answers the control part: frequencies (dds / vfo), modulation, the RX
// filter, split, drive, the S-meter and PTT. Audio and IQ over TCI are not
// offered: the operator's browser stays the audio path.
//
// TX safety is the CAT policy: TCI keys the transmitter only with
// TCIConfig.AllowPTT, on behalf of the most recently active browser operator
// (whose heartbeat and microphone carry the transmission), and a release
// only ends a transmission TCI started. "trx:0,true,tci" (audio over TCI) is
// refused: the browser microphone would go on the air instead.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// TCIConfig is the "tci" section of config.json.
type TCIConfig struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen,omitempty"` // default 0.0.0.0:40001
	// AllowPTT lets "trx" / "tune" key the transmitter (see above).
	AllowPTT bool `json:"allow_ptt,omitempty"`
}

// DefaultTCIListen is the usual TCI port.
const DefaultTCIListen = "0.0.0.0:40001"

// Tuner is implemented by a Radio that can key the tune carrier.
type Tuner interface {
	SetTune(owner string, on bool) error
}

// tciPoll is how often each connection looks for state to report.
const tciPoll = 100 * time.Millisecond

// TCIServer is the TCI WebSocket server.
type TCIServer struct {
	radio    Radio
	operator func() string
	logf     func(string, ...any)

	mu     sync.Mutex
	cfg    TCIConfig
	ln     net.Listener
	hs     *http.Server
	keyed  string // operator TCI keyed TX for ("" = TCI did not key)
	conns  map[int]context.CancelFunc
	nextID int
}

// NewTCI creates the server; call Reconfigure to start listening.
func NewTCI(radio Radio, operator func() string, logf func(string, ...any)) *TCIServer {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &TCIServer{radio: radio, operator: operator, logf: logf, conns: map[int]context.CancelFunc{}}
}

// Reconfigure applies a new config, (re)starting the listener when the
// address or the enabled flag changed.
func (s *TCIServer) Reconfigure(cfg TCIConfig) error {
	if cfg.Listen == "" {
		cfg.Listen = DefaultTCIListen
	}
	s.mu.Lock()
	old := s.cfg
	running := s.ln != nil
	s.cfg = cfg
	s.mu.Unlock()
	if running && cfg.Enabled && old.Listen == cfg.Listen {
		return nil // only AllowPTT changed: read per command
	}
	s.Close()
	if !cfg.Enabled {
		return nil
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("tci: %w", err)
	}
	hs := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	s.mu.Lock()
	s.ln, s.hs = ln, hs
	s.mu.Unlock()
	s.logf("TCI: listening on ws://%s (PTT %v)", ln.Addr(), cfg.AllowPTT)
	go func() { _ = hs.Serve(ln) }()
	return nil
}

// Addr is the listening address (nil when stopped).
func (s *TCIServer) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Close stops the listener and drops all clients.
func (s *TCIServer) Close() {
	s.mu.Lock()
	hs := s.hs
	s.ln, s.hs = nil, nil
	for _, cancel := range s.conns {
		cancel() // hijacked WebSocket connections: http.Server.Close does not see them
	}
	s.mu.Unlock()
	if hs != nil {
		_ = hs.Close()
	}
}

// ServeHTTP accepts one TCI client. Browsers from other origins are refused
// (the default origin check); TCI programs send no Origin header.
func (s *TCIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(1 << 16)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	id := s.nextID
	s.nextID++
	s.conns[id] = cancel
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.conns, id); s.mu.Unlock() }()
	defer c.CloseNow()
	s.logf("TCI: client %s connected", r.RemoteAddr)
	defer s.logf("TCI: client %s disconnected", r.RemoteAddr)
	if h, ok := s.radio.(Holder); ok {
		release := h.Hold() // wakes a sleeping radio
		defer release()
	}

	var wmu sync.Mutex
	send := func(msg string) error {
		wmu.Lock()
		defer wmu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		defer wcancel()
		return c.Write(wctx, websocket.MessageText, []byte(msg))
	}
	sess := &tciSession{s: s}
	for _, l := range tciInit() {
		if send(l) != nil {
			return
		}
	}
	sn := s.radio.Snapshot()
	last := sess.state(sn)
	for _, l := range last {
		if send(l) != nil {
			return
		}
	}
	if send("ready;") != nil {
		return
	}

	// state changes from anywhere (browser, CAT, other TCI clients)
	go func() {
		t := time.NewTicker(tciPoll)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			now := sess.state(s.radio.Snapshot())
			for i, l := range now {
				if l != last[i] && send(l) != nil {
					cancel()
					return
				}
			}
			last = now
		}
	}()

	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		for _, cmd := range strings.Split(string(data), ";") {
			for _, reply := range sess.handle(cmd) {
				if send(reply) != nil {
					return
				}
			}
		}
	}
}

// tciInit is the device description sent when a client connects.
func tciInit() []string {
	return []string{
		"protocol:ExpertSDR3,1.9;",
		"device:HermesLite2;",
		"receive_only:false;",
		"trx_count:1;",
		"channels_count:2;",
		"vfo_limits:10000,60000000;",
		"if_limits:-24000,24000;",
		"modulations_list:AM,SAM,DSB,LSB,USB,CW,NFM,DIGL,DIGU;",
		"start;",
	}
}

type tciSession struct{ s *TCIServer }

// state is the reported radio state, one line per value in a fixed order.
func (*tciSession) state(sn Snapshot) []string {
	return []string{
		fmt.Sprintf("dds:0,%s;", hz(sn.VFOA)),
		"if:0,0,0;",
		fmt.Sprintf("vfo:0,0,%s;", hz(sn.VFOA)),
		fmt.Sprintf("vfo:0,1,%s;", hz(sn.VFOB)),
		fmt.Sprintf("modulation:0,%s;", TCIMode(sn.Mode)),
		fmt.Sprintf("rx_filter_band:0,%s,%s;", hz(sn.Low), hz(sn.High)),
		fmt.Sprintf("split_enable:0,%t;", sn.Split),
		fmt.Sprintf("drive:0,%d;", int(math.Round(sn.Drive*100))),
		fmt.Sprintf("trx:0,%t;", sn.MOX && !sn.Tune),
		fmt.Sprintf("tune:0,%t;", sn.MOX && sn.Tune),
	}
}

// handle executes one command (without the ';') and returns the replies:
// a query and a set both answer with the current value.
func (c *tciSession) handle(cmd string) []string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return nil
	}
	name, rest, _ := strings.Cut(cmd, ":")
	name = strings.ToLower(strings.TrimSpace(name))
	var args []string
	if rest != "" {
		args = strings.Split(rest, ",")
		for i := range args {
			args[i] = strings.TrimSpace(args[i])
		}
	}
	r := c.s.radio
	cur := func(i int) []string { return []string{c.state(r.Snapshot())[i]} }
	if len(args) > 0 && args[0] != "0" && name != "trx_count" {
		return nil // one transceiver (RX index 0)
	}
	switch name {
	case "dds":
		if len(args) >= 2 {
			if v, ok := parseHz(args[1]); ok {
				_ = r.SetFreq("a", v)
			}
		}
		return cur(0)
	case "if":
		if len(args) >= 2 && args[1] == "1" {
			return []string{"if:0,1,0;"}
		}
		return cur(1)
	case "vfo":
		if len(args) < 2 {
			return nil
		}
		vfo, idx := "a", 2
		if args[1] == "1" {
			vfo, idx = "b", 3
		}
		if len(args) >= 3 {
			if v, ok := parseHz(args[2]); ok {
				_ = r.SetFreq(vfo, v)
			}
		}
		return cur(idx)
	case "modulation":
		if len(args) >= 2 {
			if m, ok := stationModeTCI(args[1], r.Snapshot().Mode); ok && m != r.Snapshot().Mode {
				_ = r.SetMode(m)
			}
		}
		return cur(4)
	case "rx_filter_band":
		if len(args) >= 3 {
			lo, e1 := strconv.ParseFloat(args[1], 64)
			hi, e2 := strconv.ParseFloat(args[2], 64)
			if e1 == nil && e2 == nil && hi > lo {
				_ = r.SetFilter(lo, hi)
			}
		}
		return cur(5)
	case "split_enable":
		if len(args) >= 2 {
			_ = r.SetSplit(tciBool(args[1]))
		}
		return cur(6)
	case "drive":
		if len(args) >= 2 {
			if v, err := strconv.ParseFloat(args[1], 64); err == nil && v >= 0 && v <= 100 {
				_ = r.SetDrive(v / 100)
			}
		}
		return cur(7)
	case "trx":
		if len(args) >= 2 {
			on := tciBool(args[1])
			if on && len(args) >= 3 && strings.EqualFold(args[2], "tci") {
				c.s.logf("TCI: PTT with TCI audio refused (no audio over TCI: use the browser audio path)")
			} else {
				c.ptt(on, false)
			}
		}
		return cur(8)
	case "tune":
		if len(args) >= 2 {
			c.ptt(tciBool(args[1]), true)
		}
		return cur(9)
	case "rx_smeter":
		ch := "0"
		if len(args) >= 2 {
			ch = args[1]
		}
		return []string{fmt.Sprintf("rx_smeter:0,%s,%d;", ch, int(math.Round(r.Snapshot().SdBm)))}
	case "rx_enable":
		return []string{"rx_enable:0,true;"}
	case "trx_count":
		return []string{"trx_count:1;"}
	}
	return nil // not offered (audio, IQ, spots, ...): TCI has no error reply
}

// ptt keys or releases the transmitter under the CAT safety policy.
func (c *tciSession) ptt(on, tune bool) {
	s := c.s
	s.mu.Lock()
	allow, keyed := s.cfg.AllowPTT, s.keyed
	s.mu.Unlock()
	if !on {
		// only release a transmission TCI started; never cut an operator's own TX
		if keyed == "" {
			return
		}
		s.mu.Lock()
		s.keyed = ""
		s.mu.Unlock()
		if sn := s.radio.Snapshot(); sn.MOX && sn.TxOwner == keyed {
			if err := s.key(keyed, false, sn.Tune); err != nil {
				s.logf("TCI: PTT release: %v", err)
			}
		}
		return
	}
	if !allow {
		s.logf("TCI: PTT refused (PTT is off in the TCI settings)")
		return
	}
	op := ""
	if s.operator != nil {
		op = s.operator()
	}
	if op == "" {
		s.logf("TCI: PTT refused, no browser operator connected (it supplies audio and the TX heartbeat)")
		return
	}
	if err := s.key(op, true, tune); err != nil {
		s.logf("TCI: PTT refused: %v", err)
		return
	}
	s.mu.Lock()
	s.keyed = op
	s.mu.Unlock()
}

func (s *TCIServer) key(owner string, on, tune bool) error {
	if !tune {
		return s.radio.SetPTT(owner, on)
	}
	t, ok := s.radio.(Tuner)
	if !ok {
		return errors.New("tune is not available")
	}
	return t.SetTune(owner, on)
}

func tciBool(s string) bool { return strings.EqualFold(s, "true") || s == "1" }

// TCIMode maps a station mode to its TCI name.
func TCIMode(m string) string {
	switch strings.ToUpper(m) {
	case "CWU", "CWL":
		return "CW"
	case "FM":
		return "NFM"
	case "LSB", "USB", "AM", "SAM", "DSB", "DIGL", "DIGU":
		return strings.ToUpper(m)
	}
	return "USB"
}

// stationModeTCI maps a TCI modulation to the station's mode; CW keeps the
// current sideband (CWL stays CWL).
func stationModeTCI(t, cur string) (string, bool) {
	switch strings.ToUpper(t) {
	case "CW":
		if cur == "CWL" {
			return "CWL", true
		}
		return "CWU", true
	case "NFM", "FM", "WFM":
		return "FM", true
	case "LSB", "USB", "AM", "SAM", "DSB", "DIGL", "DIGU":
		return strings.ToUpper(t), true
	}
	return "", false
}
