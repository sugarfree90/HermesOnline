// SPDX-License-Identifier: GPL-2.0-or-later

package rtc

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/opus"
)

func TestSpectrumPackRoundTrip(t *testing.T) {
	f := &dsp.SpectrumFrame{Seq: 0xBEEF, CenterHz: 14_074_123.5, SpanHz: 176640, NoiseFloorDbm: -131.5,
		MinDb: -145, MaxDb: -25, TX: true, Pan: make([]uint8, 1024), Wf: make([]uint8, 1024)}
	for i := range f.Pan {
		f.Pan[i], f.Wf[i] = uint8(i), uint8(255-i)
	}
	b := PackSpectrum(nil, f, true, true)
	if len(b) != 32+2*1024 {
		t.Fatalf("frame %d bytes, want 2080", len(b))
	}
	h, pan, wf, err := ParseSpectrum(b)
	if err != nil {
		t.Fatal(err)
	}
	if h.Seq != 0xBEEF || h.CenterHz != f.CenterHz || h.SpanHz != 176640 || h.NoiseFloorDbm != -131.5 ||
		h.MinDb != -145 || h.MaxDb != -25 || h.Width != 1024 || h.Flags != FlagPan|FlagWF|FlagTX {
		t.Fatalf("header %+v", h)
	}
	if pan[5] != 5 || wf[5] != 250 {
		t.Fatal("payload mismatch")
	}
	if b[0] != 0xEF || b[1] != 0xBE || b[2] != 0x53 || b[3] != 0x48 {
		t.Fatalf("magic_seq bytes % x", b[:4])
	}

	ifFrame := &dsp.SpectrumFrame{Seq: 42, CenterHz: 7_100_000, SpanHz: 9000, NoiseFloorDbm: -115,
		MinDb: -145, MaxDb: 5, IF: true, Pan: make([]uint8, 384)}
	ifFrame.Pan[100] = 200
	ib := PackSpectrum(nil, ifFrame, true, false)
	ih, ipan, iwf, err := ParseSpectrum(ib)
	if err != nil {
		t.Fatal(err)
	}
	if ih.Flags != FlagPan|FlagIF || ih.Width != 384 || ih.SpanHz != 9000 || iwf != nil || ipan[100] != 200 {
		t.Fatalf("bad IF frame: %+v", ih)
	}

	// Regression: when f.Wf is nil (waterfall held while retuning), FlagWF must
	// never be set and stale dst buffer bytes must never be sent.
	noWf := &dsp.SpectrumFrame{Seq: 99, CenterHz: 7_165_000, SpanHz: 184320, Pan: make([]uint8, 1024)}
	noWf.Pan[10] = 77
	nb := PackSpectrum(b, noWf, true, true)
	nh, npan, nwf, err := ParseSpectrum(nb)
	if err != nil {
		t.Fatal(err)
	}
	if nh.Flags&FlagWF != 0 || nwf != nil || npan[10] != 77 {
		t.Fatalf("nil Wf frame leaked waterfall flag/data: flags=%#x wf=%d", nh.Flags, len(nwf))
	}
}

func TestJitterBufferReorderAndLoss(t *testing.T) {
	j := NewJitterBuffer()
	now := time.Now()
	// Packets 0..9 arrive one per 20 ms tick with 3 and 4 swapped and 6
	// missing; playout pops once per tick.
	order := []uint16{0, 1, 2, 4, 3, 5, 7, 8, 9}
	var got []int
	for tick := 0; tick < 14; tick++ {
		if tick < len(order) {
			s := order[tick]
			j.Push(100+s, uint32(s)*960, []byte{byte(s)}, now.Add(time.Duration(tick)*20*time.Millisecond))
		}
		p, ok, lost := j.Pop()
		switch {
		case ok:
			got = append(got, int(p[0]))
		case lost:
			got = append(got, -1)
		}
	}
	want := []int{0, 1, 2, 3, 4, 5, -1, 7, 8, 9}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	if d := j.Target(); d < 60*time.Millisecond || d > 120*time.Millisecond {
		t.Fatalf("target %v outside 60..120 ms", d)
	}
}

func TestJitterBufferAdaptsToJitter(t *testing.T) {
	j := NewJitterBuffer()
	now := time.Now()
	for i := 0; i < 200; i++ {
		jit := time.Duration((i%2)*60) * time.Millisecond // ±60 ms arrival jitter
		j.Push(uint16(i), uint32(i)*960, []byte{1}, now.Add(time.Duration(i)*20*time.Millisecond+jit))
		j.Pop()
	}
	if d := j.Target(); d != 120*time.Millisecond {
		t.Fatalf("target %v under heavy jitter, want the 120 ms cap", d)
	}
}

func goertzel(x []float32, f float64) float64 {
	w := 2 * math.Pi * f / 48000
	c := 2 * math.Cos(w)
	var s1, s2 float64
	for _, v := range x {
		s0 := float64(v) + c*s1 - s2
		s2, s1 = s1, s0
	}
	return (s1*s1 + s2*s2 - c*s1*s2) / float64(len(x)*len(x))
}

func ms(x []float32) float64 {
	var s float64
	for _, v := range x {
		s += float64(v) * float64(v)
	}
	return s / float64(max(1, len(x)))
}

// TestLoopback connects a pion "browser" to the server over localhost:
// RX audio (1 kHz) arrives as Opus, the browser mic (700 Hz) reaches the
// Mic callback, and a spectrum frame arrives intact over the unreliable
// DataChannel.
func TestLoopback(t *testing.T) {
	audio := dsp.NewFloatRing(48000 * dsp.AudioChannels)
	specCh := make(chan *dsp.SpectrumFrame, 4)
	var micMu sync.Mutex
	var micPCM []float32
	srv, err := NewServer(Config{UDPPort: -1, ListenIP: "127.0.0.1", Loopback: true, Logf: t.Logf},
		Deps{Audio: audio, Spectrum: specCh, Mic: func(id string, pcm []float32) {
			if id != "op-1" {
				t.Errorf("mic from %q", id)
			}
			micMu.Lock()
			micPCM = append(micPCM, pcm...)
			micMu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go srv.Run(ctx)
	t.Logf("ICE UDP mux on %s", srv.UDPAddr())

	// --- browser side ---
	m := &webrtc.MediaEngine{}
	if err := m.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	ordered, retr, neg, id := false, uint16(0), true, uint16(SpectrumChannelID)
	dc, err := pc.CreateDataChannel("spectrum", &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retr, Negotiated: &neg, ID: &id})
	if err != nil {
		t.Fatal(err)
	}
	gotSpec := make(chan []byte, 8)
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		select {
		case gotSpec <- append([]byte(nil), msg.Data...):
		default:
		}
	})
	mic, err := webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", "browser")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTrack(mic); err != nil {
		t.Fatal(err)
	}
	var rxMu sync.Mutex
	var rxPCM []float32
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		dec, err := opus.NewDecoder(48000, 2) // RX audio is stereo
		if err != nil {
			t.Error(err)
			return
		}
		defer dec.Close()
		buf := make([]float32, 2*5760)
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			n, err := dec.Decode(p.Payload, buf, false)
			if err == nil {
				rxMu.Lock()
				rxPCM = append(rxPCM, buf[:2*n]...) // interleaved L, R
				rxMu.Unlock()
			}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	g := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-g
	sess, answer, err := srv.Offer(ctx, OfferRequest{SDP: pc.LocalDescription().SDP, Type: "offer", ClientID: "op-1", TargetFPS: 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(answer); err != nil {
		t.Fatal(err)
	}
	if srv.Sessions() != 1 {
		t.Fatalf("%d sessions", srv.Sessions())
	}

	// Feed RX audio (1 kHz) into the server and mic audio (700 Hz) from the
	// browser for 2 s; push a spectrum frame every 33 ms.
	enc, _ := opus.NewEncoder(48000, 1, opus.AppVoIP)
	defer enc.Close()
	frame := make([]float32, dsp.AudioFrameLen) // L = 1 kHz (RX1), R = 1.5 kHz (RX2)
	micFrame := make([]float32, 960)
	pkt := make([]byte, 1500)
	sent := &dsp.SpectrumFrame{CenterHz: 7_074_000, SpanHz: 176640, NoiseFloorDbm: -128.25, MinDb: -145, MaxDb: -25,
		Pan: make([]uint8, 1024), Wf: make([]uint8, 1024)}
	for i := range sent.Pan {
		sent.Pan[i], sent.Wf[i] = uint8(i%200), uint8(i%100)
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var ph, ph2, mph float64
	for k := 0; k < 100; k++ {
		<-tick.C
		for i := range micFrame {
			frame[2*i] = float32(0.3 * math.Sin(ph))
			frame[2*i+1] = float32(0.3 * math.Sin(ph2))
			ph += 2 * math.Pi * 1000 / 48000
			ph2 += 2 * math.Pi * 1500 / 48000
			micFrame[i] = float32(0.3 * math.Sin(mph))
			mph += 2 * math.Pi * 700 / 48000
		}
		audio.Push(frame)
		if n, err := enc.Encode(micFrame, pkt); err == nil {
			_ = mic.WriteSample(media.Sample{Data: append([]byte(nil), pkt[:n]...), Duration: 20 * time.Millisecond})
		}
		if k%2 == 0 {
			f := *sent
			f.Seq = uint16(k)
			specCh <- &f
		}
	}
	time.Sleep(200 * time.Millisecond)

	// RX audio
	rxMu.Lock()
	rx := append([]float32(nil), rxPCM...)
	rxMu.Unlock()
	if len(rx) < 2*48000 {
		t.Fatalf("browser decoded only %d stereo samples of RX audio in 2 s", len(rx)/2)
	}
	var left, right []float32
	for i := len(rx) / 2 &^ 1; i+1 < len(rx); i += 2 {
		left, right = append(left, rx[i]), append(right, rx[i+1])
	}
	purity := 10 * math.Log10(2*goertzel(left, 1000)/ms(left))
	purityR := 10 * math.Log10(2*goertzel(right, 1500)/ms(right))
	cross := 10 * math.Log10(goertzel(left, 1500)/goertzel(left, 1000))
	t.Logf("browser RX audio: %d stereo samples; L: 1 kHz holds %.1f dB, R: 1.5 kHz holds %.1f dB, R->L crosstalk %.1f dB",
		len(rx)/2, purity, purityR, cross)
	if purity < -1 || purityR < -1 {
		t.Errorf("RX audio channels are not clean tones (L %.1f dB, R %.1f dB)", purity, purityR)
	}
	if cross > -30 {
		t.Errorf("stereo channels mixed: crosstalk %.1f dB", cross)
	}

	// Mic → server via jitter buffer
	micMu.Lock()
	mc := append([]float32(nil), micPCM...)
	micMu.Unlock()
	if len(mc) < 48000*3/4 {
		t.Fatalf("server got only %d mic samples", len(mc))
	}
	mtail := mc[len(mc)/2:]
	mp := 10 * math.Log10(2*goertzel(mtail, 700)/ms(mtail))
	jb := sess.JitterBuffer()
	t.Logf("server mic: %d samples, 700 Hz holds %.1f dB; jitter target %v, lost %d late %d underruns %d",
		len(mc), mp, jb.Target(), jb.Lost, jb.Late, jb.Underruns)
	if mp < -1 {
		t.Errorf("mic audio is not a clean 700 Hz tone (%.1f dB)", mp)
	}

	// Spectrum
	var msg []byte
	select {
	case msg = <-gotSpec:
	case <-time.After(time.Second):
		t.Fatal("no spectrum frame received")
	}
	h, pan, wf, err := ParseSpectrum(msg)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("spectrum: %d bytes, header %+v; sent %d skipped %d", len(msg), h, sess.SpectrumSent.Load(), sess.SpectrumSkipped.Load())
	if h.CenterHz != 7_074_000 || h.SpanHz != 176640 || h.NoiseFloorDbm != -128.25 || h.MinDb != -145 || h.MaxDb != -25 ||
		h.Width != 1024 || h.Flags != FlagPan|FlagWF || h.Seq%2 != 0 || len(msg) != 2080 {
		t.Errorf("bad header %+v (%d bytes)", h, len(msg))
	}
	if pan[199] != 199 || wf[99] != 99 {
		t.Error("spectrum payload mismatch")
	}
	sess.Close()
	if srv.Sessions() != 0 {
		t.Fatal("session not removed")
	}
}
