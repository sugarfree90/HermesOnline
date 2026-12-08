// SPDX-License-Identifier: GPL-2.0-or-later

package amp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// InterlockPrefix marks interlocks raised by this module (only those are
// released automatically when the amplifier recovers).
const InterlockPrefix = "AMP"

// Hooks connect the service to the station / watchdog.
type Hooks struct {
	// TX reports whether the station is transmitting (MOX or TUNE).
	TX func() bool
	// ForceDropTX drops TX and latches the interlock (dsp.Watchdog).
	ForceDropTX func(reason string)
	// InterlockReason returns the active interlock ("" when none).
	InterlockReason func() string
	// ClearInterlock releases the interlock.
	ClearInterlock func()
	// OnChange is called after every telemetry change (outside locks).
	OnChange func(Telemetry)
	Logf     func(format string, args ...any)
}

// Service owns the amplifier state.
type Service struct {
	hooks Hooks
	now   func() time.Time

	mu          sync.Mutex
	cfg         Config
	tel         Telemetry
	lastData    time.Time
	latched     bool
	lastBand    string
	lastHz      float64
	pendingBand string
	pendingHz   float64
	mqttC       mqtt.Client
	provStop    context.CancelFunc
	baseCtx     context.Context
	httpc       *http.Client
	cmdClient   *http.Client
	raw         RawSample
}

// RawSample is the last telemetry document received (any source), kept
// so the UI can show it while the field mapping is being written.
type RawSample struct {
	ReceivedUnixMs int64           `json:"received_unix_ms"`
	Source         string          `json:"source"`
	Body           json.RawMessage `json:"body"`
}

// maxRawSample bounds the kept document.
const maxRawSample = 16 << 10

// Raw returns the last received telemetry document (Body null if none).
func (s *Service) Raw() RawSample { s.mu.Lock(); defer s.mu.Unlock(); return s.raw }

// NewService creates a service; now may be nil.
func NewService(cfg Config, hooks Hooks, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	if hooks.Logf == nil {
		hooks.Logf = func(string, ...any) {}
	}
	s := &Service{hooks: hooks, now: now, cmdClient: &http.Client{Timeout: 2 * time.Second}}
	s.setConfigLocked(cfg)
	return s
}

func (s *Service) setConfigLocked(cfg Config) {
	if cfg.StaleTimeoutSec <= 0 {
		cfg.StaleTimeoutSec = 5
	}
	if cfg.Source == "" {
		cfg.Source = SourceHTTPPush
	}
	s.cfg = cfg
	s.tel = Telemetry{Enabled: cfg.Enabled, Source: cfg.Source, Status: StatusMissing, Stale: true,
		CustomFields: []CustomFieldValue{}, FieldStatus: map[string]string{}}
	s.lastData = time.Time{}
}

// Config returns the active configuration.
func (s *Service) Config() Config { s.mu.Lock(); defer s.mu.Unlock(); return s.cfg }

// Telemetry returns a snapshot.
func (s *Service) Telemetry() Telemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.tel
	t.CustomFields = append([]CustomFieldValue(nil), s.tel.CustomFields...)
	t.Commands = make([]string, 0, len(s.cfg.Commands))
	for name, c := range s.cfg.Commands {
		if c.MQTTPayload != "" || c.HTTPURL != "" {
			t.Commands = append(t.Commands, name)
		}
	}
	sort.Strings(t.Commands)
	t.PowerInMeter = s.cfg.PowerInMeter
	t.PowerMeterMaxW = s.cfg.PowerMeterMaxW
	return t
}

// JSON returns the snapshot encoded (station meters hook); nil when the
// amplifier integration is disabled.
func (s *Service) JSON() json.RawMessage {
	t := s.Telemetry()
	if !t.Enabled {
		return nil
	}
	b, _ := json.Marshal(t)
	return b
}

// Run starts the configured provider and the staleness checker.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.baseCtx = ctx
	s.mu.Unlock()
	s.startProviders()
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.stopProviders()
			return
		case <-t.C:
			s.Tick()
		}
	}
}

// Reconfigure swaps the configuration and restarts the providers.
func (s *Service) Reconfigure(cfg Config) {
	s.stopProviders()
	s.mu.Lock()
	s.setConfigLocked(cfg)
	s.mu.Unlock()
	s.startProviders()
	s.changed()
}

func (s *Service) startProviders() {
	s.mu.Lock()
	cfg, base := s.cfg, s.baseCtx
	s.mu.Unlock()
	if base == nil || !cfg.Enabled {
		return
	}
	ctx, cancel := context.WithCancel(base)
	s.mu.Lock()
	s.provStop = cancel
	s.mu.Unlock()
	needMQTT := cfg.Source == SourceMQTT || cfg.MQTT.CommandTopic != "" || cfg.MQTT.BandPublishTopic != ""
	if needMQTT {
		s.startMQTT(ctx, cfg)
	}
	if cfg.Source == SourceHTTPPoll {
		go s.pollLoop(ctx, cfg.Poll)
	}
}

func (s *Service) stopProviders() {
	s.mu.Lock()
	stop, c := s.provStop, s.mqttC
	s.provStop, s.mqttC = nil, nil
	s.mu.Unlock()
	if stop != nil {
		stop()
	}
	if c != nil {
		c.Disconnect(250)
	}
}

// Ingest maps one telemetry document from source.
func (s *Service) Ingest(source string, body []byte) error {
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("amp telemetry is not JSON: %w", err)
	}
	s.mu.Lock()
	// keep the raw document even while disabled: it is what the mapping
	// editor shows before the integration is switched on
	if len(body) <= maxRawSample {
		s.raw = RawSample{ReceivedUnixMs: s.now().UnixMilli(), Source: source, Body: append(json.RawMessage(nil), body...)}
	}
	if !s.cfg.Enabled {
		s.mu.Unlock()
		return errors.New("amplifier integration disabled")
	}
	t := Map(&s.cfg, doc)
	t.Enabled, t.Source = true, source
	t.Connected, t.Stale = true, false
	s.lastData = s.now()
	t.LastUpdatedUnixMs = s.lastData.UnixMilli()
	t.Interlock = s.tel.Interlock
	s.tel = t
	s.mu.Unlock()
	s.evaluate()
	s.changed()
	return nil
}

// Tick updates staleness (called every 250 ms by Run; tests call it with
// an injected clock).
func (s *Service) Tick() {
	s.mu.Lock()
	if !s.cfg.Enabled {
		s.mu.Unlock()
		return
	}
	timeout := time.Duration(s.cfg.StaleTimeoutSec * float64(time.Second))
	stale := s.lastData.IsZero() || s.now().Sub(s.lastData) > timeout
	changed := stale != s.tel.Stale
	s.tel.Stale = stale
	if stale && s.cfg.Source == SourceHTTPPush {
		s.tel.Connected = false
	}
	s.mu.Unlock()
	s.evaluate()
	if changed {
		s.changed()
	}
}

func (s *Service) changed() {
	if s.hooks.OnChange != nil {
		s.hooks.OnChange(s.Telemetry())
	}
}

// evaluate applies the safety interlock rules.
func (s *Service) evaluate() {
	s.mu.Lock()
	cfg, t := s.cfg, s.tel
	s.mu.Unlock()
	if !cfg.Enabled || !cfg.InterlockEnabled {
		return
	}
	tx := s.hooks.TX != nil && s.hooks.TX()

	fault := t.State != nil && *t.State == StateFault
	crit := ""
	for _, k := range []string{FieldSWR, FieldTempC, FieldFwdW, FieldRefW, FieldVoltageV, FieldCurrentA} {
		if t.FieldStatus[k] == StatusCrit {
			v := fieldValue(&t, k)
			crit = fmt.Sprintf("%s %s above %g", k, fmtVal(v), deref(cfg.Fields[k].CritAbove))
			break
		}
	}
	if crit == "" {
		for _, cf := range t.CustomFields {
			if cf.Status == StatusCrit && cf.Value != nil {
				crit = fmt.Sprintf("%s %.*f%s above %g", cf.Label, cf.Precision, *cf.Value, cf.Unit, deref(cf.CritAbove))
				break
			}
		}
	}
	stale := cfg.FailSafeOnDisconnect && t.Stale && !s.lastDataZero()

	reason := ""
	switch {
	case fault:
		fr := "fault"
		if t.FaultReason != nil && *t.FaultReason != "" {
			fr = *t.FaultReason
		}
		reason = InterlockPrefix + " FAULT: " + fr
	case crit != "" && tx:
		reason = InterlockPrefix + " CRIT: " + crit
	case stale && tx:
		reason = InterlockPrefix + " telemetry lost"
	}

	s.mu.Lock()
	latched := s.latched
	s.mu.Unlock()
	if reason != "" && (!latched || tx) {
		s.hooks.Logf("amp interlock: %s", reason)
		if s.hooks.ForceDropTX != nil {
			s.hooks.ForceDropTX(reason)
		}
		s.mu.Lock()
		s.latched = true
		s.tel.Interlock = reason
		s.mu.Unlock()
		return
	}
	// Release our own interlock once the amplifier is healthy again.
	if latched && !fault && crit == "" && !stale {
		if s.hooks.InterlockReason == nil || strings.HasPrefix(s.hooks.InterlockReason(), InterlockPrefix) {
			if s.hooks.ClearInterlock != nil {
				s.hooks.ClearInterlock()
			}
		}
		s.mu.Lock()
		s.latched = false
		s.tel.Interlock = ""
		s.mu.Unlock()
		s.hooks.Logf("amp interlock released")
	}
}

func (s *Service) lastDataZero() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.lastData.IsZero() }

func fieldValue(t *Telemetry, k string) *float64 {
	switch k {
	case FieldSWR:
		return t.Swr
	case FieldTempC:
		return t.TempC
	case FieldFwdW:
		return t.FwdW
	case FieldRefW:
		return t.RefW
	case FieldVoltageV:
		return t.VoltageV
	case FieldCurrentA:
		return t.CurrentA
	}
	return nil
}

func fmtVal(v *float64) string {
	if v == nil {
		return "?"
	}
	return fmt.Sprintf("%.2f", *v)
}

func deref(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

// --- commands and band publishing -------------------------------------------------

// Command sends an operator command (operate, standby, reset_fault, custom
// or any configured name). For "custom", args {"payload": "..."} overrides
// the MQTT payload and the HTTP body.
func (s *Service) Command(name string, args json.RawMessage) error {
	s.mu.Lock()
	cfg, c := s.cfg, s.mqttC
	s.mu.Unlock()
	if !cfg.Enabled {
		return errors.New("amplifier integration disabled")
	}
	spec, ok := cfg.Commands[name]
	var a struct {
		Payload string `json:"payload"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &a)
	}
	if name == "custom" && a.Payload != "" {
		spec.MQTTPayload, spec.HTTPBody = a.Payload, a.Payload
		ok = ok || cfg.MQTT.CommandTopic != ""
	}
	if !ok {
		return fmt.Errorf("amplifier command %q not configured", name)
	}
	sent := false
	if spec.MQTTPayload != "" && cfg.MQTT.CommandTopic != "" {
		if c == nil || !c.IsConnectionOpen() {
			return errors.New("MQTT broker not connected")
		}
		tok := c.Publish(cfg.MQTT.CommandTopic, 1, false, spec.MQTTPayload)
		if !tok.WaitTimeout(2*time.Second) || tok.Error() != nil {
			return fmt.Errorf("MQTT publish: %v", tok.Error())
		}
		sent = true
	}
	if spec.HTTPURL != "" {
		resp, err := s.cmdClient.Post(spec.HTTPURL, "application/json", strings.NewReader(spec.HTTPBody))
		if err != nil {
			return fmt.Errorf("amplifier HTTP command: %w", err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			return fmt.Errorf("amplifier HTTP command: %s", resp.Status)
		}
		sent = true
	}
	if !sent {
		return fmt.Errorf("amplifier command %q has no MQTT payload or HTTP URL", name)
	}
	return nil
}

// BandChanged publishes the HL2 band to the amplifier (MQTT band topic).
func (s *Service) BandChanged(band string, hz float64) {
	s.mu.Lock()
	cfg, c := s.cfg, s.mqttC
	s.pendingBand, s.pendingHz = band, hz
	if !cfg.Enabled || cfg.MQTT.BandPublishTopic == "" || c == nil || !c.IsConnectionOpen() {
		s.mu.Unlock()
		return
	}
	mode := cfg.MQTT.BandPayload
	if (mode == "" || mode == "band") && band == s.lastBand {
		s.mu.Unlock()
		return
	}
	if mode == "hz" && hz == s.lastHz {
		s.mu.Unlock()
		return
	}
	s.lastBand, s.lastHz = band, hz
	s.mu.Unlock()
	var payload string
	switch mode {
	case "hz":
		payload = fmt.Sprintf("%.0f", hz)
	case "json":
		b, _ := json.Marshal(map[string]any{"band": band, "hz": hz})
		payload = string(b)
	default:
		payload = band
	}
	c.Publish(cfg.MQTT.BandPublishTopic, 1, cfg.MQTT.BandRetain, payload)
}

// --- HTTP ----------------------------------------------------------------------------

// PushHandler serves POST /api/amp/telemetry. With a push token configured
// the X-Amp-Token header is required (IoT devices need no cookie);
// otherwise authOK (the normal session check) decides.
func (s *Service) PushHandler(authOK func(*http.Request) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Config()
		if cfg.PushToken != "" {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Amp-Token")), []byte(cfg.PushToken)) != 1 {
				httpJSON(w, http.StatusUnauthorized, map[string]any{"error": "bad X-Amp-Token"})
				return
			}
		} else if authOK != nil && !authOK(r) {
			httpJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err == nil {
			err = s.Ingest(SourceHTTPPush, bytes.TrimSpace(body))
		}
		if err != nil {
			httpJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		httpJSON(w, http.StatusOK, s.Telemetry())
	})
}

// CommandHandler serves POST /api/amp/command {"cmd": "...", "args": {...}}.
func (s *Service) CommandHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cmd  string          `json:"cmd"`
			Args json.RawMessage `json:"args"`
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 16<<10))
		if err := json.Unmarshal(body, &req); err != nil || req.Cmd == "" {
			httpJSON(w, http.StatusBadRequest, map[string]any{"error": "expected {\"cmd\": ...}"})
			return
		}
		if err := s.Command(req.Cmd, req.Args); err != nil {
			httpJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		httpJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
}

func httpJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
