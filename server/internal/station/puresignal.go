// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// numRx is the HL2 receiver count for a state: 4 with PureSignal armed
// (DDC2 = PA feedback, DDC3 = TX DAC), 2 with RX2, else 1.
func numRx(st State) int {
	switch {
	case st.PS.Enabled:
		return 4
	case st.Rx2On:
		return 2
	}
	return 1
}

// setTxNCOs tunes the TX NCO and the PureSignal DDCs (2 and 3) together, so
// feedback and reference always sit on the transmit frequency.
func (s *Station) setTxNCOs(st State) {
	if s.client == nil {
		return
	}
	tx := uint32(math.Round(txHz(st) + cwOffset(st)))
	s.client.SetTxFreq(tx)
	s.client.SetRxFreq(2, tx)
	s.client.SetRxFreq(3, tx)
}

// SetPS merges a partial PureSignal settings object ({"Enabled", "Auto",
// "HWPeak", "TxDelayNs", "MoxDelayS", "TxLNADb"}). Arming or disarming
// switches the radio between 4 and 1/2 receivers (one stream restart), so
// it is refused while transmitting. Arming never keys the transmitter:
// calibration only runs during an operator's own transmission.
func (s *Station) SetPS(patch json.RawMessage) error {
	if s.client == nil || s.engine == nil {
		return errors.New("station not running")
	}
	var st State
	var wasOn bool
	err := s.mutate(func(x *State) error {
		ps := x.PS
		if err := json.Unmarshal(patch, &ps); err != nil {
			return fmt.Errorf("set_ps: %w", err)
		}
		var extra struct {
			TxLNADb *int
		}
		_ = json.Unmarshal(patch, &extra)
		if x.MOX && ps.Enabled != x.PS.Enabled {
			return errors.New("set_ps: unkey first (the radio stream restarts)")
		}
		if extra.TxLNADb != nil {
			x.PSTxLNADb = min(max(*extra.TxLNADb, hl2.MinLNAGainDB), hl2.MaxLNAGainDB)
		}
		wasOn = x.PS.Enabled
		x.PS = ps.Clamped()
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	if !st.PS.Enabled {
		s.engine.UpdatePS(func(p *dsp.PSSettings) { *p = st.PS }) // park calcc first
	}
	s.client.SetPureSignal(st.PS.Enabled, st.PSTxLNADb)
	if st.PS.Enabled != wasOn {
		s.setTxNCOs(st)
		if err := s.client.SetNumRx(numRx(st)); err != nil {
			return err
		}
		s.cfg.Logf("PureSignal %s (hw peak %.3f, TX PGA %d dB)", map[bool]string{true: "armed", false: "off"}[st.PS.Enabled], st.PS.HWPeak, st.PSTxLNADb)
	}
	if st.PS.Enabled {
		s.engine.UpdatePS(func(p *dsp.PSSettings) { *p = st.PS })
	}
	return nil
}

// PSCalibrate requests one calibration at the next transmission.
func (s *Station) PSCalibrate() error {
	if s.engine == nil || !s.State().PS.Enabled {
		return errors.New("ps_cal: PureSignal is off")
	}
	s.engine.PSCalibrate()
	return nil
}

// PSReset drops the current correction and restarts calibration.
func (s *Station) PSReset() error {
	if s.engine == nil || !s.State().PS.Enabled {
		return errors.New("ps_reset: PureSignal is off")
	}
	s.engine.PSReset()
	return nil
}
