// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"errors"
	"math"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// EventWideband carries a WidebandFrame (latest-wins on the WebSocket).
const EventWideband EventType = "wideband"

// WidebandFrame is the HL2 EP4 bandscope: 0 .. 38.4 MHz in BinHz steps,
// levels quantised to uint8 between MinDbm and MaxDbm.
type WidebandFrame struct {
	BinHz  float64 `json:"bin_hz"`
	MinDbm float32 `json:"min_dbm"`
	MaxDbm float32 `json:"max_dbm"`
	Bins   []byte  `json:"bins"` // base64 in JSON
}

const (
	wbMinDbm   = -140
	wbMaxDbm   = -20
	wbInterval = 200 * time.Millisecond // 5 frames/s
)

// SetWideband turns the EP4 bandscope on or off (one stream restart).
func (s *Station) SetWideband(on bool) error {
	if s.client == nil {
		return errors.New("station not running")
	}
	err := s.mutate(func(x *State) error {
		if x.MOX && x.Wideband != on {
			return errors.New("set_wideband: unkey first (the radio stream restarts)")
		}
		x.Wideband = on
		return nil
	})
	if err != nil {
		return err
	}
	s.client.SetWideband(on)
	return nil
}

// widebandLoop analyses EP4 blocks and publishes frames while enabled.
func (s *Station) widebandLoop() {
	a := dsp.NewWidebandAnalyzer(hl2.WidebandBlock, 8)
	db := make([]float32, a.Bins())
	last := time.Time{}
	minDbm, maxDbm := float32(wbMinDbm), float32(wbMaxDbm)
	if !s.cfg.Sim {
		minDbm, maxDbm = -110, 10
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case b := <-s.client.Wideband():
			ready := a.Add(b, db)
			s.client.ReleaseWideband(b)
			if !ready || time.Since(last) < wbInterval {
				continue
			}
			last = time.Now()
			cal := s.engine.CalOffset()
			s.mu.Lock()
			lna := float64(s.st.LNADb)
			s.mu.Unlock()
			f := WidebandFrame{BinHz: float64(hl2.WidebandRate) / float64(hl2.WidebandBlock), MinDbm: minDbm, MaxDbm: maxDbm, Bins: make([]byte, len(db))}
			scale := 255.0 / float64(maxDbm-minDbm)
			for i, v := range db {
				dbm := float64(v) + cal - lna
				f.Bins[i] = byte(math.Round(min(max((dbm-float64(minDbm))*scale, 0), 255)))
			}
			s.mu.Lock()
			s.publishLocked(Event{Type: EventWideband, Data: f})
			s.mu.Unlock()
		}
	}
}
