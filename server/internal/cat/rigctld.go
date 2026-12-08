// SPDX-License-Identifier: GPL-2.0-or-later

// Package cat is a small CAT bridge for logging / digital-mode programs:
// a TCP server speaking the Hamlib "NET rigctl" text protocol (rigctld),
// so WSJT-X, JTDX, fldigi and loggers select "Hamlib NET rigctl" with
// host:4532 and control the station.
//
// TX safety: CAT never owns the transmitter on its own. "T 1" keys TX on
// behalf of the browser operator who was active most recently; that
// browser then sees the TX as its own, sends the deadman heartbeat and
// feeds its microphone (e.g. a virtual audio cable from WSJT-X). If the
// browser goes away, the deadman drops TX within 500 ms as usual. CAT PTT
// is off unless Config.AllowPTT is set.
package cat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config is the "cat" section of config.json.
type Config struct {
	Enabled bool   `json:"enabled"`
	Listen  string `json:"listen,omitempty"` // default 0.0.0.0:4532
	// AllowPTT lets "T 1" key the transmitter (on behalf of the active
	// browser operator, see the package comment).
	AllowPTT bool `json:"allow_ptt,omitempty"`
}

// DefaultListen is the rigctld port.
const DefaultListen = "0.0.0.0:4532"

// Snapshot is the radio state CAT reports.
type Snapshot struct {
	VFOA, VFOB float64
	Mode       string // HermesOnline mode name (USB, CWU, DIGU, ...)
	Low, High  float64
	Split      bool
	MOX        bool
	Tune       bool // the MOX is the tune carrier
	TxOwner    string
	SdBm       float64
	Drive      float64 // 0..1
	CWPitch    float64
}

// Radio is the station as seen by CAT.
type Radio interface {
	Snapshot() Snapshot
	SetFreq(vfo string, hz float64) error
	SetMode(mode string) error
	SetFilter(low, high float64) error
	SetSplit(on bool) error
	SetDrive(frac float64) error
	SetPTT(owner string, on bool) error
}

// Holder is implemented by a Radio that sleeps while nobody is connected:
// every CAT connection holds it awake until it closes.
type Holder interface {
	Hold() (release func())
}

// Hamlib error codes (sent negated as "RPRT -n").
const (
	rigOK      = 0
	rigEINVAL  = 1
	rigENIMPL  = 4
	rigEIO     = 6
	rigEPROTO  = 8
	rigERJCTED = 9
)

// Server is the rigctld-compatible TCP server.
type Server struct {
	radio    Radio
	operator func() string // most recently active browser client ("" = none)
	logf     func(string, ...any)

	mu     sync.Mutex
	cfg    Config
	ln     net.Listener
	cancel context.CancelFunc
	conns  map[net.Conn]struct{}
	keyed  string // operator CAT keyed TX for ("" = CAT did not key)
	wg     sync.WaitGroup
	closed bool
}

// New creates the server; call Reconfigure to start listening.
func New(radio Radio, operator func() string, logf func(string, ...any)) *Server {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Server{radio: radio, operator: operator, logf: logf, conns: map[net.Conn]struct{}{}}
}

// Reconfigure applies a new config, (re)starting the listener when the
// address or the enabled flag changed.
func (s *Server) Reconfigure(cfg Config) error {
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	s.mu.Lock()
	old := s.cfg
	running := s.ln != nil
	s.cfg = cfg
	s.mu.Unlock()
	if running && cfg.Enabled && old.Listen == cfg.Listen {
		return nil // only AllowPTT changed: read per command
	}
	s.stop()
	if !cfg.Enabled {
		return nil
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("cat: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.ln, s.cancel = ln, cancel
	s.mu.Unlock()
	s.logf("CAT: rigctld protocol on %s (PTT %v)", ln.Addr(), cfg.AllowPTT)
	s.wg.Add(1)
	go s.acceptLoop(ctx, ln)
	return nil
}

// Addr is the listening address (nil when stopped).
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Close stops the listener and drops all clients.
func (s *Server) Close() {
	s.stop()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
}

func (s *Server) stop() {
	s.mu.Lock()
	ln, cancel := s.ln, s.cancel
	s.ln, s.cancel = nil, nil
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
		cancel()
		s.wg.Wait()
	}
}

func (s *Server) acceptLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serve(c)
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		}()
	}
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	s.logf("CAT: client %s connected", c.RemoteAddr())
	if h, ok := s.radio.(Holder); ok {
		release := h.Hold() // wakes a sleeping radio
		defer release()
	}
	r := bufio.NewReaderSize(c, 4096)
	w := bufio.NewWriter(c)
	sess := s.NewSession()
	for {
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Minute))
		line, err := r.ReadString('\n')
		if err != nil && line == "" {
			s.logf("CAT: client %s disconnected", c.RemoteAddr())
			return
		}
		quit := sess.HandleLine(w, strings.TrimRight(line, "\r\n"))
		_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if w.Flush() != nil || quit {
			return
		}
	}
}

// field is one named value of a reply (extended mode prints the name).
type field struct{ name, value string }

// cmdSpec describes one rigctld command.
type cmdSpec struct {
	long  string
	nargs int
	run   func(c *Session, args []string) ([]field, int)
}

var shortCmds map[string]*cmdSpec
var longCmds map[string]*cmdSpec

func init() {
	specs := map[string]*cmdSpec{
		"f": {"get_freq", 0, (*Session).getFreq},
		"F": {"set_freq", 1, (*Session).setFreq},
		"m": {"get_mode", 0, (*Session).getMode},
		"M": {"set_mode", 2, (*Session).setMode},
		"v": {"get_vfo", 0, (*Session).getVFO},
		"V": {"set_vfo", 1, (*Session).setVFO},
		"t": {"get_ptt", 0, (*Session).getPTT},
		"T": {"set_ptt", 1, (*Session).setPTT},
		"s": {"get_split_vfo", 0, (*Session).getSplit},
		"S": {"set_split_vfo", 2, (*Session).setSplit},
		"i": {"get_split_freq", 0, (*Session).getSplitFreq},
		"I": {"set_split_freq", 1, (*Session).setSplitFreq},
		"x": {"get_split_mode", 0, (*Session).getMode},
		"X": {"set_split_mode", 2, func(*Session, []string) ([]field, int) { return nil, rigOK }}, // one mode for RX and TX
		"l": {"get_level", 1, (*Session).getLevel},
		"L": {"set_level", 2, (*Session).setLevel},
		"_": {"get_info", 0, func(*Session, []string) ([]field, int) { return []field{{"Info", "HermesOnline HL2"}}, rigOK }},
		"q": {"quit", 0, nil},
		"Q": {"quit", 0, nil},
	}
	extra := map[string]*cmdSpec{
		"dump_state":    {"dump_state", 0, (*Session).dumpState},
		"chk_vfo":       {"chk_vfo", 0, func(*Session, []string) ([]field, int) { return []field{{"ChkVFO", "0"}}, rigOK }},
		"get_powerstat": {"get_powerstat", 0, func(*Session, []string) ([]field, int) { return []field{{"Power Status", "1"}}, rigOK }},
		"get_lock_mode": {"get_lock_mode", 0, func(*Session, []string) ([]field, int) { return []field{{"Locked", "0"}}, rigOK }},
	}
	shortCmds, longCmds = map[string]*cmdSpec{}, map[string]*cmdSpec{}
	for k, v := range specs {
		shortCmds[k] = v
		longCmds[v.long] = v
	}
	for k, v := range extra {
		longCmds[k] = v
	}
}

// Session is one client connection: Hamlib clients select a VFO ("V VFOB")
// and then address it with the plain frequency commands.
type Session struct {
	s   *Server
	vfo string // "a" or "b"
}

// NewSession starts a protocol session (one per TCP connection).
func (s *Server) NewSession() *Session { return &Session{s: s, vfo: "a"} }

// HandleLine executes one protocol line and writes the reply. It returns
// true when the client asked to quit. Plain mode replies with bare values
// (get) or "RPRT n" (set); a leading '+' selects the extended format.
func (c *Session) HandleLine(w *bufio.Writer, line string) (quit bool) {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	ext := false
	if line[0] == '+' {
		ext = true
		line = strings.TrimSpace(line[1:])
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return false
	}
	for len(toks) > 0 {
		var spec *cmdSpec
		name := toks[0]
		if strings.HasPrefix(name, `\`) {
			spec = longCmds[name[1:]]
		} else {
			spec = shortCmds[name]
		}
		if spec == nil {
			fmt.Fprintf(w, "RPRT -%d\n", rigENIMPL)
			return false
		}
		if spec.run == nil {
			return true
		}
		if len(toks)-1 < spec.nargs {
			fmt.Fprintf(w, "RPRT -%d\n", rigEINVAL)
			return false
		}
		args := toks[1 : 1+spec.nargs]
		toks = toks[1+spec.nargs:]
		fields, code := spec.run(c, args)
		writeReply(w, ext, spec, args, fields, code)
	}
	return false
}

func writeReply(w *bufio.Writer, ext bool, spec *cmdSpec, args []string, fields []field, code int) {
	if ext {
		fmt.Fprintf(w, "%s:", spec.long)
		for _, a := range args {
			fmt.Fprintf(w, " %s", a)
		}
		w.WriteString("\n")
		for _, f := range fields {
			if f.name == "" {
				fmt.Fprintf(w, "%s\n", f.value)
			} else {
				fmt.Fprintf(w, "%s: %s\n", f.name, f.value)
			}
		}
		fmt.Fprintf(w, "RPRT %d\n", -code)
		return
	}
	if code != rigOK {
		fmt.Fprintf(w, "RPRT -%d\n", code)
		return
	}
	if len(fields) == 0 {
		w.WriteString("RPRT 0\n")
		return
	}
	for _, f := range fields {
		fmt.Fprintf(w, "%s\n", f.value)
	}
}

// ---- commands ----------------------------------------------------------------

func hz(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }

func parseHz(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && v > 0
}

func (c *Session) getFreq([]string) ([]field, int) {
	sn := c.s.radio.Snapshot()
	if c.vfo == "b" {
		return []field{{"Frequency", hz(sn.VFOB)}}, rigOK
	}
	return []field{{"Frequency", hz(sn.VFOA)}}, rigOK
}

func (c *Session) setFreq(a []string) ([]field, int) {
	s := c.s
	v, ok := parseHz(a[0])
	if !ok {
		return nil, rigEINVAL
	}
	if err := s.radio.SetFreq(c.vfo, v); err != nil {
		return nil, rigEINVAL
	}
	return nil, rigOK
}

func (c *Session) getMode([]string) ([]field, int) {
	s := c.s
	sn := s.radio.Snapshot()
	return []field{{"Mode", HamlibMode(sn.Mode)}, {"Passband", hz(sn.High - sn.Low)}}, rigOK
}

func (c *Session) setMode(a []string) ([]field, int) {
	s := c.s
	mode, ok := StationMode(a[0])
	if !ok {
		return nil, rigEINVAL
	}
	pb, err := strconv.ParseFloat(a[1], 64)
	if err != nil {
		return nil, rigEINVAL
	}
	sn := s.radio.Snapshot()
	if mode != sn.Mode {
		if err := s.radio.SetMode(mode); err != nil {
			return nil, rigEINVAL
		}
		sn = s.radio.Snapshot()
	}
	// pb <= 0: keep the mode's default (0 = normal, -1 = no change)
	if pb > 0 && pb != sn.High-sn.Low {
		lo, hi := FilterForWidth(mode, pb, sn.CWPitch)
		if err := s.radio.SetFilter(lo, hi); err != nil {
			return nil, rigEINVAL
		}
	}
	return nil, rigOK
}

// getVFO / setVFO: the VFO the plain frequency commands address on this
// connection (VFO B is the split TX VFO of the station).
func (c *Session) getVFO([]string) ([]field, int) {
	if c.vfo == "b" {
		return []field{{"VFO", "VFOB"}}, rigOK
	}
	return []field{{"VFO", "VFOA"}}, rigOK
}

func (c *Session) setVFO(a []string) ([]field, int) {
	switch strings.ToUpper(a[0]) {
	case "VFOA", "MAIN", "RX", "MAINA":
		c.vfo = "a"
	case "VFOB", "SUB", "TX", "MAINB":
		c.vfo = "b"
	case "CURRVFO":
	default:
		return nil, rigEINVAL
	}
	return nil, rigOK
}

func (c *Session) getPTT([]string) ([]field, int) {
	s := c.s
	if s.radio.Snapshot().MOX {
		return []field{{"PTT", "1"}}, rigOK
	}
	// the CAT transmission ended elsewhere (Esc, deadman, interlock):
	// forget it, so a later "T 0" cannot cut the operator's own TX
	s.mu.Lock()
	s.keyed = ""
	s.mu.Unlock()
	return []field{{"PTT", "0"}}, rigOK
}

func (c *Session) setPTT(a []string) ([]field, int) {
	s := c.s
	on := a[0] != "0"
	s.mu.Lock()
	allow := s.cfg.AllowPTT
	keyed := s.keyed
	s.mu.Unlock()
	if !on {
		// only release a transmission CAT started; never cut an operator's own TX
		if keyed == "" {
			return nil, rigOK
		}
		s.mu.Lock()
		s.keyed = ""
		s.mu.Unlock()
		if sn := s.radio.Snapshot(); sn.MOX && sn.TxOwner == keyed {
			_ = s.radio.SetPTT(keyed, false)
		}
		return nil, rigOK
	}
	if !allow {
		return nil, rigERJCTED
	}
	op := ""
	if s.operator != nil {
		op = s.operator()
	}
	if op == "" {
		s.logf("CAT: PTT refused, no browser operator connected (it supplies audio and the TX heartbeat)")
		return nil, rigERJCTED
	}
	if err := s.radio.SetPTT(op, true); err != nil {
		s.logf("CAT: PTT refused: %v", err)
		return nil, rigERJCTED
	}
	s.mu.Lock()
	s.keyed = op
	s.mu.Unlock()
	return nil, rigOK
}

func (c *Session) getSplit([]string) ([]field, int) {
	s := c.s
	sn := s.radio.Snapshot()
	if sn.Split {
		return []field{{"Split", "1"}, {"TX VFO", "VFOB"}}, rigOK
	}
	return []field{{"Split", "0"}, {"TX VFO", "VFOA"}}, rigOK
}

func (c *Session) setSplit(a []string) ([]field, int) {
	s := c.s
	if err := s.radio.SetSplit(a[0] != "0"); err != nil {
		return nil, rigEINVAL
	}
	return nil, rigOK
}

func (c *Session) getSplitFreq([]string) ([]field, int) {
	s := c.s
	return []field{{"TX Frequency", hz(s.radio.Snapshot().VFOB)}}, rigOK
}

func (c *Session) setSplitFreq(a []string) ([]field, int) {
	s := c.s
	v, ok := parseHz(a[0])
	if !ok {
		return nil, rigEINVAL
	}
	if err := s.radio.SetFreq("b", v); err != nil {
		return nil, rigEINVAL
	}
	return nil, rigOK
}

func (c *Session) getLevel(a []string) ([]field, int) {
	s := c.s
	sn := s.radio.Snapshot()
	switch strings.ToUpper(a[0]) {
	case "STRENGTH": // dB relative to S9 (-73 dBm)
		return []field{{"", strconv.Itoa(int(math.Round(sn.SdBm + 73)))}}, rigOK
	case "RFPOWER":
		return []field{{"", strconv.FormatFloat(sn.Drive, 'f', 3, 64)}}, rigOK
	}
	return nil, rigEINVAL
}

func (c *Session) setLevel(a []string) ([]field, int) {
	s := c.s
	if strings.ToUpper(a[0]) != "RFPOWER" {
		return nil, rigEINVAL
	}
	v, err := strconv.ParseFloat(a[1], 64)
	if err != nil || v < 0 || v > 1 {
		return nil, rigEINVAL
	}
	if err := s.radio.SetDrive(v); err != nil {
		return nil, rigEIO
	}
	return nil, rigOK
}

// dumpState answers \dump_state, which netrigctl reads when it opens the
// rig (protocol 1: base block, then key=value lines up to "done").
func (*Session) dumpState([]string) ([]field, int) {
	const modes = modeAM | modeCW | modeUSB | modeLSB | modeFM | modeCWR | modePKTLSB | modePKTUSB | modeSAM | modeDSB
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("1")                                        // protocol version
	p("2")                                        // rig model (NET rigctl)
	p("0")                                        // ITU region (unused)
	p("10000 60000000 0x%x -1 -1 0x3 0x0", modes) // RX range, VFO A|B
	p("0 0 0 0 0 0 0")
	for _, r := range [][2]float64{{1.8e6, 2e6}, {3.5e6, 4e6}, {5.3e6, 5.41e6}, {7e6, 7.3e6}, {10.1e6, 10.15e6}, {14e6, 14.35e6}, {18.068e6, 18.168e6}, {21e6, 21.45e6}, {24.89e6, 24.99e6}, {28e6, 29.7e6}, {50e6, 54e6}} {
		p("%.0f %.0f 0x%x 100 5000 0x3 0x0", r[0], r[1], modes) // HL2: up to 5 W
	}
	p("0 0 0 0 0 0 0")
	p("0x%x 1", modes)
	p("0x%x 10", modes)
	p("0x%x 100", modes)
	p("0 0")
	p("0x%x 2400", modeUSB|modeLSB|modePKTUSB|modePKTLSB)
	p("0x%x 500", modeCW|modeCWR)
	p("0x%x 6000", modeAM|modeSAM|modeDSB)
	p("0x%x 12000", modeFM)
	p("0 0")
	p("0")                                // max_rit
	p("0")                                // max_xit
	p("0")                                // max_ifshift
	p("0")                                // announces
	p("")                                 // preamp list
	p("")                                 // attenuator list
	p("0x0")                              // has_get_func
	p("0x0")                              // has_set_func
	p("0x%x", levelRFPower|levelStrength) // has_get_level
	p("0x%x", levelRFPower)               // has_set_level
	p("0x0")                              // has_get_parm
	p("0x0")                              // has_set_parm
	p("vfo_ops=0x0")
	p("ptt_type=0x1") // RIG_PTT_RIG
	p("targetable_vfo=0x0")
	p("has_set_vfo=1")
	p("has_get_vfo=1")
	p("has_set_freq=1")
	p("has_get_freq=1")
	p("has_set_conf=0")
	p("has_get_conf=0")
	p("has_power2mW=0")
	p("has_mW2power=0")
	p("has_get_ant=0")
	p("has_set_ant=0")
	p("timeout=1000")
	p("rig_model=2")
	p("rigctld_version=HermesOnline")
	b.WriteString("done")
	return []field{{"", b.String()}}, rigOK
}

// Hamlib level bits used in \dump_state.
const (
	levelRFPower  = 1 << 12
	levelStrength = 1 << 30
)
