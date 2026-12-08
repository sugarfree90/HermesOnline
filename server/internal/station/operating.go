// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"errors"
	"fmt"
	"math"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// Operating conveniences: band stacking registers, RIT / XIT and the TX
// passband remembered per mode family.

// --- band stacking ----------------------------------------------------------------

// BandStackEntry is one band-stacking register.
type BandStackEntry struct {
	Hz   float64 `json:"hz"`
	Mode string  `json:"mode"`
	// Low / High is the RX passband; 0 / 0 means the mode's default.
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// BandStack is a band's registers and the one in use.
type BandStack struct {
	Cur     int              `json:"cur"`
	Entries []BandStackEntry `json:"entries"`
}

// defaultBandStacks holds CW, digital (FT8) and phone registers per band,
// phone selected first (40 m / 20 m phone on 7.150 / 14.200 MHz).
func defaultBandStacks() map[string]BandStack {
	e := func(hz float64, mode string) BandStackEntry { return BandStackEntry{Hz: hz, Mode: mode} }
	return map[string]BandStack{
		"160m": {Cur: 2, Entries: []BandStackEntry{e(1_825_000, "CWU"), e(1_840_000, "DIGU"), e(1_850_000, "LSB")}},
		"80m":  {Cur: 2, Entries: []BandStackEntry{e(3_530_000, "CWU"), e(3_573_000, "DIGU"), e(3_700_000, "LSB")}},
		"60m":  {Cur: 2, Entries: []BandStackEntry{e(5_352_000, "CWU"), e(5_357_000, "DIGU"), e(5_363_000, "USB")}},
		"40m":  {Cur: 2, Entries: []BandStackEntry{e(7_010_000, "CWU"), e(7_074_000, "DIGU"), e(7_150_000, "LSB")}},
		"30m":  {Cur: 0, Entries: []BandStackEntry{e(10_110_000, "CWU"), e(10_136_000, "DIGU")}},
		"20m":  {Cur: 2, Entries: []BandStackEntry{e(14_025_000, "CWU"), e(14_074_000, "DIGU"), e(14_200_000, "USB")}},
		"17m":  {Cur: 2, Entries: []BandStackEntry{e(18_080_000, "CWU"), e(18_100_000, "DIGU"), e(18_130_000, "USB")}},
		"15m":  {Cur: 2, Entries: []BandStackEntry{e(21_030_000, "CWU"), e(21_074_000, "DIGU"), e(21_300_000, "USB")}},
		"12m":  {Cur: 2, Entries: []BandStackEntry{e(24_900_000, "CWU"), e(24_915_000, "DIGU"), e(24_950_000, "USB")}},
		"10m":  {Cur: 2, Entries: []BandStackEntry{e(28_030_000, "CWU"), e(28_074_000, "DIGU"), e(28_500_000, "USB")}},
		"6m":   {Cur: 2, Entries: []BandStackEntry{e(50_090_000, "CWU"), e(50_313_000, "DIGU"), e(50_150_000, "USB")}},
	}
}

// cloneStacks copies the registers: state is copied by value in mutate, so
// the map must never be changed in place (the patch diff would miss it).
func cloneStacks(m map[string]BandStack) map[string]BandStack {
	out := make(map[string]BandStack, len(m))
	for k, v := range m {
		out[k] = BandStack{Cur: v.Cur, Entries: append([]BandStackEntry(nil), v.Entries...)}
	}
	return out
}

// storeBandStack writes VFO A, the mode and the RX passband into the current
// register of VFO A's band (outside the ham bands nothing is stored).
func storeBandStack(stacks map[string]BandStack, x State) {
	band := BandFor(x.VFOA)
	bs, ok := stacks[band]
	if !ok || len(bs.Entries) == 0 {
		return
	}
	bs.Cur = min(max(bs.Cur, 0), len(bs.Entries)-1)
	bs.Entries[bs.Cur] = BandStackEntry{Hz: x.VFOA, Mode: x.Mode, Low: x.FilterLow, High: x.FilterHi}
	stacks[band] = bs
}

// SetBand recalls a band-stacking register, as Thetis does: coming from
// another band it recalls the band's current register, pressed again on the
// band already in use it steps to the next one. The position being left is
// stored first. Refused while transmitting: the low-pass filters and an
// external amplifier would switch under power.
func (s *Station) SetBand(name string) error {
	b, ok := bandByName(name)
	if !ok {
		return fmt.Errorf("unknown band %q", name)
	}
	var e BandStackEntry
	err := s.mutate(func(x *State) error {
		if x.MOX {
			return errors.New("set_band: unkey first")
		}
		stacks := cloneStacks(x.BandStack)
		storeBandStack(stacks, *x)
		bs, ok := stacks[name]
		if !ok || len(bs.Entries) == 0 {
			bs = BandStack{Entries: []BandStackEntry{{Hz: b.Default, Mode: b.Mode}}}
		}
		bs.Cur = min(max(bs.Cur, 0), len(bs.Entries)-1)
		if BandFor(x.VFOA) == name {
			bs.Cur = (bs.Cur + 1) % len(bs.Entries)
		}
		stacks[name] = bs
		x.BandStack = stacks
		e = bs.Entries[bs.Cur]
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.SetMode(e.Mode); err != nil {
		return err
	}
	if e.High > e.Low {
		if err := s.SetFilter(e.Low, e.High); err != nil {
			return err
		}
	}
	return s.SetFreq("a", e.Hz)
}

// --- RIT / XIT --------------------------------------------------------------------

// ritMaxHz bounds RIT and XIT (±9.999 kHz, as on most transceivers).
const ritMaxHz = 9999

// rxHz is where RX1 listens: VFO A plus the RIT offset.
func rxHz(st State) float64 {
	if st.RITOn {
		return st.VFOA + st.RITHz
	}
	return st.VFOA
}

// txHz is the transmit frequency: VFO A (VFO B in split) plus the XIT offset.
func txHz(st State) float64 {
	f := st.VFOA
	if st.Split {
		f = st.VFOB
	}
	if st.XITOn {
		f += st.XITHz
	}
	return f
}

func checkOffset(what string, hz *float64) error {
	if hz != nil && (math.IsNaN(*hz) || math.Abs(*hz) > ritMaxHz) {
		return fmt.Errorf("%s %.0f Hz outside ±%d Hz", what, *hz, ritMaxHz)
	}
	return nil
}

// SetRIT switches and / or sets the RX1 offset from VFO A (nil leaves that
// part as it is). The transmitter stays on the dial frequency.
func (s *Station) SetRIT(on *bool, hz *float64) error {
	if err := checkOffset("RIT", hz); err != nil {
		return err
	}
	var st State
	_ = s.mutate(func(x *State) error {
		if on != nil {
			x.RITOn = *on
		}
		if hz != nil {
			x.RITHz = math.Round(*hz)
		}
		if x.CTUN && math.Abs(rxHz(*x)-x.CenterHz) > s.ctunHalf() {
			x.CenterHz = x.VFOA
		}
		st = *x
		return nil
	})
	s.retune(st)
	return nil
}

// SetXIT switches and / or sets the transmit offset (from VFO A, or VFO B in
// split). The bandplan lock checks the offset frequency.
func (s *Station) SetXIT(on *bool, hz *float64) error {
	if err := checkOffset("XIT", hz); err != nil {
		return err
	}
	var st State
	_ = s.mutate(func(x *State) error {
		if on != nil {
			x.XITOn = *on
		}
		if hz != nil {
			x.XITHz = math.Round(*hz)
		}
		st = *x
		return nil
	})
	s.setTxNCOs(st)
	s.checkBandplanWhileTX()
	return nil
}

// --- TX passband ------------------------------------------------------------------

// TxFilter is a TX passband in audio Hz (the sign follows the sideband).
type TxFilter struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

const (
	txFilterMaxHz    = 5100 // the 5k preset: 100..5100 Hz, as on RX
	txFilterMinWidth = 300
)

var (
	defaultTxFilterVoice = TxFilter{Low: 150, High: 2850}
	defaultTxFilterDigi  = TxFilter{Low: 100, High: 3100}
)

func validTxFilter(low, high float64) error {
	if math.IsNaN(low) || math.IsNaN(high) || low < 0 || high > txFilterMaxHz || high-low < txFilterMinWidth {
		return fmt.Errorf("TX filter %.0f..%.0f Hz: needs 0 <= low, high <= %d and %d Hz width at least", low, high, txFilterMaxHz, txFilterMinWidth)
	}
	return nil
}

// rememberTxFilter stores the current TX passband for its mode family.
func rememberTxFilter(x *State) {
	f := TxFilter{Low: x.Tx.FilterLow, High: x.Tx.FilterHigh}
	switch {
	case x.Tx.Mode.Digital():
		x.TxFilterDigi = f
	case x.Tx.Mode != dsp.ModeCWU && x.Tx.Mode != dsp.ModeCWL:
		x.TxFilterVoice = f
	}
}

// SetTxFilter sets the TX passband. It is remembered separately for phone
// and digital modes and comes back when the mode family is selected again.
func (s *Station) SetTxFilter(low, high float64) error {
	if err := validTxFilter(low, high); err != nil {
		return err
	}
	var st State
	_ = s.mutate(func(x *State) error {
		x.Tx.FilterLow, x.Tx.FilterHigh = low, high
		rememberTxFilter(x)
		st = *x
		return nil
	})
	s.pushDSP(st)
	return nil
}

// --- quick memories ------------------------------------------------------------

// MemorySlots is the number of quick memories in the top bar.
const MemorySlots = 3

// okMemory: a stored memory worth restoring (frequency, mode, passband).
func okMemory(m BandStackEntry) bool {
	_, err := dsp.ParseMode(m.Mode)
	return err == nil && okHz(m.Hz) && ((m.Low == 0 && m.High == 0) || okRxFilter(m.Low, m.High))
}

// SaveMemory stores VFO A, the mode and the RX passband in a quick memory.
func (s *Station) SaveMemory(slot int) error {
	if slot < 0 || slot >= MemorySlots {
		return fmt.Errorf("save_memory: no memory %d", slot+1)
	}
	return s.mutate(func(x *State) error {
		x.Memories[slot] = BandStackEntry{Hz: x.VFOA, Mode: x.Mode, Low: x.FilterLow, High: x.FilterHi}
		return nil
	})
}

// RecallMemory tunes VFO A to a quick memory with its mode and passband.
// Refused while transmitting, like a band change.
func (s *Station) RecallMemory(slot int) error {
	if slot < 0 || slot >= MemorySlots {
		return fmt.Errorf("recall_memory: no memory %d", slot+1)
	}
	s.mu.Lock()
	m, mox := s.st.Memories[slot], s.st.MOX
	s.mu.Unlock()
	if mox {
		return errors.New("recall_memory: unkey first")
	}
	if m.Hz == 0 {
		return fmt.Errorf("recall_memory: memory %d is empty", slot+1)
	}
	if err := s.SetMode(m.Mode); err != nil {
		return err
	}
	if m.High > m.Low {
		if err := s.SetFilter(m.Low, m.High); err != nil {
			return err
		}
	}
	return s.SetFreq("a", m.Hz)
}
