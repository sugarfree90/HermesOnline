// SPDX-License-Identifier: GPL-2.0-or-later

package station

// Radio power switch (config.json "power_switch", internal/power). The relay
// is switched ON when the station starts and whenever a browser or CAT client
// connects, and OFF once nobody has been connected (and the transmitter has
// been idle) for holdOn. After switching off it stays off at least minOff, so
// a page opened right after does not flap the relay: the client waits and
// sees when the radio comes on. While the supply is off the HL2 stream sleeps
// (sleep.go); switched on, the client keeps starting the stream until the
// radio has booted. The operator may also switch it off by hand
// (SetRadioPower): it then stays off, clients or not, until switched on.

import (
	"errors"
	"time"
)

// PowerSwitch turns the radio's supply on or off. Set must not block.
type PowerSwitch interface{ Set(on bool) }

// ErrRadioOff refuses keying while the power switch has the radio off.
var ErrRadioOff = errors.New("the radio is switched off: switch it on first")

// powerCtl is the power switch state, guarded by Station.mu.
type powerCtl struct {
	sw        PowerSwitch
	holdOn    time.Duration
	minOff    time.Duration
	on        bool
	manualOff bool      // switched off by an operator: stays off until switched on
	offAt     time.Time // when it was switched off
	onAt      time.Time // a client waits: the supply comes on then (zero = nobody waits)
}

// Radio power states in RadioInfo.Power.
const (
	PowerOn      = "on"
	PowerOff     = "off"
	PowerWaiting = "waiting" // a client waits for the minimum off time
)

// SetPowerSwitch enables (sw != nil) or disables the power switch. Enabling
// switches the radio on; holdOn / minOff may change at any time.
func (s *Station) SetPowerSwitch(sw PowerSwitch, holdOn, minOff time.Duration) {
	s.mu.Lock()
	p := &s.power
	switch {
	case sw == nil:
		s.power = powerCtl{}
	case p.sw == nil:
		s.power = powerCtl{sw: sw, holdOn: holdOn, minOff: minOff, on: true}
		sw.Set(true)
		s.cfg.Logf("station: radio power switch on; off %v after the last client left, then off at least %v", holdOn, minOff)
	default:
		if p.holdOn != holdOn || p.minOff != minOff {
			s.cfg.Logf("station: radio power switch: off %v after the last client left, then off at least %v", holdOn, minOff)
		}
		p.sw, p.holdOn, p.minOff = sw, holdOn, minOff
	}
	ch := s.updateSleepLocked(time.Now())
	s.mu.Unlock()
	s.afterSleepChange(ch)
}

// SetRadioPower is the operator's switch in the web UI. Off switches the
// supply off at once and keeps it off, also while clients are connected,
// until it is switched on here again (a server restart switches it on, as at
// every start). On hands the supply back to the clients: on at once, or after
// the minimum off time. by names the operator for the log. Switching off is
// refused while the station transmits.
func (s *Station) SetRadioPower(on bool, by string) error {
	s.mu.Lock()
	p := &s.power
	if p.sw == nil {
		s.mu.Unlock()
		return errors.New("no radio power switch is configured")
	}
	if !on && (s.st.MOX || s.st.CWX.Active || s.atu.active) {
		s.mu.Unlock()
		return errors.New("the station is transmitting: unkey before switching the radio off")
	}
	wasOff := p.manualOff
	p.manualOff = !on
	ch := s.updateSleepLocked(time.Now())
	ch.by = by
	var wait time.Duration
	if on && !p.onAt.IsZero() {
		wait = time.Until(p.onAt)
	}
	s.mu.Unlock()
	if wait > 0 && wasOff {
		s.cfg.Logf("station: radio switched on by %s: it comes on in %v (minimum off time)", by, wait.Round(time.Second))
	}
	s.afterSleepChange(ch)
	return nil
}

// updatePowerLocked switches the supply as the clients require (s.mu held).
func (s *Station) updatePowerLocked(now time.Time, busy bool, idle time.Duration, ch *sleepChange) {
	p := &s.power
	if p.sw == nil {
		s.setPowerInfoLocked("", 0, false)
		return
	}
	switch {
	case p.manualOff:
		if p.on {
			p.on, p.offAt = false, now
			p.sw.Set(false)
			ch.powerOff = true
		}
		p.onAt = time.Time{}
	case busy && !p.on:
		if at := p.offAt.Add(p.minOff); now.Before(at) {
			p.onAt = at
			break
		}
		ch.waited = !p.onAt.IsZero()
		p.on, p.onAt = true, time.Time{}
		p.sw.Set(true)
		ch.powerOn = true
	case !busy && p.on && idle >= p.holdOn && s.started():
		p.on, p.offAt = false, now
		p.sw.Set(false)
		ch.powerOff, ch.idle = true, idle
	case !busy:
		p.onAt = time.Time{} // whoever waited has left
	}
	switch {
	case p.on:
		s.setPowerInfoLocked(PowerOn, 0, false)
	case !p.onAt.IsZero():
		s.setPowerInfoLocked(PowerWaiting, p.onAt.UnixMilli(), false)
	default:
		s.setPowerInfoLocked(PowerOff, 0, p.manualOff)
	}
}

// setPowerInfoLocked publishes the power state with the `radio` patch.
func (s *Station) setPowerInfoLocked(state string, onAtMs int64, manual bool) {
	r := &s.st.Radio
	if r.Power == state && r.PowerOnAtMs == onAtMs && r.PowerManual == manual {
		return
	}
	r.Power, r.PowerOnAtMs, r.PowerManual = state, onAtMs, manual
	s.publishRadioLocked()
}

// started reports whether the station is up (never switched off while it waits
// for the radio to answer).
func (s *Station) started() bool {
	select {
	case <-s.ready:
		return true
	default:
		return false
	}
}

// powered reports whether the radio's supply is on (always without a switch).
func (s *Station) poweredLocked() bool { return s.power.sw == nil || s.power.on }
