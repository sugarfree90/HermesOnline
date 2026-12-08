// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// HL2 IO board (N2ADR, Pico on I2C bus 2 at 0x1D; hardware ID at 0x41).
//
// Detection and status polling only read registers and run always. Writing
// (TX frequency / mode for band data, antenna selection, ATU tune) changes
// relays and may key the transmitter, so it needs config ioboard.control.
const (
	ioPico        = 0x1D
	ioID          = 0x41
	ioRegFreq     = 0  // 0..4: 40-bit TX frequency, MSB first; 4 commits
	ioRegStatus   = 6  // read: 6 inputs, 7 tuner, 8 fault, 9 firmware major
	ioRegTuner    = 7  // write: 1 start tune, 0 stop
	ioRegFW       = 9  // 9 major, 10 minor
	ioRegRFInputs = 11 // 0 RF1+PS, 1 AltRX (no PS), 2 AltRX + PS on TX
	ioRegAnt      = 31 // tx << 4 | rx
	ioRegMode     = 32
	atuMaxTime    = 15 * time.Second
	ioPollEvery   = time.Second
)

// IOBoardState is the operator-visible IO board status.
type IOBoardState struct {
	Checked   bool   `json:"checked"` // detection has run
	Present   bool   `json:"present"`
	Control   bool   `json:"control"` // writes allowed (config ioboard.control)
	FW        string `json:"fw,omitempty"`
	Inputs    int    `json:"inputs"`
	Tuner     int    `json:"tuner"` // register 7: 0 idle, 0xEE wants RF, >= 0xF0 fault
	Fault     int    `json:"fault"`
	RxAnt     int    `json:"rx_ant"`
	TxAnt     int    `json:"tx_ant"`
	RFInput   int    `json:"rf_input"`
	ATU       string `json:"atu"`      // idle, tuning, done, failed, cancelled
	ATUAuto   bool   `json:"atu_auto"` // TUNE button triggers ATU tuning automatically
	Error     string `json:"error,omitempty"`
	Registers []int  `json:"registers,omitempty"` // live Pico I2C registers 0..35
}

// SetIOBoardATUAuto toggles automatic ATU tuning whenever TUNE is pressed.
func (s *Station) SetIOBoardATUAuto(on bool) {
	_ = s.mutate(func(x *State) error {
		if x.IOBoard.ATUAuto == on {
			return nil
		}
		x.IOBoard.ATUAuto = on
		s.stateDirty = true
		return nil
	})
}

// TriggerTune runs TUNE carrier, or when the HL2 IO board is present with
// control + ATUAuto enabled, runs a full automatic ATU cycle (and cancels it
// cleanly when on is false).
func (s *Station) TriggerTune(owner string, on bool) error {
	if !on {
		s.mu.Lock()
		atuActive := s.atu.active
		s.mu.Unlock()
		if atuActive {
			s.atuFinish("cancelled", true)
		}
		return s.SetPTT(owner, false, true)
	}
	st := s.State()
	if st.IOBoard.Present && st.IOBoard.Control && st.IOBoard.ATUAuto {
		return s.IOBoardTune(owner, true)
	}
	return s.SetPTT(owner, true, true)
}

// SetIOBoardControl enables or disables live writes to the HL2 IO board.
func (s *Station) SetIOBoardControl(on bool) {
	var cancelATU bool
	_ = s.mutate(func(x *State) error {
		if x.IOBoard.Control == on {
			return nil
		}
		x.IOBoard.Control = on
		if !on && x.IOBoard.ATU == "tuning" {
			cancelATU = true
		}
		return nil
	})
	if cancelATU {
		_ = s.IOBoardTune("", false)
	}
}

func (s *Station) readPicoRegisters(ctx context.Context) []int {
	regs := make([]int, 36)
	for r := 0; r < 36; r += 4 {
		v, err := s.client.I2CRead(ctx, ioPico, byte(r))
		if err != nil {
			return nil
		}
		regs[r] = int(v & 0xFF)
		regs[r+1] = int(v >> 8 & 0xFF)
		regs[r+2] = int(v >> 16 & 0xFF)
		regs[r+3] = int(v >> 24 & 0xFF)
	}
	return regs
}

var ioModeCodes = map[string]byte{"LSB": 0, "USB": 1, "DSB": 2, "CWL": 3, "CWU": 4, "FM": 5, "AM": 6, "DIGU": 7, "DIGL": 9, "SAM": 10}

type atuCycle struct {
	active, keyed bool
	owner         string
	start         time.Time
}

func txAntBlocked(blocked []int, tx int) bool {
	for _, b := range blocked {
		if b == tx {
			return true
		}
	}
	return false
}

// SetIOBoardAntennas selects the IO board antennas (0..15).
func (s *Station) SetIOBoardAntennas(rx, tx int) error {
	if rx < 0 || rx > 15 || tx < 0 || tx > 15 {
		return errors.New("ioboard: antenna 0..15")
	}
	return s.mutate(func(x *State) error {
		if !x.IOBoard.Present || !x.IOBoard.Control {
			return errors.New("ioboard: not present or control disabled (config ioboard.control)")
		}
		if x.MOX {
			return errors.New("ioboard: unkey before switching antennas")
		}
		if txAntBlocked(x.HL2.BlockTxAnts, tx) {
			return fmt.Errorf("ioboard: TX blocked on antenna port %d", tx+1)
		}
		x.IOBoard.RxAnt, x.IOBoard.TxAnt = rx, tx
		return nil
	})
}

// SetIOBoardRFInput selects the HL2 RX/PS RF input mode on Pico register 11
// (0: RF1 + PureSignal, 1: Alt RX only, 2: Alt RX + PureSignal on TX).
func (s *Station) SetIOBoardRFInput(mode int) error {
	if mode < 0 || mode > 2 {
		return errors.New("ioboard: rf_input must be 0, 1 or 2")
	}
	return s.mutate(func(x *State) error {
		if !x.IOBoard.Present || !x.IOBoard.Control {
			return errors.New("ioboard: not present or control disabled (config ioboard.control)")
		}
		if x.MOX {
			return errors.New("ioboard: unkey before switching RF input")
		}
		x.IOBoard.RFInput = mode
		return nil
	})
}

// IOBoardTune starts (on) or cancels an ATU cycle for owner. While the
// tuner asks for RF (status 0xEE) the station keys TUNE as owner — the
// operator's browser keeps the deadman heartbeat — and unkeys when the
// tuner reports done, a fault, or after 15 s.
func (s *Station) IOBoardTune(owner string, on bool) error {
	if !on {
		s.atuFinish("cancelled", true)
		return nil
	}
	st := s.State()
	switch {
	case !st.IOBoard.Present || !st.IOBoard.Control:
		return errors.New("ioboard_tune: IO board not present or control disabled (config ioboard.control)")
	case st.MOX:
		return errors.New("ioboard_tune: unkey first")
	case st.IOBoard.Fault != 0:
		return fmt.Errorf("ioboard_tune: IO board fault 0x%02X", st.IOBoard.Fault)
	}
	if err := s.wd.CanTransmit(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	if err := s.client.I2CWrite(ctx, ioPico, ioRegTuner, 1); err != nil {
		return fmt.Errorf("ioboard_tune: %w", err)
	}
	s.mu.Lock()
	s.atu = atuCycle{active: true, owner: owner, start: time.Now()}
	s.mu.Unlock()
	_ = s.mutate(func(x *State) error { x.IOBoard.ATU = "tuning"; return nil })
	s.cfg.Logf("ioboard: ATU tune started by %q", owner)
	return nil
}

// atuFinish ends an ATU cycle: unkey if the cycle keyed, stop the tuner.
func (s *Station) atuFinish(result string, writeStop bool) {
	s.mu.Lock()
	c := s.atu
	s.atu = atuCycle{}
	s.mu.Unlock()
	if !c.active {
		return
	}
	if c.keyed {
		s.unkey(c.owner, nil)
	}
	if writeStop && s.client != nil {
		ctx, cancel := context.WithTimeout(s.ctx, time.Second)
		_ = s.client.I2CWrite(ctx, ioPico, ioRegTuner, 0)
		cancel()
	}
	_ = s.mutate(func(x *State) error { x.IOBoard.ATU = result; return nil })
	s.cfg.Logf("ioboard: ATU %s after %.1f s", result, time.Since(c.start).Seconds())
}

// atuAdvance follows the tuner status during a cycle.
func (s *Station) atuAdvance(tuner int) {
	s.mu.Lock()
	c := s.atu
	mox, owner := s.st.MOX, s.st.TxOwner
	s.mu.Unlock()
	if !c.active {
		return
	}
	switch {
	case time.Since(c.start) > atuMaxTime:
		s.atuFinish("failed", true)
	case tuner >= 0xF0:
		s.atuFinish("failed", true)
	case c.keyed && (!mox || owner != c.owner):
		s.atuFinish("cancelled", true) // operator (or the watchdog) unkeyed
	case tuner == 0xEE && !c.keyed:
		if err := s.SetPTT(c.owner, true, true); err != nil {
			s.cfg.Logf("ioboard: ATU cannot key: %v", err)
			s.atuFinish("failed", true)
			return
		}
		s.mu.Lock()
		s.atu.keyed = true
		s.mu.Unlock()
	case tuner == 0 && c.keyed:
		s.atuFinish("done", false)
	}
}

// ioboardLoop detects the board, polls its status and (with control)
// keeps band data and antennas in sync.
func (s *Station) ioboardLoop() {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var (
		nextDetect  time.Time
		nextPoll    time.Time
		fails       int
		syncFreq    = int64(-1)
		syncMode    = -1
		syncAnt     = -1
		syncRFInput = 0
	)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		if s.client.State() != hl2.StateRunning {
			continue
		}
		st := s.State()
		io := st.IOBoard
		ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		if !io.Present {
			if time.Now().After(nextDetect) {
				nextDetect = time.Now().Add(time.Minute)
				syncFreq, syncMode, syncAnt, syncRFInput = -1, -1, -1, 0
				s.ioDetect(ctx)
			}
			cancel()
			continue
		}
		s.mu.Lock()
		atu := s.atu.active
		s.mu.Unlock()
		var err error
		if atu || time.Now().After(nextPoll) {
			pollDue := time.Now().After(nextPoll)
			nextPoll = time.Now().Add(ioPollEvery)
			var v uint32
			if v, err = s.client.I2CRead(ctx, ioPico, ioRegStatus); err == nil {
				var needDump bool
				_ = s.mutate(func(x *State) error {
					x.IOBoard.Inputs, x.IOBoard.Tuner, x.IOBoard.Fault = int(v&0x3F), int(v>>8&0xFF), int(v>>16&0xFF)
					x.IOBoard.Error = ""
					needDump = pollDue || len(x.IOBoard.Registers) == 0
					return nil
				})
				if needDump {
					if regs := s.readPicoRegisters(ctx); regs != nil {
						_ = s.mutate(func(x *State) error {
							x.IOBoard.Registers = regs
							return nil
						})
					}
				}
				s.atuAdvance(int(v >> 8 & 0xFF))
			}
		}
		if err == nil && io.Control {
			freq := int64(math.Round(txHz(st)))
			mode := -1
			if c, ok := ioModeCodes[st.Mode]; ok {
				mode = int(c)
			}
			ant := io.TxAnt<<4 | io.RxAnt
			if mode >= 0 && mode != syncMode {
				if err = s.client.I2CWrite(ctx, ioPico, ioRegMode, byte(mode)); err == nil {
					syncMode = mode
				}
			}
			if err == nil && freq != syncFreq {
				for r := 0; r < 5 && err == nil; r++ {
					err = s.client.I2CWrite(ctx, ioPico, byte(ioRegFreq+r), byte(freq>>((4-r)*8)))
				}
				if err == nil {
					syncFreq = freq
				}
			}
			if err == nil && ant != syncAnt {
				if err = s.client.I2CWrite(ctx, ioPico, ioRegAnt, byte(ant)); err == nil {
					syncAnt = ant
				}
			}
			if err == nil && io.RFInput != syncRFInput {
				if err = s.client.I2CWrite(ctx, ioPico, ioRegRFInputs, byte(io.RFInput)); err == nil {
					syncRFInput = io.RFInput
				}
			}
		}
		cancel()
		if err != nil {
			fails++
			if fails >= 3 {
				s.atuFinish("failed", false)
				_ = s.mutate(func(x *State) error {
					x.IOBoard.Present, x.IOBoard.Error = false, "lost: "+err.Error()
					return nil
				})
				s.cfg.Logf("ioboard: lost (%v), detecting again in 10 s", err)
				nextDetect = time.Now().Add(10 * time.Second)
				fails = 0
			}
			continue
		}
		fails = 0
	}
}

func (s *Station) ioDetect(ctx context.Context) {
	id, err := s.client.I2CRead(ctx, ioID, 0)
	present := err == nil && (id&0xFF == 0xF1 || id>>24 == 0xF1)
	fw := ""
	if present {
		if v, err := s.client.I2CRead(ctx, ioPico, ioRegFW); err == nil {
			fw = fmt.Sprintf("%d.%d", v&0xFF, v>>8&0xFF)
		}
	}
	_ = s.mutate(func(x *State) error {
		x.IOBoard.Checked, x.IOBoard.Present, x.IOBoard.FW = true, present, fw
		x.IOBoard.Control = s.cfg.IOBoardControl
		if x.IOBoard.ATU == "" {
			x.IOBoard.ATU = "idle"
		}
		if err != nil {
			x.IOBoard.Error = err.Error()
		} else {
			x.IOBoard.Error = ""
		}
		return nil
	})
	if present {
		s.cfg.Logf("ioboard: N2ADR IO board found (firmware %s, control %v)", fw, s.cfg.IOBoardControl)
	}
}
