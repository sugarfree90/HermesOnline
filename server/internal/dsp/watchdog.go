// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// WatchdogConfig sets the TX protection limits. Zero values take defaults.
type WatchdogConfig struct {
	HeartbeatTimeout      time.Duration // deadman (default 480 ms: with the 10 ms check the drop lands <= 500 ms)
	SWRLimit              float64       // default 2.5
	SWRHold               time.Duration // SWR must exceed the limit this long (default 500 ms)
	SWRProtectionDisabled bool          // disable high-SWR TX drop (false = enabled by default)
	SWRWindBack           bool          // automatically fold back TX drive when SWR > limit
	SWRTuneIgnoreW        float64       // ignore SWR trips during TUNE while FwdW <= this (0 = off, max 5 W)
	TempLimitC            float64       // HL2 PA temperature (default 55 °C)
	TOT                   time.Duration // TX timeout (default 180 s)
	TOTDisabled           bool          // no TX time limit (the deadman, SWR, temperature and interlock drops stay)
	TickInterval          time.Duration // Run() check period (default 10 ms)
}

func (c *WatchdogConfig) defaults() {
	if c.HeartbeatTimeout == 0 {
		c.HeartbeatTimeout = 480 * time.Millisecond
	}
	if c.SWRLimit == 0 {
		c.SWRLimit = 2.5
	}
	if c.SWRHold == 0 {
		c.SWRHold = 500 * time.Millisecond
	}
	if c.TempLimitC == 0 {
		c.TempLimitC = 55
	}
	if c.TOT == 0 {
		c.TOT = 180 * time.Second
	}
	if c.TickInterval == 0 {
		c.TickInterval = 10 * time.Millisecond
	}
}

// AlertKind classifies why TX was dropped.
type AlertKind string

const (
	AlertDeadman   AlertKind = "deadman"
	AlertSWR       AlertKind = "swr"
	AlertTemp      AlertKind = "temperature"
	AlertTOT       AlertKind = "timeout"
	AlertInterlock AlertKind = "interlock"
	AlertBandplan  AlertKind = "bandplan"
)

// Alert is emitted whenever the watchdog forces TX off.
type Alert struct {
	Time   time.Time
	Kind   AlertKind
	Reason string
}

// Watchdog unconditionally drops TX on a missing heartbeat, high SWR, PA
// over-temperature, TX timeout (unless turned off) or an external
// interlock. The drop
// callback must switch MOX/TUNE off and flush the TX IQ buffer; it is
// called without the watchdog lock held.
type Watchdog struct {
	cfg  WatchdogConfig
	now  func() time.Time
	drop func(Alert)

	mu        sync.Mutex
	tx        bool
	txStart   time.Time
	lastBeat  time.Time
	swr       float64
	swrSince  time.Time // when SWR first exceeded the limit (zero = below)
	tempC     float64
	interlock string // non-empty while an external interlock is active
	alerts    chan Alert
	lastAlert *Alert
	dropCount uint64
}

// NewWatchdog creates a watchdog. now may be nil (time.Now).
func NewWatchdog(cfg WatchdogConfig, now func() time.Time, drop func(Alert)) *Watchdog {
	cfg.defaults()
	if now == nil {
		now = time.Now
	}
	return &Watchdog{cfg: cfg, now: now, drop: drop, alerts: make(chan Alert, 16)}
}

// Config returns the effective limits.
func (w *Watchdog) Config() WatchdogConfig { w.mu.Lock(); defer w.mu.Unlock(); return w.cfg }

// UpdateConfig updates the watchdog thresholds live.
func (w *Watchdog) UpdateConfig(cfg WatchdogConfig) {
	cfg.defaults()
	w.mu.Lock()
	w.cfg = cfg
	w.mu.Unlock()
}

// Alerts delivers drop events (drop-oldest when nobody listens).
func (w *Watchdog) Alerts() <-chan Alert { return w.alerts }

// CanTransmit reports whether keying is currently permitted.
func (w *Watchdog) CanTransmit() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.interlock != "" {
		return fmt.Errorf("TX interlocked: %s", w.interlock)
	}
	if w.tempC > w.cfg.TempLimitC {
		return fmt.Errorf("PA temperature %.1f °C above %.1f °C", w.tempC, w.cfg.TempLimitC)
	}
	return nil
}

// SetTX tells the watchdog TX (MOX or TUNE) went on/off. Turning on counts
// as a heartbeat and starts the TOT timer.
func (w *Watchdog) SetTX(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if on {
		t := w.now()
		w.lastBeat = t
		if !w.tx {
			w.txStart = t
			w.swrSince = time.Time{}
		}
	}
	w.tx = on
}

// TX reports whether the watchdog believes TX is active.
func (w *Watchdog) TX() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.tx }

// FeedTxHeartbeat records a browser heartbeat (sent every ~150 ms).
func (w *Watchdog) FeedTxHeartbeat() { w.mu.Lock(); w.lastBeat = w.now(); w.mu.Unlock() }

// UpdateSWR feeds the averaged SWR (from HL2 telemetry or the amplifier).
func (w *Watchdog) UpdateSWR(swr float64) {
	w.mu.Lock()
	w.swr = swr
	if w.cfg.SWRProtectionDisabled {
		w.swrSince = time.Time{}
	} else if swr > w.cfg.SWRLimit {
		if w.swrSince.IsZero() {
			w.swrSince = w.now()
		}
	} else {
		w.swrSince = time.Time{}
	}
	w.mu.Unlock()
	w.Tick()
}

// UpdateTempC feeds the HL2 PA temperature.
func (w *Watchdog) UpdateTempC(t float64) {
	w.mu.Lock()
	w.tempC = t
	w.mu.Unlock()
	w.Tick()
}

// ForceDropTX latches an external interlock (amplifier fault, operator
// e-stop) and drops TX immediately. TX stays blocked until ClearInterlock.
func (w *Watchdog) ForceDropTX(reason string) {
	w.mu.Lock()
	if reason == "" {
		reason = "external interlock"
	}
	w.interlock = reason
	a := w.tripLocked(AlertInterlock, reason, true)
	w.mu.Unlock()
	w.fire(a)
}

// ForceDrop drops an active TX immediately with the given reason without
// latching an interlock (e.g. the transmitting operator disconnected).
func (w *Watchdog) ForceDrop(kind AlertKind, reason string) {
	w.mu.Lock()
	a := w.tripLocked(kind, reason, false)
	w.mu.Unlock()
	w.fire(a)
}

// ClearInterlock releases an external interlock.
func (w *Watchdog) ClearInterlock() { w.mu.Lock(); w.interlock = ""; w.mu.Unlock() }

// Interlock returns the active interlock reason ("" when none).
func (w *Watchdog) Interlock() string { w.mu.Lock(); defer w.mu.Unlock(); return w.interlock }

// LastAlert returns the most recent alert, if any.
func (w *Watchdog) LastAlert() (Alert, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastAlert == nil {
		return Alert{}, false
	}
	return *w.lastAlert, true
}

// Drops counts forced TX drops.
func (w *Watchdog) Drops() uint64 { w.mu.Lock(); defer w.mu.Unlock(); return w.dropCount }

// Tick evaluates every rule against the injected clock.
func (w *Watchdog) Tick() {
	w.mu.Lock()
	var a *Alert
	if w.tx {
		now := w.now()
		switch {
		case w.interlock != "":
			a = w.tripLocked(AlertInterlock, w.interlock, false)
		case now.Sub(w.lastBeat) > w.cfg.HeartbeatTimeout:
			a = w.tripLocked(AlertDeadman, fmt.Sprintf("no TX heartbeat for %d ms", now.Sub(w.lastBeat).Milliseconds()), false)
		case !w.swrSince.IsZero() && now.Sub(w.swrSince) >= w.cfg.SWRHold:
			a = w.tripLocked(AlertSWR, fmt.Sprintf("SWR %.2f above %.2f for %d ms", w.swr, w.cfg.SWRLimit, now.Sub(w.swrSince).Milliseconds()), false)
		case w.tempC > w.cfg.TempLimitC:
			a = w.tripLocked(AlertTemp, fmt.Sprintf("PA temperature %.1f °C above %.1f °C", w.tempC, w.cfg.TempLimitC), false)
		case !w.cfg.TOTDisabled && now.Sub(w.txStart) > w.cfg.TOT:
			a = w.tripLocked(AlertTOT, fmt.Sprintf("TX longer than %s", w.cfg.TOT), false)
		}
	}
	w.mu.Unlock()
	w.fire(a)
}

// tripLocked marks TX off and builds the alert. always=true reports even
// when TX was already off (interlock).
func (w *Watchdog) tripLocked(kind AlertKind, reason string, always bool) *Alert {
	if !w.tx && !always {
		return nil
	}
	w.tx = false
	w.swrSince = time.Time{}
	w.dropCount++
	a := &Alert{Time: w.now(), Kind: kind, Reason: reason}
	w.lastAlert = a
	return a
}

func (w *Watchdog) fire(a *Alert) {
	if a == nil {
		return
	}
	if w.drop != nil {
		w.drop(*a)
	}
	select {
	case w.alerts <- *a:
	default:
		select {
		case <-w.alerts:
		default:
		}
		select {
		case w.alerts <- *a:
		default:
		}
	}
}

// Run checks the rules every TickInterval until ctx ends.
func (w *Watchdog) Run(ctx context.Context) {
	t := time.NewTicker(w.cfg.TickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.Tick()
		}
	}
}
