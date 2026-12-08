// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

func TestTXSequencerDelays(t *testing.T) {
	s := startSim(t)
	_ = s.SetDrive(0.4, nil)
	s.ApplyHL2Config(hl2.HardwareConfig{RFDelayMs: 140, KeyUpDelayMs: 140}, dsp.DefaultSimCalOffsetDb)

	done := make(chan error, 1)
	go func() {
		done <- s.SetPTT("op-seq", true, true)
	}()

	// During RFDelayMs: hardware PTT/MOX is already keyed, TX RF IQ stays 0.
	time.Sleep(45 * time.Millisecond)
	s.TxHeartbeat("op-seq")
	sim := s.Simulator().State()
	if !sim.Controls.MOX {
		t.Fatalf("expected HL2 hardware MOX true during RFDelay, got false")
	}
	if s.Engine().MOX() {
		t.Fatalf("expected DSP engine MOX false during RFDelay")
	}

	if err := <-done; err != nil {
		t.Fatalf("SetPTT key failed: %v", err)
	}
	s.TxHeartbeat("op-seq")
	if !s.Engine().MOX() {
		t.Fatalf("expected DSP engine MOX true after RFDelay")
	}

	// Normal unkey: DSP RF envelope stops immediately while hardware MOX holds for KeyUpDelayMs.
	unkeyDone := make(chan struct{})
	go func() {
		_ = s.SetPTT("op-seq", false, false)
		close(unkeyDone)
	}()
	time.Sleep(35 * time.Millisecond)
	if s.Engine().MOX() {
		t.Fatalf("expected DSP engine MOX false immediately on unkey")
	}
	if !s.Simulator().State().Controls.MOX {
		t.Fatalf("expected HL2 hardware MOX still keyed during KeyUpDelayMs")
	}
	<-unkeyDone
	if s.client.Controls().MOX {
		t.Fatalf("expected HL2 client MOX false immediately after KeyUpDelayMs")
	}
	waitSimMOX := func(want bool, maxWait time.Duration) bool {
		dl := time.Now().Add(maxWait)
		for time.Now().Before(dl) {
			if s.Simulator().State().Controls.MOX == want {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return s.Simulator().State().Controls.MOX == want
	}
	if !waitSimMOX(false, 80*time.Millisecond) {
		t.Fatalf("expected HL2 simulator MOX false after KeyUpDelayMs")
	}

	// Emergency watchdog drop bypasses KeyUpDelayMs and unkeys hardware immediately.
	s.ApplyHL2Config(hl2.HardwareConfig{RFDelayMs: 0, KeyUpDelayMs: 250}, dsp.DefaultSimCalOffsetDb)
	if err := s.SetPTT("op-seq", true, true); err != nil {
		t.Fatal(err)
	}
	_ = waitSimMOX(true, 80*time.Millisecond)
	startDrop := time.Now()
	s.ForceDropTX("emergency test")
	if s.client.Controls().MOX {
		t.Fatalf("client MOX stayed true synchronously after ForceDropTX")
	}
	if !waitSimMOX(false, 80*time.Millisecond) || time.Since(startDrop) > 120*time.Millisecond {
		t.Fatalf("emergency drop waited for KeyUpDelayMs (%v) or simulator MOX stayed true", time.Since(startDrop))
	}
	s.ClearInterlock()

	// Unkeying during RFDelayMs cancels cleanly without driving DSP TX.
	s.ApplyHL2Config(hl2.HardwareConfig{RFDelayMs: 220, KeyUpDelayMs: 0}, dsp.DefaultSimCalOffsetDb)
	keyCh := make(chan error, 1)
	go func() {
		keyCh <- s.SetPTT("op-seq", true, true)
	}()
	time.Sleep(35 * time.Millisecond)
	_ = s.SetPTT("op-seq", false, false)
	<-keyCh
	if s.Engine().MOX() || s.client.Controls().MOX || !waitSimMOX(false, 80*time.Millisecond) {
		t.Fatalf("expected aborted sequence to stay off: engine=%v client=%v sim=%v", s.Engine().MOX(), s.client.Controls().MOX, s.Simulator().State().Controls.MOX)
	}
}

func TestSWRFoldbackAndOpenAntenna(t *testing.T) {
	s := startSim(t)
	s.ApplySafetyConfig(dsp.WatchdogConfig{
		SWRLimit:       2.0,
		SWRWindBack:    true,
		SWRTuneIgnoreW: 2.0,
	}, 1.0)
	_ = s.SetDrive(0.8, nil)

	// 1) Low-power TUNE ignores high SWR below SWRTuneIgnoreW.
	if err := s.SetPTT("op-swr", true, true); err != nil {
		t.Fatal(err)
	}
	s.checkTXSWR(Meters{MOX: true, FwdW: 1.2, RevW: 0.4, SWR: 3.7})
	if !s.State().MOX || s.Meters().SWRFoldback {
		t.Fatalf("low-power TUNE triggered foldback/drop unexpectedly")
	}
	_ = s.SetPTT("op-swr", false, false)

	// 2) Normal TX above SWRLimit with SWRWindBack activates foldback without dropping TX.
	if err := s.SetPTT("op-swr", true, false); err != nil {
		t.Fatal(err)
	}
	s.checkTXSWR(Meters{MOX: true, FwdW: 3.0, RevW: 0.6, SWR: 2.6})
	s.mu.Lock()
	foldedDrive := s.swrFoldbackDrive
	s.mu.Unlock()
	if !s.State().MOX || !s.Meters().SWRFoldback || foldedDrive >= 0.8 || foldedDrive <= 0 {
		t.Fatalf("foldback unexpected state: mox=%v badge=%v foldedDrive=%.3f", s.State().MOX, s.Meters().SWRFoldback, foldedDrive)
	}
	// Unkey clears foldback flag and restores user Drive (0.8).
	_ = s.SetPTT("op-swr", false, false)
	if s.Meters().SWRFoldback || s.State().Drive != 0.8 {
		t.Fatalf("unkey did not restore clean state: badge=%v drive=%.2f", s.Meters().SWRFoldback, s.State().Drive)
	}

	// 3) Open antenna (FWD >= 2W, almost 100% reflected, SWR >= 8) drops TX immediately.
	if err := s.SetPTT("op-swr", true, false); err != nil {
		t.Fatal(err)
	}
	s.checkTXSWR(Meters{MOX: true, FwdW: 3.0, RevW: 2.9, SWR: 12.0})
	deadline := time.Now().Add(500 * time.Millisecond)
	for s.State().MOX && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	st := s.State()
	if st.MOX || st.LastAlert == nil || st.LastAlert.Kind != dsp.AlertSWR {
		t.Fatalf("expected immediate AlertSWR on open antenna, got mox=%v alert=%+v", st.MOX, st.LastAlert)
	}
}
