// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"encoding/binary"
	"math"
	"net/netip"
	"testing"
	"time"
)

// --- pure functions ---------------------------------------------------------

func TestSamplesPerPacket(t *testing.T) {
	for nrx, want := range map[int]int{1: 126, 2: 72, 3: 50, 4: 38} {
		if got := SamplesPerPacket(nrx); got != want {
			t.Errorf("SamplesPerPacket(%d) = %d, want %d", nrx, got, want)
		}
	}
}

func TestComputeDrive(t *testing.T) {
	cases := []struct {
		power     float64
		wantLevel int
	}{{0, 0}, {0.1, 0}, {0.5, 9}, {1.0, 15}}
	for _, c := range cases {
		lvl, scale := ComputeDrive(c.power)
		if lvl != c.wantLevel {
			t.Errorf("ComputeDrive(%v) level = %d, want %d", c.power, lvl, c.wantLevel)
		}
		if scale < 0 || scale > 1 {
			t.Errorf("ComputeDrive(%v) iqScale = %v out of [0,1]", c.power, scale)
		}
		// Overall amplitude must equal sqrt(power) exactly.
		if got, want := StepGain(lvl)*scale, math.Sqrt(c.power); math.Abs(got-want) > 1e-9 {
			t.Errorf("ComputeDrive(%v): amplitude %v, want %v", c.power, got, want)
		}
		t.Logf("ComputeDrive(%.1f) = level %2d (%.2f dB), iqScale %.4f", c.power, lvl, 20*math.Log10(StepGain(lvl)), scale)
	}
	if _, s := ComputeDrive(0); s != 0 {
		t.Fatal("power 0 must mute the IQ (drive code 0 still radiates)")
	}
	if l, s := ComputeDrive(math.NaN()); l != 0 || s != 0 {
		t.Fatal("NaN power must mute")
	}
}

func TestLNAAndN2ADR(t *testing.T) {
	if b := LNAByte(0); b != 0x4C {
		t.Errorf("LNAByte(0) = %#x, want 0x4C", b)
	}
	if b := LNAByte(100); LNAGainFromByte(b) != 48 {
		t.Errorf("LNA clamp high: %#x", b)
	}
	if b := LNAByte(-50); LNAGainFromByte(b) != -12 {
		t.Errorf("LNA clamp low: %#x", b)
	}
	for hz, want := range map[uint32]byte{1_840_000: 0x01, 3_700_000: 0x42, 7_100_000: 0x44, 14_200_000: 0x48, 21_200_000: 0x50, 28_500_000: 0x60, 50_100_000: 0} {
		if got := N2ADRMask(hz, true); got != want {
			t.Errorf("N2ADRMask(%d) = %#x, want %#x", hz, got, want)
		}
	}
	if got := N2ADRMask(7_100_000, false); got != 0x04 {
		t.Errorf("N2ADRMask without HPF = %#x, want 0x04", got)
	}
}

func TestControlsEncodeDecodeRoundTrip(t *testing.T) {
	k := DefaultControls()
	k.SampleRate, k.NumRx = 384000, 2
	k.RxFreqHz[0], k.RxFreqHz[1], k.TxFreqHz = 14_200_000, 7_074_000, 14_201_000
	k.MOX, k.DriveLevel, k.PAEnabled, k.LNAGainDB = true, 9, true, 30
	k.PTTHangMs, k.TxLatencyMs = 6, 20
	var got Controls
	var carousel []byte
	for _, a := range k.Carousel(carousel) {
		cc := k.EncodeCC(a)
		if a == RegConfig && cc[4]&0x04 == 0 {
			t.Fatal("duplex bit C4[2] must always be set")
		}
		got.DecodeCC(cc)
	}
	if got.SampleRate != 384000 || got.NumRx != 2 || got.RxFreqHz[0] != 14_200_000 || got.RxFreqHz[1] != 7_074_000 ||
		got.TxFreqHz != 14_201_000 || !got.MOX || got.DriveLevel != 9 || !got.PAEnabled || got.LNAGainDB != 30 ||
		got.PTTHangMs != 6 || got.TxLatencyMs != 20 {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, k)
	}
}

// buildTestEP6 builds an EP6 packet with the given status words and a ramp.
func buildTestEP6(seq uint32, nrx int, cc0, cc1 CC) []byte {
	pkt := make([]byte, PacketSize)
	pkt[0], pkt[1], pkt[2], pkt[3] = 0xEF, 0xFE, 0x01, EP6
	binary.BigEndian.PutUint32(pkt[4:], seq)
	spr, stride := SamplesPerSubframe(nrx), 6*nrx+2
	n := 0
	for s, cc := range [2]CC{cc0, cc1} {
		b := pkt[8+s*SubframeSize:]
		b[0], b[1], b[2] = 0x7F, 0x7F, 0x7F
		copy(b[3:8], cc[:])
		for i := 0; i < spr; i++ {
			rec := b[8+i*stride:]
			for r := 0; r < nrx; r++ {
				put24(rec[6*r:], float64(n)/1000+float64(r)/10)
				put24(rec[6*r+3:], -float64(n)/1000)
			}
			n++
		}
	}
	return pkt
}

func TestParseEP6BothSubframes(t *testing.T) {
	cal := DefaultCalibration()
	src := Telemetry{TxAllow: true, ADCClip: true, TxFifoMs: 10, TxFifoRecovery: true, FirmwareMajor: 74,
		TempRaw: RawForTempC(42.5), FwdRaw: cal.RawForWatts(4.0), RevRaw: cal.RawForWatts(0.36), BiasRaw: RawForPACurrentA(0.8)}
	var f EP6Frame
	dec := NewTelemetryDecoder(cal)

	// Packet A: addr1 (temp, fwd) in subframe 0, addr2 (rev, bias) in
	// subframe 1. A last-wins parser would lose the forward power.
	pa := buildTestEP6(7, 1, StatusCC(1, &src), StatusCC(2, &src))
	if err := ParseEP6(pa, 1, &f); err != nil {
		t.Fatal(err)
	}
	if f.Seq != 7 || f.N != 126 {
		t.Fatalf("seq %d N %d", f.Seq, f.N)
	}
	if got := f.IQ[0][2*125]; math.Abs(got-0.125) > 1e-6 {
		t.Fatalf("sample 125 I = %v, want 0.125 (both subframes decoded)", got)
	}
	dec.Apply(f.CC[0])
	dec.Apply(f.CC[1])
	tm := dec.T
	if math.Abs(tm.TempC-42.5) > 0.1 {
		t.Errorf("TempC = %.2f, want 42.5", tm.TempC)
	}
	if math.Abs(tm.FwdW-4.0) > 0.05 || math.Abs(tm.RevW-0.36) > 0.02 {
		t.Errorf("Fwd %.3f W Rev %.3f W, want 4.0 / 0.36", tm.FwdW, tm.RevW)
	}
	if math.Abs(tm.PACurrentA-0.8) > 0.01 {
		t.Errorf("PA current %.3f A, want 0.8", tm.PACurrentA)
	}

	// Packet B: addr0 (clip, FIFO) and addr3 (unused).
	pb := buildTestEP6(8, 1, StatusCC(0, &src), StatusCC(3, &src))
	if err := ParseEP6(pb, 1, &f); err != nil {
		t.Fatal(err)
	}
	dec.Apply(f.CC[0])
	dec.Apply(f.CC[1])
	tm = dec.T
	if !tm.ADCClip || !tm.TxAllow || !tm.TxFifoRecovery || math.Abs(tm.TxFifoMs-10) > 0.7 || tm.FirmwareMajor != 74 {
		t.Errorf("addr0 decode: %+v", tm)
	}

	// SWR on the EMA-smoothed powers: 4 W fwd / 0.36 W rev -> G = 0.3 -> 1.857.
	for i := 0; i < 200; i++ {
		dec.Apply(StatusCC(1, &src))
		dec.Apply(StatusCC(2, &src))
	}
	if want := (1 + 0.3) / (1 - 0.3); math.Abs(dec.T.SWR-want) > 0.05 {
		t.Errorf("SWR = %.3f, want %.3f", dec.T.SWR, want)
	}
	// Below 0.25 W forward power the SWR is reported as 1.0.
	low := src
	low.FwdRaw, low.RevRaw = cal.RawForWatts(0.1), cal.RawForWatts(0.08)
	for i := 0; i < 200; i++ {
		dec.Apply(StatusCC(1, &low))
		dec.Apply(StatusCC(2, &low))
	}
	if dec.T.SWR != 1 {
		t.Errorf("SWR at 0.1 W = %.3f, want 1.0", dec.T.SWR)
	}
}

func TestParseEP6MultiRx(t *testing.T) {
	var f EP6Frame
	pkt := buildTestEP6(1, 4, CC{}, CC{})
	if err := ParseEP6(pkt, 4, &f); err != nil {
		t.Fatal(err)
	}
	if f.N != 38 {
		t.Fatalf("N = %d, want 38", f.N)
	}
	for r := 0; r < 4; r++ {
		if got, want := f.IQ[r][2*5], 5.0/1000+float64(r)/10; math.Abs(got-want) > 1e-6 {
			t.Errorf("rx%d sample 5 = %v, want %v", r, got, want)
		}
	}
}

func TestBuildParseEP2(t *testing.T) {
	iq := make([]float64, 2*TxSamplesPerPkt)
	for i := range iq {
		iq[i] = 0.5
	}
	pkt := make([]byte, PacketSize)
	k := DefaultControls()
	BuildEP2(pkt, 41, k.EncodeCC(RegConfig), k.EncodeCC(RegDrive), iq, 0.5)
	var f EP2Frame
	if err := ParseEP2(pkt, &f); err != nil {
		t.Fatal(err)
	}
	if f.Seq != 41 || math.Abs(f.IQ[251]-0.25) > 1e-3 {
		t.Fatalf("seq %d last Q %v", f.Seq, f.IQ[251])
	}
	BuildEP2(pkt, 42, CC{}, CC{}, iq, 0) // scale 0 must emit silence
	_ = ParseEP2(pkt, &f)
	for i, v := range f.IQ {
		if v != 0 {
			t.Fatalf("sample %d = %v with scale 0", i, v)
		}
	}
}

func TestIQRingDropOldest(t *testing.T) {
	q := NewIQRing(4)
	q.Push([]float64{1, 1, 2, 2, 3, 3})
	q.Push([]float64{4, 4, 5, 5, 6, 6}) // overflows by 2: drops samples 1, 2
	if q.Dropped() != 2 || q.Len() != 4 {
		t.Fatalf("dropped %d len %d", q.Dropped(), q.Len())
	}
	dst := make([]float64, 8)
	if !q.PopExact(dst) {
		t.Fatal("PopExact failed")
	}
	if dst[0] != 3 || dst[6] != 6 {
		t.Fatalf("got %v, want oldest kept = 3..6", dst)
	}
	if q.PopExact(dst[:2]) {
		t.Fatal("PopExact on empty ring succeeded")
	}
	q.Push(make([]float64, 20)) // larger than capacity
	if q.Len() != 4 {
		t.Fatalf("len %d after oversize push", q.Len())
	}
}

// --- zero allocation on the hot path -----------------------------------------

func TestRxHotPathZeroAlloc(t *testing.T) {
	pkt := buildTestEP6(1, 1, StatusCC(1, &Telemetry{}), StatusCC(2, &Telemetry{}))
	var f EP6Frame
	dec := NewTelemetryDecoder(DefaultCalibration())
	ring := NewIQRing(1 << 14)
	allocs := testing.AllocsPerRun(1000, func() {
		_ = ParseEP6(pkt, 1, &f)
		dec.Apply(f.CC[0])
		dec.Apply(f.CC[1])
		ring.Push(f.IQ[0][:2*f.N])
	})
	if allocs != 0 {
		t.Fatalf("RX hot path allocates %.1f times per packet, want 0", allocs)
	}
}

func BenchmarkParseEP6(b *testing.B) {
	pkt := buildTestEP6(1, 1, CC{}, CC{})
	var f EP6Frame
	b.ReportAllocs()
	b.SetBytes(PacketSize)
	for i := 0; i < b.N; i++ {
		if err := ParseEP6(pkt, 1, &f); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRxHotPath(b *testing.B) {
	pkt := buildTestEP6(1, 1, StatusCC(1, &Telemetry{}), StatusCC(2, &Telemetry{}))
	var f EP6Frame
	dec := NewTelemetryDecoder(DefaultCalibration())
	ring := NewIQRing(1 << 14)
	b.ReportAllocs()
	b.SetBytes(PacketSize)
	for i := 0; i < b.N; i++ {
		_ = ParseEP6(pkt, 1, &f)
		dec.Apply(f.CC[0])
		dec.Apply(f.CC[1])
		ring.Push(f.IQ[0][:2*f.N])
	}
}

func BenchmarkBuildEP2(b *testing.B) {
	pkt := make([]byte, PacketSize)
	iq := make([]float64, 2*TxSamplesPerPkt)
	k := DefaultControls()
	cc0, cc1 := k.EncodeCC(RegConfig), k.EncodeCC(RegTxFreq)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		BuildEP2(pkt, uint32(i), cc0, cc1, iq, 1)
	}
}

// --- against the simulator ---------------------------------------------------

func startSim(t *testing.T) *Simulator {
	t.Helper()
	sim, err := NewSimulator(SimConfig{})
	if err != nil {
		t.Fatal(err)
	}
	sim.Start(context.Background())
	t.Cleanup(func() { _ = sim.Close() })
	return sim
}

func startClient(t *testing.T, sim *Simulator, k Controls, mod func(*Config)) *Client {
	t.Helper()
	cfg := Config{Radio: sim.Addr(), Controls: k, Logf: t.Logf}
	if mod != nil {
		mod(&cfg)
	}
	c, err := NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiscoveryAgainstSimulator(t *testing.T) {
	sim := startSim(t)
	radios, err := Discover(context.Background(), DiscoveryOptions{Host: sim.Addr(), Timeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if len(radios) != 1 {
		t.Fatalf("found %d radios, want 1", len(radios))
	}
	r := radios[0]
	t.Logf("discovered: %s", r)
	if !r.IsHL2 || r.BoardID != 0x06 || r.VersionMajor != 74 || r.NumRx != 4 || r.Busy || r.Addr != sim.Addr() {
		t.Fatalf("unexpected reply: %+v", r)
	}
	if r.MAC.String() != "00:1c:c0:a2:13:37" {
		t.Fatalf("MAC %s", r.MAC)
	}
	if sim.Stats().Discoveries == 0 {
		t.Fatal("simulator saw no discovery request")
	}
}

func TestParseDiscoveryRejectsOldHermes(t *testing.T) {
	b := BuildDiscoveryReply(make([]byte, 60), Radio{BoardID: 0x06, VersionMajor: 31, MAC: make([]byte, 6)})
	r, err := ParseDiscoveryReply(b, netip.AddrPort{})
	if err != nil || r.IsHL2 {
		t.Fatalf("board 0x06 v31 must not be an HL2: %+v %v", r, err)
	}
}

func TestStreamSequenceContinuity(t *testing.T) {
	for _, rate := range []int{48000, 96000, 192000, 384000} {
		t.Run(rateName(rate), func(t *testing.T) {
			sim := startSim(t)
			k := DefaultControls()
			k.SampleRate = rate
			c := startClient(t, sim, k, nil)
			waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
			time.Sleep(400 * time.Millisecond)
			st, ss := c.Stats(), sim.Stats()
			_ = c.Close()

			spp := float64(SamplesPerPacket(1))
			t.Logf("rate %d: EP6 rx %d (sim sent %d) lost %d ooo %d | EP2 tx %d (sim got %d, seq errors %d) | restarts %d",
				rate, st.EP6Packets, ss.EP6Sent, st.EP6Lost, st.EP6OutOfOrder, st.EP2Packets, ss.EP2Packets, ss.EP2SeqErrors, st.Restarts)
			if st.EP6Lost != 0 || st.EP6OutOfOrder != 0 || st.EP6Bad != 0 {
				t.Errorf("EP6 lost %d / out of order %d / bad %d, want 0", st.EP6Lost, st.EP6OutOfOrder, st.EP6Bad)
			}
			if ss.EP2SeqErrors != 0 {
				t.Errorf("simulator saw %d EP2 sequence errors", ss.EP2SeqErrors)
			}
			if st.Restarts != 0 {
				t.Errorf("unexpected restarts: %d", st.Restarts)
			}
			// The client must take everything the simulator sent (minus a
			// few packets in flight at Close). How much the simulator manages
			// to send in 400 ms depends on host load (-race, parallel
			// packages), so only a loose floor is required of it.
			if st.EP6Packets+64 < ss.EP6Sent {
				t.Errorf("client received %d of %d EP6 packets sent", st.EP6Packets, ss.EP6Sent)
			}
			// (>= 50 ms worth of packets: at 384k under -race with all packages
			// in parallel the simulator was seen sending only ~27% of real time)
			if minEP6 := uint64(0.05 * float64(rate) / spp); st.EP6Packets < minEP6 {
				t.Errorf("only %d EP6 packets, want >= %d", st.EP6Packets, minEP6)
			}
			// RX-paced TX: EP2 count = EP6 * 126 * 48000 / (126 * rate), plus 4 priming frames.
			want := float64(st.EP6Packets)*spp*TxRate/(TxSamplesPerPkt*float64(rate)) + 4
			if math.Abs(float64(st.EP2Packets)-want) > 2 {
				t.Errorf("EP2 sent %d, want %.1f (RX-paced)", st.EP2Packets, want)
			}
		})
	}
}

func rateName(r int) string {
	switch r {
	case 48000:
		return "48k"
	case 96000:
		return "96k"
	case 192000:
		return "192k"
	}
	return "384k"
}

func TestMultiRxStream(t *testing.T) {
	sim := startSim(t)
	k := DefaultControls()
	k.SampleRate, k.NumRx = 96000, 2
	k.RxFreqHz[1] = 14_200_000
	c := startClient(t, sim, k, nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	waitFor(t, "rx1 samples", 2*time.Second, func() bool { return c.RxRing(1).Len() > 9600 })
	if sim.State().Controls.NumRx != 2 {
		t.Fatalf("simulator NumRx = %d", sim.State().Controls.NumRx)
	}
	if c.Stats().EP6Lost != 0 {
		t.Fatalf("lost %d", c.Stats().EP6Lost)
	}
}

func TestTxPathReflectedInSimulator(t *testing.T) {
	sim := startSim(t)
	sim.SetSWR(3.0)
	k := DefaultControls()
	k.SampleRate = 48000
	c := startClient(t, sim, k, nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })

	// Defaults are RX-only: no MOX, PA off, power 0.
	if s := sim.State(); s.Controls.MOX || s.Controls.PAEnabled {
		t.Fatalf("simulator keyed by default: %+v", s.Controls)
	}

	c.SetPower(1.0)
	c.SetPAEnabled(true)
	c.SetMOX(true)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { // feed a full-scale 1 kHz tone at 48 kHz
		defer close(done)
		buf := make([]float64, 2*480)
		ph := 0.0
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tk.C:
			}
			for i := 0; i < 480; i++ {
				buf[2*i], buf[2*i+1] = math.Cos(ph), math.Sin(ph)
				ph += 2 * math.Pi * 1000 / 48000
			}
			c.TxRing().Push(buf)
		}
	}()
	defer func() { close(stop); <-done }()

	waitFor(t, "TX reflected", 3*time.Second, func() bool {
		s := sim.State()
		return s.Controls.MOX && s.Controls.PAEnabled && s.Controls.DriveLevel == 15 && s.TxPeak > 0.9
	})
	waitFor(t, "forward power and SWR", 5*time.Second, func() bool {
		tm := c.Telemetry()
		return tm.FwdWAvg > 4 && math.Abs(tm.SWR-3.0) < 0.15 && tm.TxFifoMs > 10
	})
	tm := c.Telemetry()
	t.Logf("TX: fwd %.2f W rev %.2f W SWR %.2f PA %.2f A temp %.1f C fifo %.1f ms", tm.FwdWAvg, tm.RevWAvg, tm.SWR, tm.PACurrentA, tm.TempC, tm.TxFifoMs)

	c.SetMOX(false)
	waitFor(t, "unkey", 2*time.Second, func() bool { s := sim.State(); return !s.Controls.MOX && s.TxPeak == 0 })
}

func TestADCClipAndTelemetryFromSimulator(t *testing.T) {
	sim := startSim(t)
	sim.SetTempC(47)
	c := startClient(t, sim, DefaultControls(), nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	waitFor(t, "all status addresses", 2*time.Second, func() bool {
		u := c.Telemetry().Updates
		return u[0] > 10 && u[1] > 10 && u[2] > 10
	})
	if tc := c.Telemetry().TempC; tc < 40 || tc > 50 {
		t.Fatalf("TempC = %.1f, want ~47", tc)
	}
	if c.Telemetry().ADCClip {
		t.Fatal("ADC clip set without overload")
	}
	sim.SetADCClip(true)
	waitFor(t, "ADC clip", 2*time.Second, func() bool { return c.Telemetry().ADCClip })
}

func TestLNAAndVFOReachSimulator(t *testing.T) {
	sim := startSim(t)
	c := startClient(t, sim, DefaultControls(), nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	c.SetRxFreq(0, 14_200_000)
	c.SetLNAGain(-6)
	waitFor(t, "VFO/LNA", 2*time.Second, func() bool {
		s := sim.State()
		return s.Controls.RxFreqHz[0] == 14_200_000 && s.Controls.LNAGainDB == -6 && s.FilterMask == 0x48
	})
}

func TestReconnectAfterSilence(t *testing.T) {
	sim := startSim(t)
	c := startClient(t, sim, DefaultControls(), func(cfg *Config) { cfg.RxTimeout = 300 * time.Millisecond })
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	sim.Pause(true)
	waitFor(t, "restart", 3*time.Second, func() bool { return c.Stats().Restarts >= 1 })
	sim.Pause(false)
	waitFor(t, "running again", 3*time.Second, func() bool { return c.State() == StateRunning })
	before := c.Stats().EP6Packets
	waitFor(t, "packets after reconnect", 2*time.Second, func() bool { return c.Stats().EP6Packets > before+50 })
}

func TestSampleRateChangeRestarts(t *testing.T) {
	sim := startSim(t)
	c := startClient(t, sim, DefaultControls(), nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	if err := c.SetSampleRate(48000); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "48k stream", 3*time.Second, func() bool {
		return c.ActiveSampleRate() == 48000 && c.State() == StateRunning && sim.State().Controls.SampleRate == 48000
	})
}
