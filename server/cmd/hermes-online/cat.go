// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"encoding/json"

	"github.com/sugarfree90/HermesOnline/server/internal/cat"
	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

// stationCAT adapts the station to the CAT bridge.
type stationCAT struct{ st *station.Station }

func (a stationCAT) Snapshot() cat.Snapshot {
	s := a.st.State()
	return cat.Snapshot{
		VFOA: s.VFOA, VFOB: s.VFOB, Mode: s.Mode, Low: s.FilterLow, High: s.FilterHi,
		Split: s.Split, MOX: s.MOX, Tune: s.Tune, TxOwner: s.TxOwner, SdBm: a.st.Meters().SdBm,
		Drive: s.Drive, CWPitch: s.Rx.CWPitch,
	}
}
func (a stationCAT) SetFreq(vfo string, hz float64) error { return a.st.SetFreq(vfo, hz) }
func (a stationCAT) SetMode(m string) error               { return a.st.SetMode(m) }
func (a stationCAT) SetFilter(lo, hi float64) error       { return a.st.SetFilter(lo, hi) }
func (a stationCAT) SetSplit(on bool) error               { return a.st.SetSplit(on) }
func (a stationCAT) SetDrive(frac float64) error          { return a.st.SetDrive(frac, nil) }
func (a stationCAT) SetPTT(owner string, on bool) error   { return a.st.SetPTT(owner, on, false) }
func (a stationCAT) SetTune(owner string, on bool) error  { return a.st.TriggerTune(owner, on) }

// Hold keeps the radio awake while a CAT program is connected (cat.Holder).
func (a stationCAT) Hold() func() { return a.st.Hold() }

// tciConfigFrom reads the "tci" section of config.json.
func tciConfigFrom(raw json.RawMessage, logf func(string, ...any)) cat.TCIConfig {
	var c struct {
		TCI cat.TCIConfig `json:"tci"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			logf("config.json tci section: %v", err)
		}
	}
	return c.TCI
}

// catConfigFrom reads the "cat" section of config.json.
func catConfigFrom(raw json.RawMessage, logf func(string, ...any)) cat.Config {
	var c struct {
		CAT cat.Config `json:"cat"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			logf("config.json cat section: %v", err)
		}
	}
	return c.CAT
}
