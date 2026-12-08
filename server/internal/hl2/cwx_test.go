// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"testing"
	"time"
)

func TestCWXRegisters(t *testing.T) {
	k := DefaultControls()
	if cc := k.EncodeCC(RegCWX); cc[0] != 0x1E || cc[1] != 0 {
		t.Fatalf("CWX off: % x", cc)
	}
	k.CWX, k.CWHangMs = true, 301
	cc := k.EncodeCC(RegCWX)
	if cc[0] != 0x1E || cc[1] != 0x01 {
		t.Fatalf("CWX on: % x", cc)
	}
	h := k.EncodeCC(RegCWHang)
	if h[0] != 0x20 || h[1] != 301>>2 || h[2] != 301&3 {
		t.Fatalf("hang: % x", h)
	}
	var d Controls
	d.DecodeCC(cc)
	d.DecodeCC(h)
	if !d.CWX || d.CWHangMs != 301 {
		t.Fatalf("decoded %+v", d)
	}
	var car []byte
	car = k.Carousel(car)
	has := map[byte]bool{}
	for _, a := range car {
		has[a] = true
	}
	if !has[RegCWX] || !has[RegCWHang] {
		t.Fatalf("carousel %v lacks the CWX registers", car)
	}
}

// Audio must never key the FPGA's CWX input: I[0] and I[3] are cleared.
func TestEP2MasksCWXBits(t *testing.T) {
	var pkt [PacketSize]byte
	iq := make([]float64, 2*TxSamplesPerPkt)
	for i := range iq {
		iq[i] = float64(int16(0x0F09+i)) / 32767 // odd values with bit 3 set
	}
	BuildEP2(pkt[:], 1, CC{}, CC{}, iq, 1)
	var f EP2Frame
	if err := ParseEP2(pkt[:], &f); err != nil {
		t.Fatal(err)
	}
	for i, v := range f.RawI {
		if v&(CWXKeyBit|CWXHoldBit) != 0 {
			t.Fatalf("sample %d I=%#x carries CWX bits", i, v)
		}
	}
	var keys [TxSamplesPerPkt]byte
	keys[3] = CWXKeyBit | CWXHoldBit
	keys[4] = CWXHoldBit
	BuildEP2Keys(pkt[:], 2, CC{}, CC{}, &keys)
	_ = ParseEP2(pkt[:], &f)
	if f.RawI[3] != 0x09 || f.RawI[4] != 0x08 || f.RawI[5] != 0 || f.IQ[7] != 0 {
		t.Fatalf("key frame I %v", f.RawI[:6])
	}
}

// Simulator only: the key stream reaches the simulated FPGA sample-exact.
func TestCWXSim(t *testing.T) {
	sim := startSim(t)
	k := DefaultControls()
	k.SampleRate = 48000
	c := startClient(t, sim, k, nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	if err := c.CWXQueue([]CWElement{{Down: true, N: 100}}); err != ErrCWXOff {
		t.Fatalf("queue while disarmed: %v", err)
	}
	c.SetCWX(true, 50)
	els := []CWElement{{Down: true, N: 4800}, {N: 2400}, {Down: true, N: 9600}}
	if err := c.CWXQueue(els); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "CW transmitting", 2*time.Second, sim.CWXTransmitting)
	waitFor(t, "key stream sent", 3*time.Second, func() bool { return c.CWXPending() == 0 })
	waitFor(t, "CW hang over", 2*time.Second, func() bool { return !sim.CWXTransmitting() })
	e := sim.CWXEdges()
	t.Logf("edges %+v", e)
	if len(e) != 4 || !e[0].Down || e[1].Down || !e[2].Down || e[3].Down {
		t.Fatalf("edges %+v", e)
	}
	if d := []int64{e[1].At - e[0].At, e[2].At - e[1].At, e[3].At - e[2].At}; d[0] != 4800 || d[1] != 2400 || d[2] != 9600 {
		t.Fatalf("element lengths %v, want [4800 2400 9600]", d)
	}
	if st := c.Stats(); st.TxUnderruns != 0 || sim.Stats().EP2SeqErrors != 0 {
		t.Errorf("underruns %d seq errors %d", st.TxUnderruns, sim.Stats().EP2SeqErrors)
	}
	// disarm mid-message: the stream stops at once
	_ = c.CWXQueue([]CWElement{{Down: true, N: 48000}})
	waitFor(t, "keyed again", 2*time.Second, sim.CWXTransmitting)
	c.SetCWX(false, 0)
	if c.CWXPending() != 0 {
		t.Fatal("queue kept after disarm")
	}
	waitFor(t, "key released", time.Second, func() bool { return !sim.CWXTransmitting() })
	if c.Controls().CWX {
		t.Fatal("latch still armed")
	}
}
