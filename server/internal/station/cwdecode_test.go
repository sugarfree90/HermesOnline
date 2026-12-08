// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"strings"
	"testing"
	"time"
)

// The simulator keys "CQ" at 20 WPM on 7.120 MHz: tuned 600 Hz below it in
// CWU, or 600 Hz above in CWL (the tone at the CW pitch), the decoder reads
// it (receive only, no RF anywhere).
func TestCWDecoderReadsSimulator(t *testing.T) {
	s := startSim(t)
	ev, cancel := s.Subscribe()
	defer cancel()
	for _, c := range []struct {
		mode string
		hz   float64
	}{{"CWU", 7_119_400}, {"CWL", 7_120_600}} {
		if err := s.SetMode(c.mode); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFreq("a", c.hz); err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		var last CWText
		deadline := time.After(15 * time.Second)
		for !strings.Contains(got.String(), "CQ CQ") {
			select {
			case e := <-ev:
				if e.Type == EventCWText {
					last = e.Data.(CWText)
					got.WriteString(last.Text)
				}
			case <-deadline:
				t.Fatalf("%s: decoded %q in 10 s", c.mode, got.String())
			}
		}
		t.Logf("%s: decoded %q at %d WPM, SNR %.0f dB", c.mode, got.String(), last.WPM, last.SNRDb)
		if last.WPM < 16 || last.WPM > 24 {
			t.Errorf("%s: decoder follows %d WPM, the simulator keys 20", c.mode, last.WPM)
		}
	}
}
