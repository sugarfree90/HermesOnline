// SPDX-License-Identifier: GPL-2.0-or-later

package cat

import "strings"

// Hamlib rmode_t bits (for \dump_state).
const (
	modeAM     = 1 << 0
	modeCW     = 1 << 1
	modeUSB    = 1 << 2
	modeLSB    = 1 << 3
	modeRTTY   = 1 << 4
	modeFM     = 1 << 5
	modeCWR    = 1 << 7
	modePKTLSB = 1 << 10
	modePKTUSB = 1 << 11
	modeSAM    = 1 << 16
	modeDSB    = 1 << 19
)

var toHamlib = map[string]string{
	"USB": "USB", "LSB": "LSB", "CWU": "CW", "CWL": "CWR", "AM": "AM", "SAM": "SAM",
	"FM": "FM", "DIGU": "PKTUSB", "DIGL": "PKTLSB", "DSB": "DSB",
}

var fromHamlib = map[string]string{
	"USB": "USB", "LSB": "LSB", "CW": "CWU", "CWR": "CWL", "AM": "AM", "SAM": "SAM", "AMS": "SAM",
	"FM": "FM", "PKTUSB": "DIGU", "PKTLSB": "DIGL", "DSB": "DSB",
	// digital programs sometimes ask for these
	"RTTY": "DIGL", "RTTYR": "DIGU", "PKTFM": "FM",
}

// HamlibMode maps a station mode to its Hamlib name.
func HamlibMode(m string) string {
	if h, ok := toHamlib[strings.ToUpper(m)]; ok {
		return h
	}
	return "USB"
}

// StationMode maps a Hamlib mode name to the station's mode.
func StationMode(h string) (string, bool) {
	m, ok := fromHamlib[strings.ToUpper(h)]
	return m, ok
}

// FilterForWidth returns the signed baseband passband of width pb Hz for
// a mode (SSB/digital start at 100 Hz, CW centred on the pitch, AM/FM
// symmetric), as the cockpit presets do.
func FilterForWidth(mode string, pb, cwPitch float64) (low, high float64) {
	if cwPitch <= 0 {
		cwPitch = 600
	}
	switch mode {
	case "USB", "DIGU":
		return 100, 100 + pb
	case "LSB", "DIGL":
		return -100 - pb, -100
	case "CWU":
		return cwPitch - pb/2, cwPitch + pb/2
	case "CWL":
		return -cwPitch - pb/2, -cwPitch + pb/2
	default:
		return -pb / 2, pb / 2
	}
}
