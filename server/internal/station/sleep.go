// SPDX-License-Identifier: GPL-2.0-or-later

package station

// Sleep mode. With nobody connected for a while (no browser control socket,
// no CAT client) and the transmitter idle, the station stops the HL2 stream:
// the radio sends nothing, the server sends nothing back (EP2 is paced by
// EP6) and the DSP idles. The first client to connect wakes it again and the
// stream is back within a fraction of a second. The controls stay in the HL2
// client and go out with the restart, so the radio wakes up where it was.

import (
	"sync"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// DefaultSleepAfter is the idle time before the radio sleeps when config.json
// sets no hl2.sleep_after_s.
const DefaultSleepAfter = 10 * time.Minute

// sleepCheckEvery is how often the idle time is looked at.
const sleepCheckEvery = 250 * time.Millisecond

// sleepAfterFrom reads hl2.sleep_after_s: nil = DefaultSleepAfter, 0 or less
// = never sleep.
func sleepAfterFrom(h hl2.HardwareConfig) time.Duration {
	switch {
	case h.SleepAfterS == nil:
		return DefaultSleepAfter
	case *h.SleepAfterS <= 0:
		return 0
	}
	return time.Duration(*h.SleepAfterS * float64(time.Second))
}

// Hold keeps the radio awake while a client is connected (a browser control
// socket, a CAT connection) and wakes it at once when it sleeps. Call release
// when the client leaves: the idle time counts from the last release.
func (s *Station) Hold() (release func()) {
	s.mu.Lock()
	s.holds++
	ch := s.updateSleepLocked(time.Now())
	s.mu.Unlock()
	s.afterSleepChange(ch)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.holds--
			s.lastBusy = time.Now()
			s.mu.Unlock()
		})
	}
}

// Asleep reports whether sleep mode has stopped the radio stream.
func (s *Station) Asleep() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.asleep }

// SleepAfter is the idle time before the radio sleeps (0 = never).
func (s *Station) SleepAfter() time.Duration { s.mu.Lock(); defer s.mu.Unlock(); return s.sleepAfter }

func (s *Station) setSleepAfter(d time.Duration) {
	s.mu.Lock()
	old := s.sleepAfter
	s.sleepAfter = d
	ch := s.updateSleepLocked(time.Now())
	s.mu.Unlock()
	if d != old {
		s.logSleepAfter()
	}
	s.afterSleepChange(ch)
}

func (s *Station) logSleepAfter() {
	if d := s.SleepAfter(); d > 0 {
		s.cfg.Logf("station: the radio sleeps after %v without a browser or CAT client (hl2.sleep_after_s)", d)
	} else {
		s.cfg.Logf("station: sleep mode off (hl2.sleep_after_s = 0), the HL2 streams all the time")
	}
}

func (s *Station) sleepLoop() {
	select { // the idle time counts from when the station is up
	case <-s.ctx.Done():
		return
	case <-s.ready:
	}
	s.mu.Lock()
	s.lastBusy = time.Now() // waiting for the radio (or a slow start) is not idle time
	s.mu.Unlock()
	t := time.NewTicker(sleepCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		ch := s.updateSleepLocked(time.Now())
		s.mu.Unlock()
		s.afterSleepChange(ch)
	}
}

// sleepChange is what updateSleepLocked did.
type sleepChange struct {
	went, woke        bool
	powerOn, powerOff bool          // the power switch was turned (power.go)
	idle              time.Duration // how long nobody was connected (went, powerOff)
	by                string        // the operator who switched the radio by hand
	waited            bool          // powerOn after a client waited out the minimum off time
}

// updateSleepLocked puts the radio to sleep or wakes it as the clients and the
// transmitter require. Called with s.mu held: the client calls only set flags.
func (s *Station) updateSleepLocked(now time.Time) sleepChange {
	busy := s.holds > 0 || s.st.MOX || s.st.CWX.Active || s.atu.active
	if busy || s.lastBusy.IsZero() {
		s.lastBusy = now
	}
	idle := now.Sub(s.lastBusy)
	var ch sleepChange
	s.updatePowerLocked(now, busy, idle, &ch)
	if s.client == nil {
		return ch
	}
	// the stream sleeps while the supply is off, or after sleepAfter idle
	wantSleep := !s.poweredLocked() || (!busy && s.sleepAfter > 0 && idle >= s.sleepAfter)
	switch {
	case s.asleep && !wantSleep:
		s.asleep = false
		s.client.Wake()
		ch.woke = true
	case !s.asleep && wantSleep:
		s.asleep = true
		s.client.Sleep()
		ch.went, ch.idle = true, idle
	}
	return ch
}

func (s *Station) afterSleepChange(ch sleepChange) {
	switch {
	case ch.powerOff && ch.by != "":
		s.cfg.Logf("station: radio power switched OFF by %s (stays off until switched on)", ch.by)
	case ch.powerOn && ch.by != "":
		s.cfg.Logf("station: radio power switched ON by %s, waiting for the HL2 to boot", ch.by)
	case ch.powerOff:
		s.cfg.Logf("station: no browser or CAT client for %v: radio power switched OFF", ch.idle.Round(time.Second))
	case ch.powerOn && ch.waited:
		s.cfg.Logf("station: minimum off time over: radio power switched ON, waiting for the HL2 to boot")
	case ch.powerOn:
		s.cfg.Logf("station: a client connected: radio power switched ON, waiting for the HL2 to boot")
	}
	switch {
	case ch.went && ch.powerOff:
		s.cfg.Logf("station: HL2 stream stopped while the radio is off")
	case ch.went:
		idle := ch.idle.Round(time.Second)
		if ch.idle < time.Minute {
			idle = ch.idle.Round(100 * time.Millisecond)
		}
		s.cfg.Logf("station: no browser or CAT client for %v: radio asleep, HL2 stream stopped until a client connects", idle)
	case ch.woke:
		s.cfg.Logf("station: waking the radio")
		if s.engine != nil {
			s.engine.ResetSpectrum() // the first frames carry nothing from before the sleep
		}
	}
}
