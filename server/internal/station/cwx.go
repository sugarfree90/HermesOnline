// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// CWX (T10E): text / macros sent as Morse by the HL2 FPGA's CW generator.
// The station turns text into a 48 kHz key stream (hl2.CWElement) and the
// client carries it in the EP2 sample bits; the FPGA shapes the carrier. A
// CWX message is a transmission like MOX: one owner, the deadman heartbeat,
// TOT / SWR / temperature / interlock drops all apply, and any unkey (PTT off,
// watchdog, disconnect) drops the rest of the message at once.

// CWXState is the operator-visible CWX status.
type CWXState struct {
	Active bool `json:"active"`
	WPM    int  `json:"wpm"`
}

const (
	CWXMinWPM   = 5
	CWXMaxWPM   = 50
	cwxMaxChars = 256
	// cwxHangMs keeps the transmitter on after the last element (FPGA hang),
	// so a typed-ahead next word does not cycle the T/R relay.
	cwxHangMs = 300
)

var morse = map[rune]string{
	'A': ".-", 'B': "-...", 'C': "-.-.", 'D': "-..", 'E': ".", 'F': "..-.", 'G': "--.", 'H': "....",
	'I': "..", 'J': ".---", 'K': "-.-", 'L': ".-..", 'M': "--", 'N': "-.", 'O': "---", 'P': ".--.",
	'Q': "--.-", 'R': ".-.", 'S': "...", 'T': "-", 'U': "..-", 'V': "...-", 'W': ".--", 'X': "-..-",
	'Y': "-.--", 'Z': "--..",
	'0': "-----", '1': ".----", '2': "..---", '3': "...--", '4': "....-", '5': ".....", '6': "-....",
	'7': "--...", '8': "---..", '9': "----.",
	'.': ".-.-.-", ',': "--..--", '?': "..--..", '/': "-..-.", '=': "-...-", '+': ".-.-.", '-': "-....-",
	'\'': ".----.", '(': "-.--.", ')': "-.--.-", ':': "---...", '@': ".--.-.", '"': ".-..-.",
}

// MorseElements encodes text at wpm (PARIS timing: dit = 1.2 s / wpm) into
// key-stream runs at hl2.CWXRate. "<AR>" style groups are sent as one
// character (prosigns). Characters without a Morse code are an error.
func MorseElements(text string, wpm int) ([]hl2.CWElement, error) {
	if wpm < CWXMinWPM || wpm > CWXMaxWPM {
		return nil, fmt.Errorf("CW speed %d WPM outside %d..%d", wpm, CWXMinWPM, CWXMaxWPM)
	}
	dit := int(math.Round(hl2.CWXRate * 1.2 / float64(wpm)))
	var els []hl2.CWElement
	up := func(n int) {
		if len(els) == 0 {
			return // no leading silence
		}
		if l := &els[len(els)-1]; !l.Down {
			if n > l.N {
				l.N = n
			}
			return
		}
		els = append(els, hl2.CWElement{N: n})
	}
	sendCode := func(code string) {
		for i, c := range code {
			if i > 0 {
				up(dit)
			}
			n := dit
			if c == '-' {
				n = 3 * dit
			}
			els = append(els, hl2.CWElement{Down: true, N: n})
		}
	}
	text = strings.ToUpper(text)
	chars := 0
	for i := 0; i < len(text); {
		r := rune(text[i])
		switch {
		case r == ' ' || r == '\n' || r == '\t':
			up(7 * dit)
			i++
			continue
		case r == '<':
			end := strings.IndexByte(text[i:], '>')
			if end < 2 {
				return nil, errors.New("CW: unterminated <prosign>")
			}
			var code string
			for _, p := range text[i+1 : i+end] {
				c, ok := morse[p]
				if !ok {
					return nil, fmt.Errorf("CW: no Morse code for %q", p)
				}
				code += c
			}
			up(3 * dit)
			sendCode(code)
			i += end + 1
		default:
			c, ok := morse[r]
			if !ok {
				return nil, fmt.Errorf("CW: no Morse code for %q", r)
			}
			up(3 * dit)
			sendCode(c)
			i++
		}
		chars++
	}
	if chars == 0 {
		return nil, errors.New("CW: nothing to send")
	}
	if chars > cwxMaxChars {
		return nil, fmt.Errorf("CW: message longer than %d characters", cwxMaxChars)
	}
	if l := els[len(els)-1]; !l.Down {
		els = els[:len(els)-1]
	}
	// the gap between consecutive messages is the caller's (a word space)
	return els, nil
}

// cwOffset is the CW carrier offset from the dial (VFO) frequency: the RX
// filter sits at +pitch (CWU) / -pitch (CWL), so a station heard at the pitch
// is answered on its own frequency. MOX CW does this with a baseband tone;
// the FPGA's CWX carrier sits on the TX NCO, so the NCO moves instead.
func cwOffset(st State) float64 {
	if !st.CWX.Active {
		return 0
	}
	switch st.Rx.Mode {
	case dsp.ModeCWU:
		return st.Rx.CWPitch
	case dsp.ModeCWL:
		return -st.Rx.CWPitch
	}
	return 0
}

// SendCW queues text as Morse at wpm for owner, keying the transmitter if it
// is not already sending CW for owner (typing ahead appends).
func (s *Station) SendCW(owner, text string, wpm int) error {
	if s.client == nil {
		return errors.New("station not running")
	}
	if owner == "" {
		return errors.New("CW: no operator")
	}
	els, err := MorseElements(text, wpm)
	if err != nil {
		return err
	}
	if err := s.wd.CanTransmit(); err != nil {
		return err
	}
	first := false
	var st State
	err = s.mutate(func(x *State) error {
		if !s.poweredLocked() {
			return ErrRadioOff
		}
		if x.Rx.Mode != dsp.ModeCWU && x.Rx.Mode != dsp.ModeCWL {
			return errors.New("CWX needs mode CWU or CWL")
		}
		if x.MOX && x.TxOwner != owner {
			return ErrTxOwned
		}
		if x.MOX && !x.CWX.Active {
			return errors.New("already transmitting (MOX / TUNE): unkey first")
		}
		if err := BandplanError(x.Bandplan, txHz(*x)); err != nil {
			return err
		}
		first = !x.MOX
		x.MOX, x.Tune, x.TxOwner = true, false, owner
		x.CWX = CWXState{Active: true, WPM: wpm}
		if first {
			s.txLog = s.newTxSession(x, "CWX")
		}
		st = *x
		return nil
	})
	if err != nil {
		return err
	}
	if first {
		s.setTxNCOs(st) // carrier on the dial +- pitch
		s.client.SetCWX(true, cwxHangMs)
		s.wd.SetTX(true)
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.cwxWatch(owner) }()
	} else {
		els = append([]hl2.CWElement{{N: int(math.Round(hl2.CWXRate * 1.2 / float64(wpm) * 7))}}, els...)
	}
	if err := s.client.CWXQueue(els); err != nil {
		s.unkey(owner, nil)
		return err
	}
	s.cfg.Logf("CWX: %q at %d WPM by %q", text, wpm, owner)
	return nil
}

// StopCW drops a CW message in progress (the key stream stops at once; the
// FPGA ramps the carrier down).
func (s *Station) StopCW(owner string) error {
	s.mu.Lock()
	ok := s.st.CWX.Active && (s.st.TxOwner == owner || owner == "")
	s.mu.Unlock()
	if !ok {
		return errors.New("no CW message in progress")
	}
	s.unkey(owner, nil)
	return nil
}

// cwxWatch unkeys when the key stream has gone out and the FPGA's FIFO
// latency and hang time have passed (TX meters then show the real end).
func (s *Station) cwxWatch(owner string) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	var idleSince time.Time
	tail := time.Duration(cwxHangMs+s.client.Controls().TxLatencyMs+20) * time.Millisecond
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		mine := s.st.CWX.Active && s.st.TxOwner == owner
		s.mu.Unlock()
		if !mine {
			return
		}
		if s.client.CWXPending() > 0 {
			idleSince = time.Time{}
			continue
		}
		if idleSince.IsZero() {
			idleSince = time.Now()
		} else if time.Since(idleSince) >= tail {
			s.unkey(owner, nil)
			return
		}
	}
}
