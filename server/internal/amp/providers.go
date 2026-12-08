// SPDX-License-Identifier: GPL-2.0-or-later

package amp

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

func (s *Service) setConn(ok bool, err error) {
	s.mu.Lock()
	s.tel.Connected = ok
	if err != nil {
		s.tel.Error = err.Error()
	} else {
		s.tel.Error = ""
	}
	s.mu.Unlock()
	s.changed()
}

// startMQTT connects to the broker (auto-reconnect) and subscribes to the
// telemetry topic when MQTT is the telemetry source.
func (s *Service) startMQTT(ctx context.Context, cfg Config) {
	m := cfg.MQTT
	broker := m.Broker
	if broker == "" {
		broker = "tcp://127.0.0.1:1883"
	}
	id := m.ClientID
	if id == "" {
		host, _ := os.Hostname()
		id = fmt.Sprintf("hermes-online-%s-%d", host, os.Getpid())
	}
	opts := mqtt.NewClientOptions().AddBroker(broker).SetClientID(id).
		SetAutoReconnect(true).SetConnectRetry(true).SetConnectRetryInterval(2 * time.Second).
		SetMaxReconnectInterval(10 * time.Second).SetKeepAlive(15 * time.Second).SetOrderMatters(false).
		SetCleanSession(true)
	if m.Username != "" {
		opts.SetUsername(m.Username).SetPassword(m.Password)
	}
	telemetry := cfg.Source == SourceMQTT && m.TelemetryTopic != ""
	opts.SetOnConnectHandler(func(c mqtt.Client) {
		s.hooks.Logf("amp: MQTT connected to %s", broker)
		if telemetry {
			c.Subscribe(m.TelemetryTopic, 0, func(_ mqtt.Client, msg mqtt.Message) {
				if err := s.Ingest(SourceMQTT, msg.Payload()); err != nil {
					s.hooks.Logf("amp: MQTT %s: %v", msg.Topic(), err)
				}
			})
		}
		if cfg.Source == SourceMQTT {
			s.setConn(true, nil)
		}
		s.mu.Lock()
		pb, phz := s.pendingBand, s.pendingHz
		s.mu.Unlock()
		if pb != "" {
			s.BandChanged(pb, phz)
		}
	})
	opts.SetConnectionLostHandler(func(_ mqtt.Client, err error) {
		s.hooks.Logf("amp: MQTT connection lost: %v", err)
		if cfg.Source == SourceMQTT {
			s.setConn(false, err)
		}
	})
	c := mqtt.NewClient(opts)
	s.mu.Lock()
	s.mqttC = c
	s.mu.Unlock()
	c.Connect() // non-blocking with ConnectRetry; reconnects in the background
}

// pollLoop GETs the poll URL periodically.
func (s *Service) pollLoop(ctx context.Context, p PollConfig) {
	interval := time.Duration(p.IntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = time.Second
	}
	timeout := time.Duration(p.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = time.Second
	}
	client := &http.Client{Timeout: timeout}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if p.URL != "" {
			s.pollOnce(ctx, client, p.URL)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) pollOnce(ctx context.Context, c *http.Client, url string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		s.setConn(false, err)
		return
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			s.setConn(false, err)
		}
		return
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK {
		s.setConn(false, fmt.Errorf("poll %s: %s %v", url, resp.Status, err))
		return
	}
	if err := s.Ingest(SourceHTTPPoll, body); err != nil {
		s.setConn(false, err)
	}
}
