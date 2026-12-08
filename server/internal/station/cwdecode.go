// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"math"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// CWText is what the CW decoder read from RX1 (EventCWText).
type CWText struct {
	Text  string  `json:"text"`
	WPM   int     `json:"wpm"`
	SNRDb float64 `json:"snr_db"`
}

// cwDecodeLoop decodes the CW tone RX1 hears while a CW mode is received (the
// engine measures it from the IQ, before the AGC, and only then, never while
// transmitting) and publishes the text.
func (s *Station) cwDecodeLoop(e *dsp.Engine) {
	ring := dsp.NewFloatRing(1024) // about 5 s of levels
	e.SetDecoderTap(ring)
	defer e.SetDecoderTap(nil)
	dec := dsp.NewCWLevelDecoder(e.CWBlockSeconds(), 20)
	buf := make([]float32, 4) // about 20 ms
	var lastHz float64
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ring.Notify():
		}
		for ring.PopExact(buf) {
			s.mu.Lock()
			hz := rxHz(s.st)
			s.mu.Unlock()
			if math.Abs(hz-lastHz) > 30 { // another signal: learn it afresh
				dec.Reset()
				lastHz = hz
			}
			if t := dec.FeedLevels(buf); t != "" {
				s.mu.Lock()
				s.publishLocked(Event{Type: EventCWText, Data: CWText{Text: t, WPM: dec.WPM(), SNRDb: math.Round(dec.SNRDb())}})
				s.mu.Unlock()
			}
		}
	}
}
