// SPDX-License-Identifier: GPL-2.0-or-later

// Package power switches the radio's supply through an MQTT relay (a smart
// plug, a Tasmota / Shelly relay, a home automation topic): ON when somebody
// opens the station, OFF a while after the last one left. The station decides
// when (station/power.go); this package only publishes the payloads.
package power

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Config is config.json "power_switch".
type Config struct {
	Enabled    bool   `json:"enabled"`
	Broker     string `json:"broker"` // tcp://host:1883
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
	ClientID   string `json:"client_id,omitempty"`
	Topic      string `json:"topic"`
	PayloadOn  string `json:"payload_on"`
	PayloadOff string `json:"payload_off"`
	Retain     bool   `json:"retain,omitempty"`
	QoS        int    `json:"qos,omitempty"`
	// HoldOnS: the radio stays on this long after the last browser / CAT
	// client left (nil = DefaultHoldOn).
	HoldOnS *float64 `json:"hold_on_s,omitempty"`
	// MinOffS: once switched off, the radio stays off at least this long, so a
	// page opened right after does not flap the relay (nil = DefaultMinOff).
	MinOffS *float64 `json:"min_off_s,omitempty"`
}

// Defaults for the times.
const (
	DefaultHoldOn = 10 * time.Minute
	DefaultMinOff = time.Minute
	maxTime       = 7 * 24 * time.Hour
)

func dur(v *float64, def time.Duration) time.Duration {
	if v == nil {
		return def
	}
	d := time.Duration(*v * float64(time.Second))
	return max(0, min(d, maxTime))
}

// HoldOn is how long the radio stays on after the last client left.
func (c Config) HoldOn() time.Duration { return dur(c.HoldOnS, DefaultHoldOn) }

// MinOff is the shortest off time before the radio is switched on again.
func (c Config) MinOff() time.Duration { return dur(c.MinOffS, DefaultMinOff) }

// Usable reports whether the config can switch anything (enabled, a topic).
func (c Config) Usable() bool { return c.Enabled && strings.TrimSpace(c.Topic) != "" }

func (c Config) payload(on bool) string {
	if on {
		if c.PayloadOn == "" {
			return "ON"
		}
		return c.PayloadOn
	}
	if c.PayloadOff == "" {
		return "OFF"
	}
	return c.PayloadOff
}

// Status is shown in /api/health and Settings.
type Status struct {
	Enabled   bool   `json:"enabled"`
	Connected bool   `json:"connected"`
	Broker    string `json:"broker,omitempty"`
	Topic     string `json:"topic,omitempty"`
	On        *bool  `json:"on,omitempty"` // the last state asked for
	Sent      string `json:"sent,omitempty"`
	SentAtMs  int64  `json:"sent_at_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Switch publishes the wanted relay state: at once when connected, and again
// on every (re)connect, so the relay follows the station after a broker
// outage. Set never blocks.
type Switch struct {
	logf func(string, ...any)
	mu   sync.Mutex
	cfg  Config
	c    mqtt.Client
	want *bool
	st   Status
	gen  int
}

// New creates a switch that is off until Reconfigure enables it.
func New(logf func(string, ...any)) *Switch {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Switch{logf: logf}
}

// Reconfigure (re)connects with cfg; a disabled config disconnects.
func (s *Switch) Reconfigure(cfg Config) {
	s.mu.Lock()
	if sameConn(cfg, s.cfg) && (s.c != nil) == cfg.Usable() { // only the times changed
		s.cfg = cfg
		s.mu.Unlock()
		return
	}
	old, oldCfg, wasOff := s.c, s.cfg, s.want != nil && !*s.want && s.st.Connected
	if !cfg.Usable() {
		s.want = nil
	}
	s.c = nil
	s.cfg = cfg
	s.gen++
	gen := s.gen
	s.st = Status{Enabled: cfg.Usable(), Broker: brokerOf(cfg), Topic: cfg.Topic, On: s.want}
	s.mu.Unlock()
	if old != nil {
		go func() {
			if wasOff && !cfg.Usable() { // switched off by us: never leave the radio off for good
				old.Publish(oldCfg.Topic, byte(max(0, min(oldCfg.QoS, 2))), oldCfg.Retain, oldCfg.payload(true)).WaitTimeout(3 * time.Second)
				s.logf("power: switch disabled, radio switched back ON")
			}
			old.Disconnect(250)
		}()
	}
	if !cfg.Usable() {
		return
	}
	broker := brokerOf(cfg)
	id := cfg.ClientID
	if id == "" {
		host, _ := os.Hostname()
		id = fmt.Sprintf("hermes-online-power-%s-%d", host, os.Getpid())
	}
	opts := mqtt.NewClientOptions().AddBroker(broker).SetClientID(id).
		SetAutoReconnect(true).SetConnectRetry(true).SetConnectRetryInterval(2 * time.Second).
		SetMaxReconnectInterval(10 * time.Second).SetKeepAlive(15 * time.Second).SetCleanSession(true)
	if cfg.Username != "" {
		opts.SetUsername(cfg.Username).SetPassword(cfg.Password)
	}
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		s.mu.Lock()
		if s.gen != gen {
			s.mu.Unlock()
			return
		}
		s.st.Connected, s.st.Error = true, ""
		want := s.want
		s.mu.Unlock()
		s.logf("power: MQTT connected to %s (topic %s)", broker, cfg.Topic)
		if want != nil {
			s.publish(gen, *want)
		}
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		s.mu.Lock()
		if s.gen == gen {
			s.st.Connected, s.st.Error = false, err.Error()
		}
		s.mu.Unlock()
		s.logf("power: MQTT connection lost: %v", err)
	})
	c := mqtt.NewClient(opts)
	s.mu.Lock()
	if s.gen == gen {
		s.c = c
	}
	s.mu.Unlock()
	c.Connect() // non-blocking with ConnectRetry
}

func sameConn(a, b Config) bool {
	a.HoldOnS, b.HoldOnS, a.MinOffS, b.MinOffS = nil, nil, nil, nil
	return a == b
}

func brokerOf(cfg Config) string {
	if cfg.Broker == "" {
		return "tcp://127.0.0.1:1883"
	}
	return cfg.Broker
}

// Set asks for the relay on or off (published now if connected, otherwise on
// connect). Never blocks.
func (s *Switch) Set(on bool) {
	s.mu.Lock()
	s.want = &on
	s.st.On = &on
	gen, connected := s.gen, s.c != nil && s.st.Connected
	s.mu.Unlock()
	if connected {
		go s.publish(gen, on)
	}
}

func (s *Switch) publish(gen int, on bool) {
	s.mu.Lock()
	c, cfg := s.c, s.cfg
	if c == nil || s.gen != gen {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	p := cfg.payload(on)
	qos := byte(max(0, min(cfg.QoS, 2)))
	t := c.Publish(cfg.Topic, qos, cfg.Retain, p)
	ok := t.WaitTimeout(5 * time.Second)
	var err error
	if ok {
		err = t.Error()
	} else {
		err = fmt.Errorf("no answer from the broker")
	}
	s.mu.Lock()
	if s.gen == gen {
		if err != nil {
			s.st.Error = err.Error()
		} else {
			s.st.Sent, s.st.SentAtMs, s.st.Error = p, time.Now().UnixMilli(), ""
		}
	}
	s.mu.Unlock()
	if err != nil {
		s.logf("power: publishing %q to %s: %v", p, cfg.Topic, err)
	} else {
		s.logf("power: radio %s (%q to %s)", map[bool]string{true: "ON", false: "OFF"}[on], p, cfg.Topic)
	}
}

// Status is a snapshot for /api/health.
func (s *Switch) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	if st.On != nil {
		v := *st.On
		st.On = &v
	}
	return st
}

// Close disconnects.
func (s *Switch) Close() {
	s.mu.Lock()
	c := s.c
	s.c = nil
	s.gen++
	s.mu.Unlock()
	if c != nil {
		c.Disconnect(250)
	}
}
