// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// Station state persistence: the operating position (VFOs, mode and
// passbands, DSP and TX audio settings, notches, RIT / XIT, band stacks,
// panadapter window) goes to Config.StatePath a moment after it changes and
// is read back by New, so a restart resumes where the operator left off.
// Transmit state is never restored: the station always starts receiving.

// stateSaveEvery is how often a changed state is written (coalesces tuning).
const stateSaveEvery = 2 * time.Second

type savedState struct {
	Version        int                         `json:"version"`
	VFOA           float64                     `json:"vfo_a"`
	VFOB           float64                     `json:"vfo_b"`
	Split          bool                        `json:"split"`
	CenterHz       float64                     `json:"center_hz"`
	CTUN           bool                        `json:"ctun"`
	LNADb          int                         `json:"lna_db"`
	Drive          float64                     `json:"drive"`
	PA             bool                        `json:"pa"`
	Rx             dsp.RxSettings              `json:"rx"`
	Tx             dsp.TxSettings              `json:"tx"`
	MasterAFDb     float64                     `json:"master_af_db"`
	MasterMute     bool                        `json:"master_mute"`
	Notches        []dsp.Notch                 `json:"notches"`
	Spectrum       dsp.SpectrumView            `json:"spectrum"`
	Rx2            dsp.RxSettings              `json:"rx2"`
	RITOn          bool                        `json:"rit_on"`
	RITHz          float64                     `json:"rit_hz"`
	XITOn          bool                        `json:"xit_on"`
	XITHz          float64                     `json:"xit_hz"`
	BandStack      map[string]BandStack        `json:"band_stack"`
	TxFilterVoice  TxFilter                    `json:"tx_filter_voice"`
	TxFilterDigi   TxFilter                    `json:"tx_filter_digi"`
	Memories       [MemorySlots]BandStackEntry `json:"memories"`
	IOBoardATUAuto bool                        `json:"ioboard_atu_auto,omitempty"`
}

// savedKeys are the State JSON fields that savedState keeps: a patch that
// touches one of them makes the state worth writing.
var savedKeys = map[string]bool{
	"vfo_a": true, "vfo_b": true, "split": true, "center_hz": true, "ctun": true, "mode": true,
	"filter_low": true, "filter_high": true, "lna_db": true, "drive": true, "pa": true, "rx": true,
	"tx": true, "master_af_db": true, "master_mute": true, "notches": true, "spectrum": true, "rx2": true, "rit_on": true, "rit_hz": true,
	"xit_on": true, "xit_hz": true, "band_stack": true, "tx_filter_voice": true, "tx_filter_digi": true, "memories": true,
}

func snapshot(st State) savedState {
	rx, tx, rx2 := st.Rx, st.Tx, st.Rx2
	rx.CTUNShiftHz, rx2.CTUNShiftHz = 0, 0
	tx.Tune, tx.TwoTone = false, false
	return savedState{
		Version: 1, VFOA: st.VFOA, VFOB: st.VFOB, Split: st.Split, CenterHz: st.CenterHz, CTUN: st.CTUN,
		LNADb: st.LNADb, Drive: st.Drive, PA: st.PA, Rx: rx, Tx: tx,
		MasterAFDb: st.MasterAFDb, MasterMute: st.MasterMute, Notches: st.Notches, Spectrum: st.Spectrum,
		Rx2: rx2, RITOn: st.RITOn, RITHz: st.RITHz, XITOn: st.XITOn, XITHz: st.XITHz,
		BandStack: st.BandStack, TxFilterVoice: st.TxFilterVoice, TxFilterDigi: st.TxFilterDigi,
		Memories: st.Memories, IOBoardATUAuto: st.IOBoard.ATUAuto,
	}
}

// loadState resumes the saved operating position (called by New).
func (s *Station) loadState() {
	b, err := os.ReadFile(s.cfg.StatePath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.cfg.Logf("state: %v", err)
		}
		return
	}
	v := snapshot(s.st) // defaults for anything the file lacks
	v.BandStack = cloneStacks(v.BandStack)
	if err := json.Unmarshal(b, &v); err != nil {
		s.cfg.Logf("state: %s unreadable (%v); starting from defaults", s.cfg.StatePath, err)
		return
	}
	s.st = s.restore(s.st, v)
	s.cfg.Logf("state: resumed %.6f MHz %s from %s", s.st.VFOA/1e6, s.st.Mode, s.cfg.StatePath)
}

func okHz(hz float64) bool { return hz >= 10_000 && hz <= 60_000_000 }

func okMode(m dsp.Mode) bool { _, err := dsp.ParseMode(m.String()); return err == nil }

func okRxFilter(low, high float64) bool {
	return high > low && math.Abs(low) <= 24000 && math.Abs(high) <= 24000
}

// okOut is a valid speaker routing ("" follows Pan).
func okOut(o string) bool { return o == "" || o == "L" || o == "R" || o == "LR" }

// restore applies a saved state onto the defaults, keeping only sane values.
func (s *Station) restore(st State, v savedState) State {
	if okHz(v.VFOA) {
		st.VFOA = v.VFOA
	}
	if okHz(v.VFOB) {
		st.VFOB = v.VFOB
	}
	st.Split, st.CTUN = v.Split, v.CTUN
	if v.LNADb >= -12 && v.LNADb <= 48 {
		st.LNADb = v.LNADb
	}
	if v.Drive >= 0 && v.Drive <= 1 {
		st.Drive = min(v.Drive, s.cfg.MaxDrive)
	}
	if s.cfg.HL2.PAEnabled == nil { // the HL2 settings in config.json win
		st.PA = v.PA
	}

	if okMode(v.Rx.Mode) {
		rx := v.Rx
		rx.CTUNShiftHz = 0
		if !okOut(rx.Out) {
			rx.Out = ""
		}
		if !okRxFilter(rx.FilterLow, rx.FilterHigh) {
			rx.FilterLow, rx.FilterHigh = dsp.DefaultFilter(rx.Mode, rx.CWPitch)
		}
		st.Rx = rx
	}
	st.Mode = st.Rx.Mode.String()
	st.FilterLow, st.FilterHi = st.Rx.FilterLow, st.Rx.FilterHigh

	if validTxFilter(v.TxFilterVoice.Low, v.TxFilterVoice.High) == nil {
		st.TxFilterVoice = v.TxFilterVoice
	}
	if validTxFilter(v.TxFilterDigi.Low, v.TxFilterDigi.High) == nil {
		st.TxFilterDigi = v.TxFilterDigi
	}
	tx := v.Tx
	tx.Tune, tx.TwoTone = false, false
	tx.Mode = st.Rx.Mode
	tx.CompressorDb = math.Max(0, math.Min(20, tx.CompressorDb))
	if validTxFilter(tx.FilterLow, tx.FilterHigh) != nil {
		f := st.TxFilterVoice
		if tx.Mode.Digital() {
			f = st.TxFilterDigi
		}
		tx.FilterLow, tx.FilterHigh = f.Low, f.High
	}
	st.Tx = tx
	if !math.IsNaN(v.MasterAFDb) {
		st.MasterAFDb = min(max(v.MasterAFDb, -40), 20)
	}
	st.MasterMute = v.MasterMute

	st.Notches = []dsp.Notch{}
	for _, n := range v.Notches {
		if okHz(n.FreqHz) && n.WidthHz > 0 && n.WidthHz <= 10_000 {
			st.Notches = append(st.Notches, n)
		}
	}
	st.Spectrum = s.cfg.Engine.ClampView(v.Spectrum)
	if okMode(v.Rx2.Mode) {
		rx2 := v.Rx2
		rx2.CTUNShiftHz = 0
		if !okOut(rx2.Out) {
			rx2.Out = ""
		}
		if !okRxFilter(rx2.FilterLow, rx2.FilterHigh) {
			rx2.FilterLow, rx2.FilterHigh = dsp.DefaultFilter(rx2.Mode, rx2.CWPitch)
		}
		st.Rx2, st.Rx2Mode = rx2, rx2.Mode.String()
	}

	off := func(hz float64) float64 {
		if math.IsNaN(hz) {
			return 0
		}
		return math.Max(-ritMaxHz, math.Min(ritMaxHz, math.Round(hz)))
	}
	st.RITOn, st.RITHz, st.XITOn, st.XITHz = v.RITOn, off(v.RITHz), v.XITOn, off(v.XITHz)

	stacks := defaultBandStacks()
	for band, def := range stacks {
		saved, ok := v.BandStack[band]
		if !ok || len(saved.Entries) == 0 || len(saved.Entries) > 8 {
			continue
		}
		good := true
		for _, e := range saved.Entries {
			_, err := dsp.ParseMode(e.Mode)
			customFilter := e.High != 0 || e.Low != 0
			if err != nil || !okHz(e.Hz) || (customFilter && !okRxFilter(e.Low, e.High)) {
				good = false
				break
			}
		}
		if good {
			saved.Cur = min(max(saved.Cur, 0), len(saved.Entries)-1)
			stacks[band] = BandStack{Cur: saved.Cur, Entries: append([]BandStackEntry(nil), saved.Entries...)}
		} else {
			stacks[band] = def
		}
	}
	st.BandStack = stacks
	for i, m := range v.Memories {
		if okMemory(m) {
			st.Memories[i] = m
		}
	}

	st.CenterHz = st.VFOA
	if st.CTUN && okHz(v.CenterHz) && math.Abs(rxHz(st)-v.CenterHz) <= s.ctunHalf() {
		st.CenterHz = v.CenterHz
	}
	st.Band = BandFor(st.VFOA)
	st.IOBoard.ATUAuto = v.IOBoardATUAuto
	return st
}

// saveLoop writes the state file shortly after it changes.
func (s *Station) saveLoop() {
	t := time.NewTicker(stateSaveEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.saveState()
		}
	}
}

// saveState writes the state file if anything worth keeping changed.
func (s *Station) saveState() {
	s.mu.Lock()
	if !s.stateDirty || s.cfg.StatePath == "" {
		s.mu.Unlock()
		return
	}
	s.stateDirty = false
	snap := snapshot(s.st) // maps and slices in State are replaced, never changed in place
	s.mu.Unlock()
	b, err := json.MarshalIndent(snap, "", "  ")
	if err == nil {
		err = writeFileAtomic(s.cfg.StatePath, b)
	}
	if err != nil {
		s.mu.Lock()
		s.stateDirty = true // try again on the next tick
		report := err.Error() != s.saveErr
		s.saveErr = err.Error()
		s.mu.Unlock()
		if report {
			s.cfg.Logf("state: saving %s: %v", s.cfg.StatePath, err)
		}
		return
	}
	s.mu.Lock()
	s.saveErr = ""
	s.mu.Unlock()
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
