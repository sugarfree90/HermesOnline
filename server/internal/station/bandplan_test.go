// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestIARUBandplanAllocations(t *testing.T) {
	// 40m: R1/R3 stop at 7.200 MHz, R2 goes up to 7.300 MHz.
	if !InBandplan(1, 7_150_000) || InBandplan(1, 7_250_000) {
		t.Fatal("Region 1 40m bounds wrong")
	}
	if !InBandplan(2, 7_250_000) || InBandplan(3, 7_250_000) {
		t.Fatal("Region 2/3 40m bounds wrong")
	}
	// 80m: R1 stops at 3.800, R2 goes to 4.000, R3 goes to 3.900.
	if InBandplan(1, 3_850_000) || !InBandplan(3, 3_850_000) || InBandplan(3, 3_950_000) || !InBandplan(2, 3_950_000) {
		t.Fatal("80m regional bounds wrong")
	}
	// 160m: R1 starts at 1.810 MHz, R2/R3 at 1.800 MHz.
	if InBandplan(1, 1_805_000) || !InBandplan(2, 1_805_000) {
		t.Fatal("160m regional bounds wrong")
	}
	// 6m: R1 stops at 52 MHz, R2/R3 up to 54 MHz.
	if InBandplan(1, 53_000_000) || !InBandplan(2, 53_000_000) {
		t.Fatal("6m regional bounds wrong")
	}
}

func TestBandplanTXLock(t *testing.T) {
	s := New(Config{Sim: true, InitialHz: 7_250_000, Bandplan: BandplanConfig{Region: 1, BlockTxOutside: true}, Logf: t.Logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	// Out of Region 1 40m band: TX must be refused.
	err := s.SetPTT("op-1", true, false)
	if err == nil || !strings.Contains(err.Error(), "outside IARU Region 1") {
		t.Fatalf("expected bandplan TX block, got %v", err)
	}

	// Switch to Region 2 (40m goes to 7.300 MHz): TX allowed.
	s.SetBandplan(BandplanConfig{Region: 2, BlockTxOutside: true})
	if err := s.SetPTT("op-1", true, false); err != nil {
		t.Fatalf("Region 2 7.250 TX failed: %v", err)
	}

	// Retuning out of band while transmitting must auto-drop TX!
	if err := s.SetFreq("a", 7_350_000); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for s.State().MOX && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.State().MOX {
		t.Fatal("TX remained active after tuning outside bandplan")
	}
}

func TestSUnitsFormatting(t *testing.T) {
	cases := []struct {
		dbm  float64
		want string
	}{
		{-200, "—"},
		{-130, "S0"},
		{-121, "S1"},
		{-85.5, "S7"},
		{-73, "S9"},
		{-72.6, "S9"}, // must never return S9+0
		{-72.0, "S9+1"},
		{-63, "S9+10"},
		{-53, "S9+20"},
	}
	for _, tc := range cases {
		if got := SUnits(tc.dbm); got != tc.want {
			t.Errorf("SUnits(%.1f) = %q, want %q", tc.dbm, got, tc.want)
		}
	}
}
