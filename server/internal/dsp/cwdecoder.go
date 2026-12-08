// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"math"
	"slices"
	"strings"
)

// CWDecoder turns received CW audio into text, the classic way: a Goertzel
// filter at the CW pitch gives the tone level every 4 ms, an adaptive
// threshold between the tracked signal and noise levels keys it, and the
// mark / space lengths are measured against a dot length that follows the
// sender's speed. Not safe for concurrent use.
type CWDecoder struct {
	rate   int
	block  int       // samples per level reading (audio input)
	blockS float64   // seconds per level reading
	buf    []float64 // the last two blocks (8 ms Goertzel window, a reading every 4 ms)

	sig, noise float64   // tracked levels (dB)
	marks      []float64 // recent mark lengths (blocks), newest last
	pending    float64   // a mark waiting for its gap to be long enough to count
	hist       []float64 // recent levels (dB), a ring
	histN      int       // readings so far
	sorted     []float64
	down       bool    // key down (tone present)
	run        int     // blocks in the current key state
	dit        float64 // dot length estimate (blocks)
	symbols    strings.Builder
	charDone   bool // the letter after the last mark is out
	wordDone   bool // the word space after it too
	out        strings.Builder
}

// CW decoder limits.
const (
	cwBlockS   = 0.004
	cwMinSNRDb = 12  // signal over noise needed to read any keying
	cwHystDb   = 1   // threshold hysteresis
	cwHistS    = 3.0 // the levels are judged over this much history
	cwNoisePct = 0.30
	cwSigPct   = 0.97
	cwMinDitS  = 0.024
	cwMaxDitS  = 0.240
)

// NewCWDecoder returns a decoder for audio at rate Hz, starting at wpm.
func NewCWDecoder(rate, wpm int) *CWDecoder {
	d := NewCWLevelDecoder(cwBlockS, wpm)
	d.rate, d.block = rate, max(1, int(float64(rate)*cwBlockS))
	return d
}

// NewCWLevelDecoder returns a decoder fed tone levels (dB, FeedLevels), one
// every blockS seconds, starting at wpm.
func NewCWLevelDecoder(blockS float64, wpm int) *CWDecoder {
	d := &CWDecoder{blockS: blockS, sig: -200, noise: -200}
	d.dit = cwDitSeconds(wpm) / blockS
	d.charDone, d.wordDone = true, true
	return d
}

func cwDitSeconds(wpm int) float64 { return 1.2 / float64(max(wpm, 1)) }

// WPM is the speed the decoder follows.
func (d *CWDecoder) WPM() int { return int(math.Round(1.2 / (d.dit * d.blockS))) }

// SNRDb is the tracked signal over noise level.
func (d *CWDecoder) SNRDb() float64 { return d.sig - d.noise }

// Feed decodes audio with the tone at pitchHz and returns the text found.
func (d *CWDecoder) Feed(samples []float32, pitchHz float64) string {
	d.out.Reset()
	for _, v := range samples {
		d.buf = append(d.buf, float64(v))
		if len(d.buf) == 2*d.block {
			d.step(10 * math.Log10(goertzelPower(d.buf, pitchHz, float64(d.rate))+1e-20))
			d.buf = append(d.buf[:0], d.buf[d.block:]...)
		}
	}
	return d.out.String()
}

// FeedLevels decodes tone levels (dB, one per block) and returns the text found.
func (d *CWDecoder) FeedLevels(levels []float32) string {
	d.out.Reset()
	for _, v := range levels {
		d.step(float64(v))
	}
	return d.out.String()
}

// Reset forgets the keying in progress (retune, mode change, own TX).
func (d *CWDecoder) Reset() {
	d.buf = d.buf[:0]
	d.sig, d.noise, d.histN, d.pending = -200, -200, 0, 0
	d.marks = d.marks[:0]
	d.down, d.run = false, 0
	d.symbols.Reset()
	d.charDone, d.wordDone = true, true
}

func goertzelPower(x []float64, f, rate float64) float64 {
	w := 2 * math.Pi * f / rate
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s1, s2 = v+c*s1-s2, s1
	}
	p := s1*s1 + s2*s2 - c*s1*s2
	n := float64(len(x))
	return p / (n * n)
}

func (d *CWDecoder) step(db float64) {
	// levels: percentiles of the last seconds (CW keys about half the time:
	// the 30th percentile is the noise, the 97th the tone)
	if d.hist == nil {
		d.hist = make([]float64, int(cwHistS/d.blockS))
	}
	d.hist[d.histN%len(d.hist)] = db
	d.histN++
	if d.histN%8 == 1 {
		n := min(d.histN, len(d.hist))
		d.sorted = append(d.sorted[:0], d.hist[:n]...)
		slices.Sort(d.sorted)
		d.noise = d.sorted[int(cwNoisePct*float64(n-1))]
		d.sig = d.sorted[int(cwSigPct*float64(n-1))]
	}

	thr := d.noise + 0.5*(d.sig-d.noise)
	keyed := d.sig-d.noise >= cwMinSNRDb
	on := keyed && (db > thr+cwHystDb || (d.down && db > thr-cwHystDb))
	if on == d.down {
		d.run++
		if !on {
			d.gap()
		}
		return
	}
	if d.down { // key up: the mark counts once the gap is real
		d.pending = float64(d.run)
		d.down, d.run = false, 1
		return
	}
	if d.pending > 0 { // a dip inside a mark (noise, fading): it goes on
		d.down, d.run, d.pending = true, int(d.pending)+d.run+1, 0
		return
	}
	d.down, d.run = true, 1
}

// debounce is the shortest gap that ends a mark (blocks).
func (d *CWDecoder) debounce() int { return max(2, int(0.4*d.dit)) }

// mark classifies a tone of n blocks as dot or dash and adapts the speed:
// with dots and dashes among the recent marks the boundary is their geometric
// mean and the dot length the mean of the short ones.
func (d *CWDecoder) mark(n float64) {
	if n < math.Max(2, 0.3*d.dit) {
		return // a click or a noise spike
	}
	d.marks = append(d.marks, n)
	if len(d.marks) > 12 {
		d.marks = d.marks[1:]
	}
	lo, hi := slices.Min(d.marks), slices.Max(d.marks)
	if hi > 2*lo {
		b := math.Sqrt(lo * hi)
		var sum, k float64
		for _, m := range d.marks {
			if m < b {
				sum, k = sum+m, k+1
			} else {
				sum, k = sum+m/3, k+1
			}
		}
		d.dit = sum / k
	}
	d.dit = math.Min(cwMaxDitS/d.blockS, math.Max(cwMinDitS/d.blockS, d.dit))
	if n < 2*d.dit {
		d.symbols.WriteByte('.')
	} else {
		d.symbols.WriteByte('-')
	}
	d.charDone, d.wordDone = false, false
}

// gap ends the letter after 2 dots of silence and the word after 5.
func (d *CWDecoder) gap() {
	if d.pending > 0 && d.run >= d.debounce() {
		d.mark(d.pending)
		d.pending = 0
	}
	n := float64(d.run)
	if !d.charDone && n >= 2*d.dit {
		d.flushChar()
	}
	if !d.wordDone && d.charDone && n >= 5*d.dit {
		d.out.WriteByte(' ')
		d.wordDone = true
	}
}

func (d *CWDecoder) flushChar() {
	s := d.symbols.String()
	d.symbols.Reset()
	d.charDone = true
	if s == "" {
		return
	}
	if c, ok := morseText[s]; ok {
		d.out.WriteString(c)
	} else {
		d.out.WriteByte('*') // not a Morse character: a garbled letter
	}
}

// morseText maps dots and dashes to text (letters, digits, punctuation and
// the common prosigns).
var morseText = func() map[string]string {
	m := map[string]string{
		"<AR>": ".-.-.", "<SK>": "...-.-", "<BT>": "-...-", "<KN>": "-.--.", "<AS>": ".-...",
	}
	for c, code := range map[rune]string{
		'A': ".-", 'B': "-...", 'C': "-.-.", 'D': "-..", 'E': ".", 'F': "..-.", 'G': "--.", 'H': "....",
		'I': "..", 'J': ".---", 'K': "-.-", 'L': ".-..", 'M': "--", 'N': "-.", 'O': "---", 'P': ".--.",
		'Q': "--.-", 'R': ".-.", 'S': "...", 'T': "-", 'U': "..-", 'V': "...-", 'W': ".--", 'X': "-..-",
		'Y': "-.--", 'Z': "--..", '0': "-----", '1': ".----", '2': "..---", '3': "...--", '4': "....-",
		'5': ".....", '6': "-....", '7': "--...", '8': "---..", '9': "----.", '.': ".-.-.-", ',': "--..--",
		'?': "..--..", '/': "-..-.", '-': "-....-", '\'': ".----.", ')': "-.--.-", ':': "---...",
		'@': ".--.-.", '"': ".-..-.",
	} {
		m[string(c)] = code
	}
	out := make(map[string]string, len(m))
	for text, code := range m {
		out[code] = text
	}
	return out
}()
