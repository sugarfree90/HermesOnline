// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"math/cmplx"
	"slices"
	"testing"
)

// radio.v 6'h0a: cmd_data[22] = PureSignal (C2 bit 6); ad9866.v 6'h0e:
// cmd_data[15] en_tx_gain, [14] linear, [13:8] gain (C3).
func TestPureSignalRegisters(t *testing.T) {
	k := DefaultControls()
	if cc := k.EncodeCC(RegLNA); cc[2] != 0 {
		t.Fatalf("PS bit set while off: % x", cc)
	}
	if cc := k.EncodeCC(RegTxLNA); cc != (CC{RegTxLNA << 1, 0, 0, 0, 0}) {
		t.Fatalf("0x0e while PS off must leave en_tx_gain 0: % x", cc)
	}
	if !slices.Contains(k.Carousel(nil), RegTxLNA) {
		t.Fatal("0x0e not in the C&C carousel")
	}
	k.PureSignal, k.TxLNAGainDB = true, -12
	cc := k.EncodeCC(RegLNA)
	if cc[0] != 0x14 || cc[2] != 0x40 || cc[4] != LNAByte(k.LNAGainDB) {
		t.Fatalf("0x0a with PS: % x", cc)
	}
	cc = k.EncodeCC(RegTxLNA)
	if cc[0] != 0x1C || cc[3] != 0xC0 { // C0=0x0E (addr) C3=0xC0 = -12 dB
		t.Fatalf("0x0e with PS at -12 dB: % x", cc)
	}
	k.TxLNAGainDB = 6
	if cc = k.EncodeCC(RegTxLNA); cc[3] != 0xC0|18 {
		t.Fatalf("0x0e at +6 dB: % x", cc)
	}
	// simulator side decodes both
	var d Controls
	d.DecodeCC(k.EncodeCC(RegLNA))
	d.DecodeCC(k.EncodeCC(RegTxLNA))
	if !d.PureSignal || d.TxLNAGainDB != 6 {
		t.Fatalf("decoded PS %v tx gain %d", d.PureSignal, d.TxLNAGainDB)
	}
	k.PureSignal = false
	d.DecodeCC(k.EncodeCC(RegLNA))
	if d.PureSignal {
		t.Fatal("PS bit not cleared")
	}
	// 4 receivers: 19 samples per subframe (26-byte slots), 38 per packet
	if SamplesPerPacket(4) != 38 {
		t.Fatalf("4-DDC samples per packet %d", SamplesPerPacket(4))
	}
}

// The simulated DAC path interpolates the 48 kHz TX stream to the RX rate.
func TestPSDACInterpolation(t *testing.T) {
	d := psDAC{buf: []float64{1, 0, 0, 1}}
	step := 0.25 // 48 kHz -> 192 kHz
	var got []complex128
	for i := 0; i < 8; i++ {
		got = append(got, d.next(step))
	}
	// one TX sample period of latency, then a linear ramp between samples
	want := []complex128{0, 0, 0, 0, 0.25, 0.5, 0.75, 1}
	for i := range want {
		if cmplxAbs(got[i]-want[i]) > 1e-12 {
			t.Fatalf("sample %d = %v, want %v (all %v)", i, got[i], want[i], got)
		}
	}
	if y := simPA(1); cmplxAbs(y) < 0.79 || cmplxAbs(y) > 0.81 {
		t.Fatalf("PA compression at full drive: |%v|", y)
	}
}

func cmplxAbs(c complex128) float64 { return cmplx.Abs(c) }
