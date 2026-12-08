// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

func TestMorseElements(t *testing.T) {
	els, err := MorseElements("paris", 20)
	if err != nil {
		t.Fatal(err)
	}
	dit := 2880 // 1.2 s / 20 WPM at 48 kHz
	total, downs := 0, 0
	for _, e := range els {
		total += e.N
		if e.Down {
			downs++
		}
	}
	// PARIS = 50 dits including the trailing 7-dit word space, not sent
	if total != 43*dit || downs != 14 {
		t.Fatalf("PARIS: %d samples (%d dits), %d elements", total, total/dit, downs)
	}
	if e, _ := MorseElements("E E", 20); len(e) != 3 || e[1].N != 7*dit {
		t.Fatalf("word space %+v", e)
	}
	if e, _ := MorseElements("<AR>", 20); len(e) != 9 { // .-.-. : 5 elements + 4 gaps
		t.Fatalf("prosign %+v", e)
	}
	for _, bad := range []string{"", "   ", "#", "<AR"} {
		if _, err := MorseElements(bad, 20); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := MorseElements("E", 4); err == nil {
		t.Error("4 WPM accepted")
	}
}

// Simulator only (no RF): a CWX message keys the simulated FPGA with exact
// PARIS timing on the dial + pitch, then unkeys by itself; the deadman and
// PTT-off drop a message at once.
func TestCWXSim(t *testing.T) {
	s := startSim(t)
	sim := s.Simulator()
	_ = s.SetFreq("a", 7_030_000)
	if err := s.SendCW("op", "TEST", 20); err == nil {
		t.Fatal("CWX accepted in USB")
	}
	if err := s.SetMode("CWU"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetDrive(0.3, nil); err != nil {
		t.Fatal(err)
	}
	beat := func(stop <-chan struct{}) {
		for {
			select {
			case <-stop:
				return
			case <-time.After(150 * time.Millisecond):
				s.TxHeartbeat("op")
			}
		}
	}
	stop := make(chan struct{})
	go beat(stop)
	e0 := len(sim.CWXEdges())
	if err := s.SendCW("op", "PARIS", 20); err != nil {
		t.Fatal(err)
	}
	st := s.State()
	if !st.MOX || !st.CWX.Active || st.TxOwner != "op" || st.Tune {
		t.Fatalf("state %+v", st.CWX)
	}
	if s.MicAllowed("op") {
		t.Error("microphone allowed during CWX")
	}
	if err := s.SetPTT("op", true, false); err == nil {
		t.Error("MOX accepted during CWX")
	}
	if err := s.SetMode("USB"); err == nil {
		t.Error("mode change accepted during CWX")
	}
	if err := s.SendCW("other", "X", 20); err != ErrTxOwned {
		t.Errorf("second operator: %v", err)
	}
	if f := s.client.Controls().TxFreqHz; f != 7_030_600 {
		t.Errorf("TX NCO %d, want dial + 600 Hz pitch", f)
	}
	deadline := time.Now().Add(6 * time.Second)
	for s.State().MOX && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if s.State().MOX {
		t.Fatal("CWX did not unkey after the message")
	}
	e := sim.CWXEdges()[e0:]
	if len(e) != 28 {
		t.Fatalf("%d key edges, want 28 (14 elements)", len(e))
	}
	if d := e[len(e)-1].At - e[0].At; d != 43*2880 {
		t.Errorf("PARIS took %d samples, want %d", d, 43*2880)
	}
	if f := s.client.Controls().TxFreqHz; f != 7_030_000 || s.client.Controls().CWX {
		t.Errorf("after CWX: TX NCO %d, latch %v", f, s.client.Controls().CWX)
	}

	// PTT off mid-message
	if err := s.SendCW("op", "CQ CQ CQ DE TEST TEST K", 20); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	_ = s.SetPTT("op", false, false)
	if st := s.State(); st.MOX || st.CWX.Active || s.client.CWXPending() != 0 {
		t.Fatalf("after PTT off: mox %v cwx %v pending %d", st.MOX, st.CWX.Active, s.client.CWXPending())
	}
	waitState(t, s, "carrier off", time.Second, func(State) bool { return !sim.CWXTransmitting() })

	// deadman: the browser stops sending heartbeats
	if err := s.SendCW("op", "CQ CQ CQ DE TEST TEST K", 20); err != nil {
		t.Fatal(err)
	}
	close(stop)
	t0 := time.Now()
	waitState(t, s, "deadman drop", 2*time.Second, func(st State) bool { return !st.MOX })
	if d := time.Since(t0); d > 700*time.Millisecond {
		t.Errorf("deadman took %v", d)
	}
	n := len(sim.CWXEdges())
	time.Sleep(300 * time.Millisecond)
	if sim.CWXTransmitting() || len(sim.CWXEdges()) != n {
		t.Fatal("simulated FPGA still keyed after the deadman drop")
	}
	if a := s.State().LastAlert; a == nil || a.Kind != "deadman" {
		t.Errorf("last alert %+v", a)
	}
	_ = hl2.CWXRate
}
