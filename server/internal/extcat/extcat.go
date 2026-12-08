// SPDX-License-Identifier: GPL-2.0-or-later

// Package extcat implements a serial and TCP-CAT client for external tuners and
// linear amplifiers speaking Thetis's Kenwood-extended ZZ* protocol
// (e.g. Aries ATU, Ganymede PA controller): ZZFT freq following, ZZOC/ZZOZ antenna
// port switching, ZZTU1;/0; ATU tune, ZZZS; status, and ZZZA; PA trip interlock.
package extcat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config configures the external ATU/PA CAT connection ("ext_cat" in config.json).
type Config struct {
	Enabled         bool   `json:"enabled"`
	Transport       string `json:"transport"`                  // "tcp" (default) or "serial"
	Address         string `json:"address"`                    // "host:port" or "/dev/ttyUSB0"
	Baud            int    `json:"baud,omitempty"`             // serial baud (default 38400)
	PollIntervalMs  int    `json:"poll_interval_ms,omitempty"` // status/interlock poll ms (default 1000)
	InterlockOnTrip bool   `json:"interlock_on_trip,omitempty"`
	FollowFreq      bool   `json:"follow_freq,omitempty"`
	FollowAnt       bool   `json:"follow_ant,omitempty"`
}

func (c Config) normalized() Config {
	if c.Transport == "" {
		if strings.HasPrefix(c.Address, "/") || strings.HasPrefix(strings.ToUpper(c.Address), "COM") {
			c.Transport = "serial"
		} else {
			c.Transport = "tcp"
		}
	}
	if c.Baud <= 0 {
		c.Baud = 38400
	}
	if c.PollIntervalMs <= 0 {
		c.PollIntervalMs = 1000
	} else if c.PollIntervalMs < 200 {
		c.PollIntervalMs = 200
	}
	return c
}

// State is the live status reported to the browser UI.
type State struct {
	Enabled   bool   `json:"enabled"`
	Connected bool   `json:"connected"`
	Transport string `json:"transport,omitempty"`
	Address   string `json:"address,omitempty"`
	Tuning    bool   `json:"tuning,omitempty"`
	TunerRaw  string `json:"tuner_raw,omitempty"`
	TripMask  int    `json:"trip_mask,omitempty"`
	LastCmd   string `json:"last_cmd,omitempty"`
	LastReply string `json:"last_reply,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Hooks connects external CAT events to the station watchdog and UI patches.
type Hooks struct {
	OnTrip  func(reason string)
	OnState func(State)
	Logf    func(string, ...any)
}

type rawReq struct {
	cmd   string
	reply chan rawResp
}

type rawResp struct {
	text string
	err  error
}

// Service manages a single background external CAT connection with coalesced
// frequency/antenna updates, periodic trip polling, and clean reconnects.
type Service struct {
	hooks Hooks

	mu        sync.Mutex
	cfg       Config
	st        State
	lastFreq  int64
	freqDirty bool
	rxAnt     int
	txAnt     int
	antDirty  bool
	tripped   bool

	ctx    context.Context
	cancel context.CancelFunc
	wakeCh chan struct{}
	reconf chan struct{}
	cmdCh  chan rawReq
	doneCh chan struct{}
}

// New creates and starts an external CAT client service.
func New(ctx context.Context, cfg Config, hooks Hooks) *Service {
	if hooks.Logf == nil {
		hooks.Logf = func(string, ...any) {}
	}
	sctx, cancel := context.WithCancel(ctx)
	cfg = cfg.normalized()
	s := &Service{
		hooks:  hooks,
		cfg:    cfg,
		st:     State{Enabled: cfg.Enabled, Transport: cfg.Transport, Address: cfg.Address},
		ctx:    sctx,
		cancel: cancel,
		wakeCh: make(chan struct{}, 1),
		reconf: make(chan struct{}, 1),
		cmdCh:  make(chan rawReq, 16),
		doneCh: make(chan struct{}),
	}
	go s.run()
	return s
}

// Close stops the background loop and waits for exit.
func (s *Service) Close() {
	s.cancel()
	<-s.doneCh
}

// State returns a snapshot of the current external CAT status.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

// Reconfigure applies updated config live.
func (s *Service) Reconfigure(cfg Config) {
	cfg = cfg.normalized()
	s.mu.Lock()
	same := s.cfg == cfg
	s.cfg = cfg
	if !same {
		s.tripped = false
		s.st = State{Enabled: cfg.Enabled, Transport: cfg.Transport, Address: cfg.Address}
	}
	s.mu.Unlock()
	if !same {
		s.notifyState()
		select {
		case s.reconf <- struct{}{}:
		default:
		}
		s.wake()
	}
}

// SetFreqHz notifies external CAT of the current TX frequency in Hz (coalesced).
func (s *Service) SetFreqHz(hz int64) {
	if hz <= 0 {
		return
	}
	s.mu.Lock()
	enabled := s.cfg.Enabled && s.cfg.FollowFreq
	if hz != s.lastFreq {
		s.lastFreq = hz
		if enabled {
			s.freqDirty = true
		}
	}
	s.mu.Unlock()
	if enabled {
		s.wake()
	}
}

// SetAntennas notifies external CAT of the selected RX / TX ports (0-based -> 1..4).
func (s *Service) SetAntennas(rxAnt, txAnt int) {
	s.mu.Lock()
	enabled := s.cfg.Enabled && s.cfg.FollowAnt
	if rxAnt != s.rxAnt || txAnt != s.txAnt {
		s.rxAnt, s.txAnt = rxAnt, txAnt
		if enabled {
			s.antDirty = true
		}
	}
	s.mu.Unlock()
	if enabled {
		s.wake()
	}
}

// Tune commands external ATU tuning (ZZTU1; or ZZTU0;).
func (s *Service) Tune(on bool) error {
	cmd := "ZZTU0;"
	if on {
		cmd = "ZZTU1;"
	}
	if _, err := s.SendRaw(cmd); err != nil {
		return err
	}
	s.mu.Lock()
	s.st.Tuning = on
	s.mu.Unlock()
	s.notifyState()
	return nil
}

// ResetTrip sends ZZZA32; to clear a latched PA trip and re-polls ZZZA;.
func (s *Service) ResetTrip() error {
	if _, err := s.SendRaw("ZZZA32;"); err != nil {
		return err
	}
	s.mu.Lock()
	s.tripped = false
	s.st.TripMask = 0
	s.mu.Unlock()
	s.notifyState()
	_, _ = s.SendRaw("ZZZA;")
	return nil
}

// SendRaw queues a Kenwood ZZ* command (e.g. "ZZZS;" or "ZZZA;") and waits for
// reply if it is a query (no parameters before ';') or write acknowledgment.
func (s *Service) SendRaw(cmd string) (string, error) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return "", errors.New("empty command")
	}
	if !strings.HasSuffix(cmd, ";") {
		cmd += ";"
	}
	s.mu.Lock()
	en := s.cfg.Enabled
	s.mu.Unlock()
	if !en {
		return "", errors.New("external CAT is disabled")
	}
	req := rawReq{cmd: cmd, reply: make(chan rawResp, 1)}
	select {
	case s.cmdCh <- req:
	case <-s.ctx.Done():
		return "", s.ctx.Err()
	case <-time.After(time.Second):
		return "", errors.New("external CAT queue full")
	}
	s.wake()
	select {
	case resp := <-req.reply:
		return resp.text, resp.err
	case <-s.ctx.Done():
		return "", s.ctx.Err()
	case <-time.After(2 * time.Second):
		return "", errors.New("external CAT command timeout")
	}
}

func (s *Service) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) notifyState() {
	if s.hooks.OnState != nil {
		s.hooks.OnState(s.State())
	}
}

type conn interface {
	io.ReadWriteCloser
	SetDeadline(time.Time) error
}

type deadlineRWC struct {
	io.ReadWriteCloser
}

func (d deadlineRWC) SetDeadline(time.Time) error { return nil }

func (s *Service) dial(cfg Config) (conn, error) {
	if cfg.Address == "" {
		return nil, errors.New("empty external CAT address")
	}
	if strings.EqualFold(cfg.Transport, "serial") {
		rwc, err := openSerial(cfg.Address, cfg.Baud)
		if err != nil {
			return nil, err
		}
		return deadlineRWC{rwc}, nil
	}
	c, err := net.DialTimeout("tcp", cfg.Address, 2*time.Second)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (s *Service) run() {
	defer close(s.doneCh)
	var c conn
	defer func() {
		if c != nil {
			_ = c.Close()
		}
	}()
	backoff := 500 * time.Millisecond
	var pollTicker *time.Ticker
	var pollC <-chan time.Time

	resetTicker := func(cfg Config) {
		if pollTicker != nil {
			pollTicker.Stop()
			pollTicker = nil
			pollC = nil
		}
		if cfg.Enabled && cfg.PollIntervalMs > 0 {
			pollTicker = time.NewTicker(time.Duration(cfg.PollIntervalMs) * time.Millisecond)
			pollC = pollTicker.C
		}
	}

	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	resetTicker(cfg)
	defer func() {
		if pollTicker != nil {
			pollTicker.Stop()
		}
	}()

	closeConn := func(errStr string) {
		if c != nil {
			_ = c.Close()
			c = nil
		}
		s.mu.Lock()
		changed := s.st.Connected || (errStr != "" && s.st.Error != errStr)
		s.st.Connected = false
		if errStr != "" {
			s.st.Error = errStr
		}
		s.mu.Unlock()
		if changed {
			s.notifyState()
		}
	}

	flushOfflineCmds := func(err error) {
		for {
			select {
			case req := <-s.cmdCh:
				req.reply <- rawResp{err: err}
			default:
				return
			}
		}
	}

	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.reconf:
			s.mu.Lock()
			cfg = s.cfg
			s.mu.Unlock()
			closeConn("")
			backoff = 500 * time.Millisecond
			resetTicker(cfg)
		default:
		}

		if !cfg.Enabled {
			flushOfflineCmds(errors.New("external CAT is disabled"))
			select {
			case <-s.ctx.Done():
				return
			case <-s.reconf:
				s.mu.Lock()
				cfg = s.cfg
				s.mu.Unlock()
				resetTicker(cfg)
			case <-s.wakeCh:
			}
			continue
		}

		if c == nil {
			nc, err := s.dial(cfg)
			if err != nil {
				closeConn(err.Error())
				flushOfflineCmds(err)
				t := time.NewTimer(backoff)
				select {
				case <-s.ctx.Done():
					t.Stop()
					return
				case <-s.reconf:
					t.Stop()
					s.mu.Lock()
					cfg = s.cfg
					s.mu.Unlock()
					backoff = 500 * time.Millisecond
					resetTicker(cfg)
				case <-t.C:
					if backoff < 5*time.Second {
						backoff *= 2
					}
				}
				continue
			}
			c = nc
			backoff = 500 * time.Millisecond
			s.mu.Lock()
			s.st.Connected = true
			s.st.Error = ""
			if s.cfg.FollowFreq && s.lastFreq > 0 {
				s.freqDirty = true
			}
			if s.cfg.FollowAnt {
				s.antDirty = true
			}
			s.mu.Unlock()
			s.notifyState()
			s.hooks.Logf("extcat: connected %s (%s)", cfg.Address, cfg.Transport)
		}

		if err := s.flushSyncUpdates(c, cfg); err != nil {
			closeConn(err.Error())
			continue
		}

		select {
		case <-s.ctx.Done():
			return
		case <-s.reconf:
			s.mu.Lock()
			cfg = s.cfg
			s.mu.Unlock()
			closeConn("")
			resetTicker(cfg)
		case req := <-s.cmdCh:
			reply, err := s.exchange(c, cfg, req.cmd)
			req.reply <- rawResp{text: reply, err: err}
			if err != nil {
				closeConn(err.Error())
			}
		case <-pollC:
			if err := s.pollStatus(c, cfg); err != nil {
				closeConn(err.Error())
			}
		case <-s.wakeCh:
			if err := s.flushSyncUpdates(c, cfg); err != nil {
				closeConn(err.Error())
			}
		}
	}
}

func (s *Service) flushSyncUpdates(c conn, cfg Config) error {
	s.mu.Lock()
	doFreq := s.freqDirty && cfg.FollowFreq && s.lastFreq > 0
	hz := s.lastFreq
	s.freqDirty = false
	doAnt := s.antDirty && cfg.FollowAnt
	rx, tx := s.rxAnt, s.txAnt
	s.antDirty = false
	s.mu.Unlock()

	if doFreq {
		if _, err := s.exchange(c, cfg, fmt.Sprintf("ZZFT%011d;", hz)); err != nil {
			return err
		}
	}
	if doAnt {
		if _, err := s.exchange(c, cfg, fmt.Sprintf("ZZOC%d;", tx+1)); err != nil {
			return err
		}
		if _, err := s.exchange(c, cfg, fmt.Sprintf("ZZOZ%d;", rx+1)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) pollStatus(c conn, cfg Config) error {
	if _, err := s.exchange(c, cfg, "ZZZA;"); err != nil {
		return err
	}
	if _, err := s.exchange(c, cfg, "ZZZS;"); err != nil {
		return err
	}
	return nil
}

func isQuery(cmd string) bool {
	return cmd == "ZZZA;" || cmd == "ZZZS;" || cmd == "ZZTU;" || (len(cmd) == 5 && strings.HasPrefix(cmd, "ZZ") && strings.HasSuffix(cmd, ";"))
}

func (s *Service) exchange(c conn, cfg Config, cmd string) (string, error) {
	_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
	defer func() { _ = c.SetDeadline(time.Time{}) }()
	if _, err := io.WriteString(c, cmd); err != nil {
		return "", err
	}
	var reply string
	var err error
	if isQuery(cmd) {
		reply, err = readFrame(c)
		if err != nil {
			return "", err
		}
	}
	var tripReason string
	s.mu.Lock()
	s.st.LastCmd = cmd
	if reply != "" {
		s.st.LastReply = reply
		if strings.HasPrefix(reply, "ZZZS") {
			s.st.TunerRaw = strings.TrimSuffix(reply, ";")
			if val, perr := strconv.Atoi(strings.TrimPrefix(s.st.TunerRaw, "ZZZS")); perr == nil {
				s.st.Tuning = val != 0 && val < 3 // 1/2 active tune codes on Aries
			}
		} else if strings.HasPrefix(reply, "ZZZA") {
			num := strings.TrimSuffix(strings.TrimPrefix(reply, "ZZZA"), ";")
			if mask, perr := strconv.Atoi(num); perr == nil {
				s.st.TripMask = mask
				if mask != 0 && cfg.InterlockOnTrip && !s.tripped {
					s.tripped = true
					tripReason = fmt.Sprintf("External PA trip (ZZZA 0x%X)", mask)
				} else if mask == 0 {
					s.tripped = false
				}
			}
		}
	}
	s.mu.Unlock()
	s.notifyState()
	if tripReason != "" && s.hooks.OnTrip != nil {
		s.hooks.OnTrip(tripReason)
	}
	return reply, nil
}

func readFrame(r io.Reader) (string, error) {
	var buf bytes.Buffer
	one := make([]byte, 1)
	for buf.Len() < 128 {
		n, err := r.Read(one)
		if n > 0 {
			if one[0] == '\r' || one[0] == '\n' {
				continue
			}
			buf.WriteByte(one[0])
			if one[0] == ';' {
				return buf.String(), nil
			}
		}
		if err != nil {
			return buf.String(), err
		}
	}
	return buf.String(), fmt.Errorf("frame overflow: %q", buf.String())
}
