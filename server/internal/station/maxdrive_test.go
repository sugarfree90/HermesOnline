// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Simulator only: no RF.
func TestMaxDriveClamps(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	logf := func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(f, a...))
		mu.Unlock()
	}
	logged := func(sub string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, l := range lines {
			if strings.Contains(l, sub) {
				t.Log(l)
				return true
			}
		}
		return false
	}
	s := New(Config{Sim: true, MaxDrive: 0.2, Logf: logf})
	if st := s.State(); st.Drive != 0.2 || st.MaxDrive != 0.2 {
		t.Fatalf("initial drive %.2f / cap %.2f, want 0.20 / 0.20", st.Drive, st.MaxDrive)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.SetDrive(0.9, nil); err != nil {
		t.Fatal(err)
	}
	if d := s.State().Drive; d != 0.2 {
		t.Fatalf("drive above the cap: %.2f", d)
	}
	_ = s.SetDrive(0.05, nil)
	if d := s.State().Drive; d != 0.05 {
		t.Fatalf("drive below the cap changed: %.2f", d)
	}
	if err := s.SetDrive(1.5, nil); err == nil {
		t.Fatal("drive outside 0..1 accepted")
	}
	// a TX session is summarised in the log (TUNE into the simulator)
	if err := s.SetPTT("op-log", true, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		time.Sleep(100 * time.Millisecond)
		s.TxHeartbeat("op-log")
	}
	_ = s.SetPTT("op-log", false, false)
	if !logged(`TX TUNE by "op-log" released after`) {
		t.Fatal("no TX session summary logged")
	}
	// no cap configured: full range, default 0.5 start
	if st := New(Config{Sim: true}).State(); st.MaxDrive != 1 || st.Drive != 0.5 {
		t.Fatalf("default cap %.2f drive %.2f", st.MaxDrive, st.Drive)
	}
}
