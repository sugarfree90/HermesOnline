// SPDX-License-Identifier: GPL-2.0-or-later

// Package rtc is the WebRTC layer: one ICE UDP mux port for every session,
// Opus 48 kHz receiver audio out, Opus microphone audio in (through an
// adaptive jitter buffer), and the unreliable, unordered binary `spectrum`
// DataChannel.
package rtc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/opus"
)

// SpectrumChannelID is the pre-negotiated DataChannel id of `spectrum`.
// The browser creates it with {negotiated: true, id: 1, ordered: false,
// maxRetransmits: 0}; no in-band DCEP open is needed.
const SpectrumChannelID = 1

// Config configures the WebRTC server.
type Config struct {
	// UDPPort is the single ICE UDP mux port (default 50000; -1 picks a
	// free port, for tests).
	UDPPort int
	// ListenIP restricts the mux sockets (default all interfaces).
	ListenIP string
	// TCP also listens for ICE-TCP on the same port number.
	TCP bool
	// NAT1To1IPs are public addresses added as extra host candidates
	// (port-forwarding from the WAN).
	NAT1To1IPs []string
	// Interfaces, when set, are the only interfaces whose addresses are
	// advertised as host candidates. Empty: every interface except
	// container/VM bridges (docker0, br-*, veth*, virbr*, ...).
	Interfaces []string
	ICEServers []webrtc.ICEServer
	// Loopback includes 127.0.0.1 candidates (tests, same-host browsers).
	Loopback bool
	// OpusBitrate default for RX audio (32000..64000, default 48000).
	OpusBitrate int
	// SpectrumFPS default (15..60, default 30).
	SpectrumFPS int
	// MaxBufferedBytes: skip a spectrum frame when the DataChannel has more
	// than this queued (default 8 KiB: never queue frames behind the SCTP
	// window, drop them instead).
	MaxBufferedBytes uint64
	Logf             func(format string, args ...any)
}

// Deps connects the server to the station.
type Deps struct {
	Audio      *dsp.FloatRing            // 48 kHz mono RX audio
	Spectrum   <-chan *dsp.SpectrumFrame // analyzer frames
	IFSpectrum <-chan *dsp.SpectrumFrame // IF analyzer frames (±6 kHz or wider)
	// Mic receives decoded 48 kHz mono microphone audio of clientID. The
	// callback decides whether it may reach the TX chain (MOX owner).
	Mic func(clientID string, pcm []float32)
}

// Server owns the pion API and all sessions.
type Server struct {
	cfg  Config
	deps Deps
	api  *webrtc.API
	udp  net.PacketConn
	tcp  net.Listener

	mu       sync.Mutex
	sessions map[*Session]struct{}
	closed   bool
}

// NewServer opens the mux sockets.
func NewServer(cfg Config, deps Deps) (*Server, error) {
	if cfg.UDPPort == 0 {
		cfg.UDPPort = 50000
	}
	if cfg.OpusBitrate == 0 {
		cfg.OpusBitrate = 48000
	}
	if cfg.SpectrumFPS == 0 {
		cfg.SpectrumFPS = 30
	}
	if cfg.MaxBufferedBytes == 0 {
		cfg.MaxBufferedBytes = 48 << 10
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	port := cfg.UDPPort
	if port < 0 {
		port = 0
	}
	udp, err := net.ListenPacket("udp4", net.JoinHostPort(cfg.ListenIP, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("rtc: ICE UDP mux: %w", err)
	}
	s := &Server{cfg: cfg, deps: deps, udp: udp, sessions: map[*Session]struct{}{}}

	se := webrtc.SettingEngine{}
	se.SetICEUDPMux(filteredMux{UDPMux: webrtc.NewICEUDPMux(nil, udp), allow: cfg.Interfaces, loopback: cfg.Loopback})
	se.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	se.SetIncludeLoopbackCandidate(cfg.Loopback)
	nets := []webrtc.NetworkType{webrtc.NetworkTypeUDP4}
	if cfg.TCP {
		tcp, err := net.Listen("tcp4", net.JoinHostPort(cfg.ListenIP, fmt.Sprint(udp.LocalAddr().(*net.UDPAddr).Port)))
		if err != nil {
			udp.Close()
			return nil, fmt.Errorf("rtc: ICE TCP mux: %w", err)
		}
		s.tcp = tcp
		se.SetICETCPMux(webrtc.NewICETCPMux(nil, tcp, 64))
		nets = append(nets, webrtc.NetworkTypeTCP4)
	}
	se.SetNetworkTypes(nets)
	if len(cfg.NAT1To1IPs) > 0 {
		if err := se.SetICEAddressRewriteRules(webrtc.ICEAddressRewriteRule{
			External: cfg.NAT1To1IPs, AsCandidateType: webrtc.ICECandidateTypeHost, Mode: webrtc.ICEAddressRewriteAppend,
		}); err != nil {
			s.Close()
			return nil, fmt.Errorf("rtc: NAT 1:1 rules: %w", err)
		}
	}
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2,
			SDPFmtpLine: "minptime=10;useinbandfec=1;sprop-stereo=1"},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		s.Close()
		return nil, err
	}
	s.api = webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(se))
	return s, nil
}

// UDPAddr is the mux socket address.
func (s *Server) UDPAddr() *net.UDPAddr { return s.udp.LocalAddr().(*net.UDPAddr) }

// API exposes the pion API (tests create peers with the same settings).
func (s *Server) API() *webrtc.API { return s.api }

// Sessions returns the number of live sessions.
func (s *Server) Sessions() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.sessions) }

// Run fans engine audio and spectrum out to every session until ctx ends.
func (s *Server) Run(ctx context.Context) {
	frame := make([]float32, dsp.AudioFrameLen)
	var audioNotify <-chan struct{}
	if s.deps.Audio != nil {
		audioNotify = s.deps.Audio.Notify()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-audioNotify:
			for s.deps.Audio.PopExact(frame) {
				s.forEach(func(ss *Session) { ss.audio.Push(frame) })
			}
		case f, ok := <-s.deps.Spectrum:
			if !ok {
				s.deps.Spectrum = nil
				continue
			}
			s.forEach(func(ss *Session) { enqueueLatest(ss.specCh, f) })
		case f, ok := <-s.deps.IFSpectrum:
			if !ok {
				s.deps.IFSpectrum = nil
				continue
			}
			s.forEach(func(ss *Session) { enqueueLatest(ss.ifCh, f) })
		}
	}
}

func enqueueLatest(ch chan *dsp.SpectrumFrame, f *dsp.SpectrumFrame) {
	select {
	case ch <- f:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- f:
		default:
		}
	}
}

// CloseClient terminates any WebRTC session belonging to clientID.
func (s *Server) CloseClient(clientID string) {
	s.mu.Lock()
	var list []*Session
	for ss := range s.sessions {
		if ss.clientID == clientID {
			list = append(list, ss)
		}
	}
	s.mu.Unlock()
	for _, ss := range list {
		ss.Close()
	}
}

// CloseAll terminates every active WebRTC session without shutting down the server.
func (s *Server) CloseAll() {
	s.mu.Lock()
	list := make([]*Session, 0, len(s.sessions))
	for ss := range s.sessions {
		list = append(list, ss)
	}
	s.mu.Unlock()
	for _, ss := range list {
		ss.Close()
	}
}

func (s *Server) forEach(fn func(*Session)) {
	s.mu.Lock()
	list := make([]*Session, 0, len(s.sessions))
	for ss := range s.sessions {
		list = append(list, ss)
	}
	s.mu.Unlock()
	for _, ss := range list {
		fn(ss)
	}
}

// Close ends every session and the mux sockets.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	list := make([]*Session, 0, len(s.sessions))
	for ss := range s.sessions {
		list = append(list, ss)
	}
	s.mu.Unlock()
	for _, ss := range list {
		ss.Close()
	}
	if s.tcp != nil {
		s.tcp.Close()
	}
	return s.udp.Close()
}

// OfferRequest is the body of POST /api/webrtc/offer.
type OfferRequest struct {
	SDP       string `json:"sdp"`
	Type      string `json:"type"`
	ClientID  string `json:"client_id"`
	Bitrate   int    `json:"bitrate,omitempty"`    // Opus bit/s
	TargetFPS int    `json:"target_fps,omitempty"` // spectrum FPS
	Stereo    bool   `json:"stereo,omitempty"`
}

// Session is one browser peer.
type Session struct {
	srv      *Server
	clientID string
	pc       *webrtc.PeerConnection
	track    *webrtc.TrackLocalStaticSample
	spec     *webrtc.DataChannel
	audio    *dsp.FloatRing
	enc      *opus.Encoder
	fps      int
	lastSpec atomic.Int64
	specCh   chan *dsp.SpectrumFrame
	ifCh     chan *dsp.SpectrumFrame
	specBuf  []byte
	specMu   sync.Mutex

	SpectrumSent, SpectrumSkipped atomic.Uint64
	jb                            *JitterBuffer

	timerMu   sync.Mutex
	hsTimer   *time.Timer
	discTimer *time.Timer
	ctx       context.Context
	cancel    context.CancelFunc
	once      sync.Once
}

// Offer answers a browser offer and starts the session. Any existing WebRTC
// session is closed so at most one peer streams at a time.
func (s *Server) Offer(ctx context.Context, req OfferRequest) (*Session, webrtc.SessionDescription, error) {
	var none webrtc.SessionDescription
	if req.Type != "" && req.Type != "offer" {
		return nil, none, fmt.Errorf("rtc: expected an offer, got %q", req.Type)
	}
	if !strings.Contains(req.SDP, "m=audio") {
		return nil, none, errors.New("rtc: offer has no audio section")
	}
	bitrate := req.Bitrate
	if bitrate == 0 {
		bitrate = s.cfg.OpusBitrate
	}
	bitrate = max(16000, min(128000, bitrate))
	fps := req.TargetFPS
	if fps == 0 {
		fps = s.cfg.SpectrumFPS
	}
	fps = max(5, min(60, fps))

	pc, err := s.api.NewPeerConnection(webrtc.Configuration{ICEServers: s.cfg.ICEServers})
	if err != nil {
		return nil, none, err
	}
	sctx, cancel := context.WithCancel(context.Background())
	ss := &Session{
		srv: s, clientID: req.ClientID, pc: pc, fps: fps,
		audio:  dsp.NewFloatRing(dsp.AudioFrameLen * 10),
		specCh: make(chan *dsp.SpectrumFrame, 1),
		ifCh:   make(chan *dsp.SpectrumFrame, 1),
		jb:     NewJitterBuffer(), ctx: sctx, cancel: cancel,
	}
	fail := func(err error) (*Session, webrtc.SessionDescription, error) {
		if ss.enc != nil {
			ss.enc.Close()
			ss.enc = nil
		}
		ss.Close()
		return nil, none, err
	}
	ss.enc, err = opus.NewEncoder(48000, dsp.AudioChannels, opus.AppAudio)
	if err != nil {
		return fail(err)
	}
	_ = ss.enc.SetBitrate(bitrate)
	_ = ss.enc.SetDTX(false) // silence must not click on CW / weak signals
	_ = ss.enc.SetSignalMusic(true)
	_ = ss.enc.SetInbandFEC(true, 5)
	_ = ss.enc.SetComplexity(8)

	ss.track, err = webrtc.NewTrackLocalStaticSample(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus,
		ClockRate: 48000, Channels: 2}, "audio", "hermes-rx")
	if err != nil {
		return fail(err)
	}
	ordered, retr, negotiated, id := false, uint16(0), true, uint16(SpectrumChannelID)
	ss.spec, err = pc.CreateDataChannel("spectrum", &webrtc.DataChannelInit{Ordered: &ordered, MaxRetransmits: &retr,
		Negotiated: &negotiated, ID: &id})
	if err != nil {
		return fail(err)
	}
	pc.OnTrack(func(t *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if t.Kind() == webrtc.RTPCodecTypeAudio {
			go ss.readMic(t)
		}
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		s.cfg.Logf("webrtc %s: %s", ss.clientID, st)
		ss.timerMu.Lock()
		switch st {
		case webrtc.PeerConnectionStateConnected:
			if ss.hsTimer != nil {
				ss.hsTimer.Stop()
				ss.hsTimer = nil
			}
			if ss.discTimer != nil {
				ss.discTimer.Stop()
				ss.discTimer = nil
			}
		case webrtc.PeerConnectionStateDisconnected:
			if ss.discTimer == nil && ss.ctx.Err() == nil {
				ss.discTimer = time.AfterFunc(6*time.Second, func() {
					s.cfg.Logf("webrtc %s: disconnected timeout, closing", ss.clientID)
					ss.Close()
				})
			}
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			if ss.hsTimer != nil {
				ss.hsTimer.Stop()
				ss.hsTimer = nil
			}
			if ss.discTimer != nil {
				ss.discTimer.Stop()
				ss.discTimer = nil
			}
		}
		ss.timerMu.Unlock()
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed {
			ss.Close()
		}
	})
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: req.SDP}); err != nil {
		return fail(err)
	}
	sender, err := pc.AddTrack(ss.track)
	if err != nil {
		return fail(err)
	}
	go func() { // drain RTCP
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(err)
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return fail(ctx.Err())
	case <-time.After(5 * time.Second):
		return fail(errors.New("rtc: ICE gathering timed out"))
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fail(errors.New("rtc: server closed"))
	}
	prev := make([]*Session, 0, len(s.sessions))
	for old := range s.sessions {
		prev = append(prev, old)
	}
	s.sessions[ss] = struct{}{}
	s.mu.Unlock()
	for _, old := range prev {
		old.Close()
	}
	ss.timerMu.Lock()
	if ss.ctx.Err() == nil && pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		ss.hsTimer = time.AfterFunc(15*time.Second, func() {
			if pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
				s.cfg.Logf("webrtc %s: handshake timeout, closing", ss.clientID)
				ss.Close()
			}
		})
	}
	ss.timerMu.Unlock()
	go ss.audioLoop()
	go ss.spectrumLoop()
	go ss.micPlayout()
	return ss, *pc.LocalDescription(), nil
}

// ClientID returns the operator id the session belongs to.
func (ss *Session) ClientID() string { return ss.clientID }

// PeerConnection exposes the pion peer (stats, tests).
func (ss *Session) PeerConnection() *webrtc.PeerConnection { return ss.pc }

// JitterBuffer exposes the mic jitter buffer (stats).
func (ss *Session) JitterBuffer() *JitterBuffer { return ss.jb }

// Close ends the session.
func (ss *Session) Close() {
	ss.once.Do(func() {
		ss.timerMu.Lock()
		if ss.hsTimer != nil {
			ss.hsTimer.Stop()
			ss.hsTimer = nil
		}
		if ss.discTimer != nil {
			ss.discTimer.Stop()
			ss.discTimer = nil
		}
		ss.timerMu.Unlock()
		ss.cancel()
		ss.srv.mu.Lock()
		delete(ss.srv.sessions, ss)
		ss.srv.mu.Unlock()
		_ = ss.pc.Close()
	})
}

// audioLoop encodes RX audio frames and sends them as 20 ms samples.
func (ss *Session) audioLoop() {
	defer func() {
		if ss.enc != nil {
			ss.enc.Close()
		}
	}()
	pcm := make([]float32, dsp.AudioFrameLen) // interleaved stereo
	pkt := make([]byte, opus.MaxPacket)
	for {
		select {
		case <-ss.ctx.Done():
			return
		case <-ss.audio.Notify():
		}
		// Keep the latency bounded: if more than 100 ms piled up (slow
		// network writes), drop the oldest audio.
		for ss.audio.Len() > 5*dsp.AudioFrameLen {
			ss.audio.PopExact(pcm)
		}
		for ss.audio.PopExact(pcm) {
			n, err := ss.enc.Encode(pcm, pkt)
			if err != nil {
				continue
			}
			if err := ss.track.WriteSample(media.Sample{Data: pkt[:n], Duration: 20 * time.Millisecond}); err != nil &&
				ss.ctx.Err() != nil {
				return
			}
		}
	}
}

func (ss *Session) spectrumLoop() {
	for {
		select {
		case <-ss.ctx.Done():
			return
		case f := <-ss.specCh:
			ss.sendSpectrum(f)
		case f := <-ss.ifCh:
			ss.sendSpectrum(f)
		}
	}
}

// sendSpectrum encodes and transmits f on the DataChannel if open and not
// backpressured. Runs in the session's dedicated goroutine so a slow peer
// never stalls Run() or audio.
func (ss *Session) sendSpectrum(f *dsp.SpectrumFrame) {
	if ss.spec.ReadyState() != webrtc.DataChannelStateOpen {
		return
	}
	now := time.Now().UnixNano()
	if !f.IF {
		minGap := int64(time.Second) / int64(ss.fps) * 65 / 100
		if now-ss.lastSpec.Load() < minGap {
			ss.SpectrumSkipped.Add(1)
			return
		}
	}
	if ss.spec.BufferedAmount() > ss.srv.cfg.MaxBufferedBytes {
		ss.SpectrumSkipped.Add(1) // never queue stale frames
		return
	}
	ss.specMu.Lock()
	ss.specBuf = PackSpectrum(ss.specBuf, f, true, !f.IF && len(f.Wf) == len(f.Pan))
	err := ss.spec.Send(ss.specBuf)
	ss.specMu.Unlock()
	if err == nil {
		if !f.IF {
			ss.lastSpec.Store(now)
		}
		ss.SpectrumSent.Add(1)
	}
}

// readMic pushes browser Opus packets into the jitter buffer.
func (ss *Session) readMic(t *webrtc.TrackRemote) {
	for {
		p, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		if len(p.Payload) == 0 {
			continue
		}
		ss.jb.Push(p.SequenceNumber, p.Timestamp, p.Payload, time.Now())
	}
}

// micPlayout decodes one jitter-buffer frame per 20 ms and hands the PCM
// to the station (which only lets it through for the MOX owner).
func (ss *Session) micPlayout() {
	dec, err := opus.NewDecoder(48000, 1)
	if err != nil {
		ss.srv.cfg.Logf("rtc: opus decoder: %v", err)
		return
	}
	defer dec.Close()
	pcm := make([]float32, 5760) // up to 120 ms
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ss.ctx.Done():
			return
		case <-t.C:
		}
		payload, ok, lost := ss.jb.Pop()
		var n int
		switch {
		case ok:
			n, err = dec.Decode(payload, pcm, false)
		case lost:
			n, err = dec.Decode(nil, pcm[:dsp.AudioFrameSamples], false)
		default:
			continue
		}
		if err != nil || n == 0 {
			continue
		}
		if ss.srv.deps.Mic != nil {
			ss.srv.deps.Mic(ss.clientID, pcm[:n])
		}
	}
}
