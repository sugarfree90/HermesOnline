// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

func waitState(t *testing.T, s *Station, what string, d time.Duration, ok func(State) bool) State {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		st := s.State()
		if ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s: %+v", what, st.IOBoard)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Simulator only (no RF): IO board detection, band data / antenna sync and
// the ATU handshake (the simulated tuner asks for RF, the station keys TUNE
// for the operator into the simulator and unkeys when the tuner is done).
func TestIOBoardSim(t *testing.T) {
	s := New(Config{Sim: true, SimIOBoard: true, IOBoardControl: true, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	st := waitState(t, s, "IO board detected", 5*time.Second, func(st State) bool { return st.IOBoard.Present })
	if st.IOBoard.FW != "1.3" || !st.IOBoard.Control {
		t.Fatalf("IO board %+v", st.IOBoard)
	}
	sim := s.Simulator()
	_ = s.SetMode("USB")
	_ = s.SetFreq("a", 14_200_000)
	freqInPico := func() int64 {
		var f int64
		for r := byte(0); r < 5; r++ {
			f = f<<8 | int64(sim.PicoReg(r))
		}
		return f
	}
	waitState(t, s, "band data synced", 4*time.Second, func(State) bool { return freqInPico() == 14_200_000 && sim.PicoReg(32) == 1 })
	if err := s.SetIOBoardAntennas(2, 1); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, "antennas synced", 3*time.Second, func(State) bool { return sim.PicoReg(31) == 0x12 })

	// ATU cycle
	if err := s.IOBoardTune("op-atu", true); err != nil {
		t.Fatal(err)
	}
	keyed := false
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st = s.State()
		if st.MOX {
			keyed = true
			if st.TxOwner != "op-atu" || !st.Tune {
				t.Fatalf("ATU keyed wrongly: owner %q tune %v", st.TxOwner, st.Tune)
			}
		}
		s.TxHeartbeat("op-atu") // the operator's browser
		if st.IOBoard.ATU == "done" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !keyed || st.IOBoard.ATU != "done" || st.MOX {
		t.Fatalf("ATU cycle: keyed %v, state %q, mox %v", keyed, st.IOBoard.ATU, st.MOX)
	}
	// cancel path: start, cancel before RF
	if err := s.IOBoardTune("op-atu", true); err != nil {
		t.Fatal(err)
	}
	_ = s.IOBoardTune("op-atu", false)
	if st := s.State(); st.IOBoard.ATU != "cancelled" || st.MOX || sim.PicoReg(7) != 0 {
		t.Fatalf("cancel: %q mox %v reg7 %#x", st.IOBoard.ATU, st.MOX, sim.PicoReg(7))
	}
	if s.client.Stats().I2CTimeouts != 0 {
		t.Errorf("I2C timeouts: %d", s.client.Stats().I2CTimeouts)
	}

	// ATU Auto cooperates directly with TriggerTune (the TUNE button): starts
	// ATU cycle on TUNE press and auto-unkeys when the tuner finishes.
	s.SetIOBoardATUAuto(true)
	if !s.State().IOBoard.ATUAuto {
		t.Fatal("ATUAuto did not turn on")
	}
	if err := s.TriggerTune("op-tune-btn", true); err != nil {
		t.Fatal(err)
	}
	autoKeyed := false
	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st = s.State()
		if st.MOX {
			autoKeyed = true
		}
		s.TxHeartbeat("op-tune-btn")
		if st.IOBoard.ATU == "done" {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if !autoKeyed || st.IOBoard.ATU != "done" || st.MOX {
		t.Fatalf("ATUAuto + TriggerTune failed: keyed=%v atu=%q mox=%v", autoKeyed, st.IOBoard.ATU, st.MOX)
	}
}

// Without config ioboard.control nothing is written to the board.
func TestIOBoardReadOnlyByDefault(t *testing.T) {
	s := New(Config{Sim: true, SimIOBoard: true, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	waitState(t, s, "IO board detected", 5*time.Second, func(st State) bool { return st.IOBoard.Present })
	time.Sleep(1500 * time.Millisecond)
	sim := s.Simulator()
	for r := byte(0); r < 5; r++ {
		if sim.PicoReg(r) != 0 {
			t.Fatalf("frequency written without control (reg %d = %d)", r, sim.PicoReg(r))
		}
	}
	if err := s.SetIOBoardAntennas(1, 1); err == nil {
		t.Error("antenna change accepted without control")
	}
	if err := s.IOBoardTune("op", true); err == nil {
		t.Error("ATU tune accepted without control")
	}
	// Enabling IO board control live starts writing to the board and populating registers.
	waitState(t, s, "IO registers populated", 4*time.Second, func(st State) bool {
		return len(st.IOBoard.Registers) == 36
	})
	s.SetIOBoardControl(true)
	_ = s.SetMode("USB")
	_ = s.SetFreq("a", 7_100_000)
	waitState(t, s, "live control synced reg0..4", 4*time.Second, func(st State) bool {
		if len(st.IOBoard.Registers) != 36 {
			return false
		}
		var f int64
		for i := 0; i < 5; i++ {
			f = f<<8 | int64(st.IOBoard.Registers[i])
		}
		return st.IOBoard.Control && f == 7_100_000
	})
	s.SetIOBoardControl(false)
	if st := s.State(); st.IOBoard.Control {
		t.Error("Control still true after SetIOBoardControl(false)")
	}
}

// Simulator only: the EP4 bandscope shows the simulated carriers at 7.100
// and 14.200 MHz (-53 dBm) at their frequency and level.
func TestWidebandFrames(t *testing.T) {
	s := startSim(t)
	ev, unsub := s.Subscribe()
	defer unsub()
	if err := s.SetWideband(true); err != nil {
		t.Fatal(err)
	}
	var f WidebandFrame
	deadline := time.After(5 * time.Second)
	for got := 0; got < 3; {
		select {
		case e := <-ev:
			if e.Type == EventWideband {
				f = e.Data.(WidebandFrame)
				got++
			}
		case <-deadline:
			t.Fatalf("only %d wideband frames", got)
		}
	}
	dbm := func(i int) float64 {
		return float64(f.MinDbm) + float64(f.Bins[i])*float64(f.MaxDbm-f.MinDbm)/255
	}
	level := func(hz float64) float64 {
		c := int(math.Round(hz / f.BinHz))
		m := -999.0
		for k := c - 2; k <= c+2; k++ {
			m = math.Max(m, dbm(k))
		}
		return m
	}
	l7, l14 := level(7.1e6), level(14.2e6)
	all := make([]float64, len(f.Bins))
	for i := range all {
		all[i] = dbm(i)
	}
	sort.Float64s(all)
	floor := all[len(all)/2]
	t.Logf("%d bins of %.1f kHz: 7.1 MHz %.1f dBm, 14.2 MHz %.1f dBm, floor %.1f dBm", len(f.Bins), f.BinHz/1e3, l7, l14, floor)
	if math.Abs(l7+53) > 4 || math.Abs(l14+53) > 4 {
		t.Errorf("carrier levels %.1f / %.1f dBm, want -53", l7, l14)
	}
	if floor > -100 {
		t.Errorf("noise floor %.1f dBm", floor)
	}
	if err := s.SetWideband(false); err != nil {
		t.Fatal(err)
	}
}

func TestIOBoardRFInputAndTxBlock(t *testing.T) {
	s := New(Config{Sim: true, SimIOBoard: true, IOBoardControl: true, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	waitState(t, s, "IO board detected", 5*time.Second, func(st State) bool { return st.IOBoard.Present })

	// Configure port 1 (ANT 2) as TX-blocked RX-only antenna + 40m/20m per-band matrix.
	h := s.State().HL2.HardwareConfig
	h.BlockTxAnts = []int{1}
	h.AntBands = map[string]hl2.BandAntennas{
		"40m": {RxAnt: 1, TxAnt: 0, RFInput: 2},
		"20m": {RxAnt: 0, TxAnt: 0, RFInput: 0},
	}
	s.ApplyHL2Config(h, 0)
	if st := s.State(); st.IOBoard.RxAnt != 1 || st.IOBoard.TxAnt != 0 || st.IOBoard.RFInput != 2 {
		t.Fatalf("per-band antennas not applied: %+v", st.IOBoard)
	}
	if err := s.SetIOBoardAntennas(0, 1); err == nil {
		t.Fatal("TX antenna change to blocked port accepted")
	}
	if err := s.SetIOBoardRFInput(2); err != nil {
		t.Fatal(err)
	}
	sim := s.Simulator()
	waitState(t, s, "rf_input synced", 4*time.Second, func(State) bool { return sim.PicoReg(11) == 2 })

	// Band change via SetFreq switches antennas to 20m settings.
	if err := s.SetFreq("a", 14_200_000); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); st.IOBoard.RxAnt != 0 || st.IOBoard.TxAnt != 0 || st.IOBoard.RFInput != 0 {
		t.Fatalf("band switch did not update antennas: %+v", st.IOBoard)
	}

	// Master AF Gain clamps and updates state cleanly.
	db := 12.0
	m := true
	if err := s.SetMasterAF(&db, &m); err != nil {
		t.Fatal(err)
	}
	if st := s.State(); st.MasterAFDb != 12 || !st.MasterMute {
		t.Fatalf("master AF state = %.1f mute %v", st.MasterAFDb, st.MasterMute)
	}
}
