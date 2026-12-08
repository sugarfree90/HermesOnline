// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// Band stacking, RIT / XIT, TX passband memory and state persistence. The
// keyed parts run against the built-in simulator only: no RF anywhere.

func TestBandStacking(t *testing.T) {
	s := startSim(t) // 7.100 MHz USB (40 m)
	want := func(label string, hz float64, mode string) {
		t.Helper()
		st := s.State()
		if st.VFOA != hz || st.Mode != mode || st.CenterHz != hz {
			t.Fatalf("%s: %.0f %s (NCO %.0f), want %.0f %s", label, st.VFOA, st.Mode, st.CenterHz, hz, mode)
		}
	}
	if err := s.SetBand("20m"); err != nil {
		t.Fatal(err)
	}
	want("20m first", 14_200_000, "USB")
	_ = s.SetFreq("a", 14_210_500)
	_ = s.SetFilter(200, 2400)
	_ = s.SetBand("20m") // again: next register, the tuned spot is kept
	want("20m CW", 14_025_000, "CWU")
	_ = s.SetBand("20m")
	want("20m digital", 14_074_000, "DIGU")
	_ = s.SetBand("20m")
	want("20m back to phone", 14_210_500, "USB")
	if st := s.State(); st.FilterLow != 200 || st.FilterHi != 2400 {
		t.Fatalf("register lost its passband: %.0f..%.0f", st.FilterLow, st.FilterHi)
	}
	_ = s.SetBand("40m") // the 7.100 USB we started from was stored on the way out
	want("40m stored", 7_100_000, "USB")
	if bs := s.State().BandStack["20m"]; bs.Cur != 2 || bs.Entries[2].Hz != 14_210_500 {
		t.Fatalf("20m registers %+v", bs)
	}
	if err := s.SetBand("2m"); err == nil {
		t.Fatal("unknown band accepted")
	}

	// no band change under power
	if err := s.SetPTT("op", true, true); err != nil {
		t.Fatal(err)
	}
	s.TxHeartbeat("op")
	if err := s.SetBand("20m"); err == nil || !strings.Contains(err.Error(), "unkey") {
		t.Fatalf("band change while transmitting: %v", err)
	}
	_ = s.SetPTT("op", false, false)
	want("still 40m", 7_100_000, "USB")
}

func TestRITAndXIT(t *testing.T) {
	s := New(Config{Sim: true, InitialHz: 7_190_000, Bandplan: BandplanConfig{Region: 1, BlockTxOutside: true}, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.SetMode("USB")

	// RIT moves only the receiver: 7.0995 MHz with RIT -500 Hz hears the
	// simulator's carrier as the same 1 kHz note as 7.099 MHz does
	_ = s.SetFreq("a", 7_099_500)
	on, off := true, false
	rit := -500.0
	if err := s.SetRIT(&on, &rit); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.Rx.CTUNShiftHz != -500 || s.client.Controls().TxFreqHz != 7_099_500 {
		t.Fatalf("RIT: demod shift %.0f, TX NCO %d", st.Rx.CTUNShiftHz, s.client.Controls().TxFreqHz)
	}
	a := listen(t, s, 600*time.Millisecond)
	if p := 10 * math.Log10(2*tonePower(a, 1000)/meanSq(a)); p < -3 {
		t.Errorf("RIT: no 1 kHz note (%.1f dB)", p)
	}

	// XIT moves only the transmitter (and the PureSignal DDCs with it)
	xit := 300.0
	if err := s.SetXIT(&on, &xit); err != nil {
		t.Fatal(err)
	}
	if k := s.client.Controls(); k.TxFreqHz != 7_099_800 || k.RxFreqHz[2] != 7_099_800 || s.State().Rx.CTUNShiftHz != -500 {
		t.Fatalf("XIT: TX NCO %d, DDC2 %d", k.TxFreqHz, k.RxFreqHz[2])
	}
	_ = s.SetFreq("b", 7_120_000)
	_ = s.SetSplit(true)
	if f := s.client.Controls().TxFreqHz; f != 7_120_300 {
		t.Fatalf("split + XIT: TX NCO %d", f)
	}
	_ = s.SetSplit(false)
	_ = s.SetRIT(&off, nil)
	if st := s.State(); st.Rx.CTUNShiftHz != 0 || st.RITHz != -500 {
		t.Fatalf("RIT off: shift %.0f, offset kept %.0f", st.Rx.CTUNShiftHz, st.RITHz)
	}
	big := 12_000.0
	if err := s.SetRIT(nil, &big); err == nil {
		t.Fatal("RIT beyond 9999 Hz accepted")
	}

	// the bandplan lock checks the XIT frequency: 7.1997 + 500 Hz is out of 40 m
	_ = s.SetFreq("a", 7_199_700)
	xit = 500
	_ = s.SetXIT(&on, &xit)
	if err := s.SetPTT("op", true, true); err == nil || !strings.Contains(err.Error(), "outside IARU") {
		t.Fatalf("XIT out of band keyed: %v", err)
	}
	xit = -500
	_ = s.SetXIT(nil, &xit)
	if err := s.SetPTT("op", true, true); err != nil {
		t.Fatalf("XIT back in band: %v", err)
	}
	s.TxHeartbeat("op")
	xit = 900 // moving XIT out of the band while keyed drops TX
	_ = s.SetXIT(nil, &xit)
	deadline := time.Now().Add(time.Second)
	for s.State().MOX && time.Now().Before(deadline) {
		s.TxHeartbeat("op") // the deadman is fed: only the bandplan may drop TX
		time.Sleep(10 * time.Millisecond)
	}
	if s.State().MOX {
		t.Fatal("TX stayed on after XIT left the band")
	}
}

func TestTxFilterPerModeFamily(t *testing.T) {
	s := New(Config{Sim: true}) // no radio needed: state only
	txf := func(label string, lo, hi float64) {
		t.Helper()
		if st := s.State(); st.Tx.FilterLow != lo || st.Tx.FilterHigh != hi {
			t.Fatalf("%s: TX %.0f..%.0f, want %.0f..%.0f", label, st.Tx.FilterLow, st.Tx.FilterHigh, lo, hi)
		}
	}
	_ = s.SetMode("USB")
	txf("USB default", 150, 2850)
	if err := s.SetTxFilter(100, 2900); err != nil {
		t.Fatal(err)
	}
	_ = s.SetMode("DIGU")
	txf("digital default", 100, 3100)
	_ = s.SetTxFilter(50, 3500)
	_ = s.SetMode("LSB")
	txf("phone remembered", 100, 2900)
	_ = s.SetMode("CWU")
	txf("CW keeps the last", 100, 2900)
	_ = s.SetMode("DIGL")
	txf("digital remembered", 50, 3500)
	for _, bad := range [][2]float64{{-5, 2000}, {100, 6000}, {1000, 1200}, {math.NaN(), 2000}} {
		if err := s.SetTxFilter(bad[0], bad[1]); err == nil {
			t.Errorf("TX filter %v accepted", bad)
		}
	}
	// set_tx_audio carrying a passband goes through the same checks and memory
	_ = s.SetMode("LSB")
	if err := s.SetTxAudio(json.RawMessage(`{"FilterLow":300,"FilterHigh":2700}`)); err != nil {
		t.Fatal(err)
	}
	_ = s.SetMode("USB")
	txf("via set_tx_audio", 300, 2700)
	if err := s.SetTxAudio(json.RawMessage(`{"FilterLow":0,"FilterHigh":100}`)); err == nil {
		t.Fatal("narrow TX filter accepted via set_tx_audio")
	}
	if err := s.SetTxAudio(json.RawMessage(`{"Mode":7}`)); err != nil || s.State().Tx.Mode != dsp.ModeUSB {
		t.Fatalf("set_tx_audio changed the mode: %v %v", err, s.State().Tx.Mode)
	}
}

func TestStateResumes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := New(Config{Sim: true, StatePath: path, Logf: t.Logf})
	on := true
	rit, xit := 150.0, -60.0
	pa := true
	_ = s.SetFreq("a", 14_074_000)
	_ = s.SetMode("DIGU")
	_ = s.SetFilter(200, 2900)
	_ = s.SetLNA(10)
	_ = s.SetDrive(0.3, &pa)
	_ = s.SetNotches([]dsp.Notch{{FreqHz: 14_075_000, WidthHz: 100, Active: true}})
	_ = s.SetRIT(&on, &rit)
	_ = s.SetXIT(&on, &xit)
	_ = s.SetTxFilter(80, 3200)
	_ = s.SetBand("40m") // stores 20 m digital in its register
	_ = s.SetFreq("a", 7_155_000)
	_ = s.SetSpectrumView(dsp.SpectrumView{Zoom: 4, PanHz: 1000})
	// a transmission in progress must not come back
	_ = s.mutate(func(x *State) error { x.MOX, x.Tune, x.Tx.Tune, x.TxOwner = true, true, true, "op"; return nil })
	s.saveState()
	if s.stateDirty {
		t.Fatal("still dirty after saving")
	}

	r := New(Config{Sim: true, StatePath: path, Logf: t.Logf}).State()
	if r.VFOA != 7_155_000 || r.Mode != "LSB" || r.Band != "40m" || r.LNADb != 10 || r.Drive != 0.3 || !r.PA {
		t.Fatalf("resumed %.0f %s %s LNA %d drive %.2f PA %v", r.VFOA, r.Mode, r.Band, r.LNADb, r.Drive, r.PA)
	}
	if !r.RITOn || r.RITHz != 150 || !r.XITOn || r.XITHz != -60 || len(r.Notches) != 1 || r.Spectrum.Zoom != 4 {
		t.Fatalf("resumed RIT %v %.0f XIT %v %.0f notches %d zoom %.0f", r.RITOn, r.RITHz, r.XITOn, r.XITHz, len(r.Notches), r.Spectrum.Zoom)
	}
	if r.MOX || r.Tune || r.Tx.Tune || r.TxOwner != "" {
		t.Fatal("transmit state resumed")
	}
	if e := r.BandStack["20m"].Entries[2]; e.Hz != 14_074_000 || e.Mode != "DIGU" || e.Low != 200 || e.High != 2900 {
		t.Fatalf("20m register %+v", e)
	}
	if r.TxFilterDigi != (TxFilter{80, 3200}) {
		t.Fatalf("digital TX filter %+v", r.TxFilterDigi)
	}

	// the drive cap of config.json still applies to a resumed drive
	if d := New(Config{Sim: true, StatePath: path, MaxDrive: 0.2}).State().Drive; d != 0.2 {
		t.Fatalf("drive %.2f over the cap", d)
	}

	// insane values fall back to the defaults, a broken file is ignored
	_ = os.WriteFile(path, []byte(`{"vfo_a": 1e9, "lna_db": 100, "rx": {"Mode": 77}, "rit_hz": 50000, "band_stack": {"40m": {"cur": 9, "entries": [{"hz": 5, "mode": "XX"}]}}}`), 0o644)
	d := New(Config{Sim: true, StatePath: path, InitialHz: 7_150_000, Logf: t.Logf}).State()
	if d.VFOA != 7_150_000 || d.LNADb != 20 || d.Mode != "USB" || d.RITHz != ritMaxHz || d.BandStack["40m"].Entries[2].Hz != 7_150_000 {
		t.Fatalf("bad file: %.0f LNA %d %s RIT %.0f 40m %+v", d.VFOA, d.LNADb, d.Mode, d.RITHz, d.BandStack["40m"])
	}
	_ = os.WriteFile(path, []byte(`{not json`), 0o644)
	if v := New(Config{Sim: true, StatePath: path, InitialHz: 7_150_000, Logf: t.Logf}).State().VFOA; v != 7_150_000 {
		t.Fatalf("broken file: VFO %.0f", v)
	}
}

func TestStateSavedOnClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := New(Config{Sim: true, StatePath: path, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = s.SetFreq("a", 14_200_000)
	s.Close()
	if v := New(Config{Sim: true, StatePath: path}).State().VFOA; v != 14_200_000 {
		t.Fatalf("after Close: VFO %.0f", v)
	}
	// the resumed station starts on the saved frequency (NCO and TX NCO)
	r := New(Config{Sim: true, StatePath: path, Logf: t.Logf})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if k := r.client.Controls(); k.RxFreqHz[0] != 14_200_000 || k.TxFreqHz != 14_200_000 {
		t.Fatalf("resumed NCOs RX %d TX %d", k.RxFreqHz[0], k.TxFreqHz)
	}
}

// Quick memories: save VFO A with its mode and passband, recall it, keep it
// across a restart; empty, unknown or keyed recalls are refused.
func TestQuickMemories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := New(Config{Sim: true, StatePath: path, InitialHz: 7_150_000, Logf: t.Logf})
	if err := s.RecallMemory(0); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty memory recalled: %v", err)
	}
	_ = s.SetMode("LSB")
	_ = s.SetFilter(-2700, -300)
	if err := s.SaveMemory(0); err != nil {
		t.Fatal(err)
	}
	_ = s.SetFreq("a", 14_200_000)
	_ = s.SetMode("USB")
	if err := s.SaveMemory(2); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMemory(3); err == nil {
		t.Fatal("memory 4 accepted")
	}
	if err := s.RecallMemory(0); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if st.VFOA != 7_150_000 || st.Mode != "LSB" || st.FilterLow != -2700 || st.FilterHi != -300 || st.Band != "40m" {
		t.Fatalf("recalled %.0f %s %.0f..%.0f %s", st.VFOA, st.Mode, st.FilterLow, st.FilterHi, st.Band)
	}
	s.saveState()
	r := New(Config{Sim: true, StatePath: path, Logf: t.Logf}).State()
	if r.Memories[0].Hz != 7_150_000 || r.Memories[0].Mode != "LSB" || r.Memories[1].Hz != 0 || r.Memories[2].Hz != 14_200_000 {
		t.Fatalf("memories after a restart: %+v", r.Memories)
	}
	_ = os.WriteFile(path, []byte(`{"memories": [{"hz": 5, "mode": "LSB"}, {"hz": 7100000, "mode": "XX"}, {"hz": 3700000, "mode": "LSB"}]}`), 0o644)
	if m := New(Config{Sim: true, StatePath: path, Logf: t.Logf}).State().Memories; m[0].Hz != 0 || m[1].Hz != 0 || m[2].Hz != 3_700_000 {
		t.Fatalf("insane memories restored: %+v", m)
	}

	k := startSim(t) // no recall under power
	_ = k.SaveMemory(1)
	if err := k.SetPTT("op", true, true); err != nil {
		t.Fatal(err)
	}
	k.TxHeartbeat("op")
	if err := k.RecallMemory(1); err == nil || !strings.Contains(err.Error(), "unkey") {
		t.Fatalf("recall while transmitting: %v", err)
	}
	_ = k.SetPTT("op", false, false)
}
