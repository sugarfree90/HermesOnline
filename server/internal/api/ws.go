// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

// inbound is a client → server message.
type inbound struct {
	Type string          `json:"type"` // "cmd" | "tx_heartbeat" | "ping"
	ID   int64           `json:"id,omitempty"`
	Cmd  string          `json:"cmd,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// outbound is a server → client message.
type outbound struct {
	Type     string `json:"type"`
	Data     any    `json:"data,omitempty"`
	ID       int64  `json:"id,omitempty"`
	OK       *bool  `json:"ok,omitempty"`
	Error    string `json:"error,omitempty"`
	ClientID string `json:"client_id,omitempty"`
}

func newClientID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// handleWS serves /ws/control?client=<id>. One write pump per client:
// state / patch / alert / ack messages are queued in order (a client too
// slow to keep up is disconnected and re-syncs with a fresh `state`), while
// meters use a latest-wins slot so they never queue up.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if s.st == nil {
		http.Error(w, "station not running", http.StatusServiceUnavailable)
		return
	}
	opts := &websocket.AcceptOptions{}
	if s.opts.DevCORS {
		opts.OriginPatterns = []string{"localhost:5173", "127.0.0.1:5173"}
	}
	conn, err := websocket.Accept(w, r, opts)
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	id := r.URL.Query().Get("client")
	if id == "" || len(id) > 64 {
		id = newClientID()
	}
	takeover := r.URL.Query().Get("takeover") == "1"

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	out := make(chan []byte, 128)
	var meters atomic.Pointer[[]byte]
	var wide atomic.Pointer[[]byte] // EP4 bandscope frames, latest-wins too
	meterSig := make(chan struct{}, 1)
	enqueue := func(m outbound) bool {
		b, err := json.Marshal(m)
		if err != nil {
			return true
		}
		select {
		case out <- b:
			return true
		case <-ctx.Done():
			return false
		default:
			cancel() // too slow: drop the client; it reconnects and re-syncs
			return false
		}
	}
	kickFn := func(code websocket.StatusCode, typ, msg string, data any) {
		b, _ := json.Marshal(outbound{Type: typ, Error: msg, Data: data})
		wctx, c := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer c()
		_ = conn.Write(wctx, websocket.MessageText, b)
		_ = conn.Close(code, closeReason(msg))
	}
	sendFn := func(typ string, data any) { enqueue(outbound{Type: typ, Data: data}) }

	op := operatorFromRequest(r, id)
	evictedID, evict, busy := s.ops.tryAcquire(op, takeover, conn, cancel, kickFn, sendFn)
	if busy != nil {
		msg := "The session is in use by " + busy.Owner.Label()
		if busy.HandingTo != nil {
			msg = "The session is being handed over to " + busy.HandingTo.Label()
		}
		kickFn(WSCodeBusy, "session_busy", msg, busy)
		return
	}
	if evict != nil {
		if evictedID != "" {
			s.st.ReleaseOwner(evictedID)
		}
		if s.opts.RTC != nil {
			s.opts.RTC.CloseAll()
		}
		evict()
	}

	s.wsCount.Add(1)
	defer s.wsCount.Add(-1)
	release := s.st.Hold() // wakes a sleeping radio; keeps it awake while connected
	defer release()

	events, unsub := s.st.Subscribe()
	defer unsub()
	enqueue(outbound{Type: "hello", ClientID: id})
	enqueue(outbound{Type: "state", Data: s.st.State()})

	// station events → queue
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if ev.Type == station.EventMeters || ev.Type == station.EventWideband {
					b, err := json.Marshal(outbound{Type: string(ev.Type), Data: ev.Data})
					if err == nil {
						if ev.Type == station.EventWideband {
							wide.Store(&b)
						} else {
							meters.Store(&b)
						}
						select {
						case meterSig <- struct{}{}:
						default:
						}
					}
					continue
				}
				if !enqueue(outbound{Type: string(ev.Type), Data: ev.Data}) {
					return
				}
			}
		}
	}()

	// write pump
	go func() {
		defer cancel()
		write := func(b []byte) bool {
			wctx, c := context.WithTimeout(ctx, 5*time.Second)
			defer c()
			return conn.Write(wctx, websocket.MessageText, b) == nil
		}
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-out:
				if !write(b) {
					return
				}
			case <-meterSig:
				if p := meters.Swap(nil); p != nil && !write(*p) {
					return
				}
				if p := wide.Swap(nil); p != nil && !write(*p) {
					return
				}
			}
		}
	}()

	// read loop (this goroutine)
	defer func() {
		// Only drop TX / WebRTC if this socket is still the active session
		// (an F5 reload evicts the old socket after claiming the slot).
		if s.ops.release(conn) {
			if s.st.ReleaseOwner(id) {
				s.logf("ws %s: disconnected while transmitting, TX dropped", id)
			}
			if s.opts.RTC != nil {
				s.opts.RTC.CloseClient(id)
			}
		}
		conn.CloseNow()
	}()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m inbound
		if err := json.Unmarshal(data, &m); err != nil {
			enqueue(outbound{Type: "error", Error: "bad JSON"})
			continue
		}
		switch m.Type {
		case "tx_heartbeat":
			s.st.TxHeartbeat(id)
		case "ping":
			enqueue(outbound{Type: "pong", ID: m.ID})
		case "cmd":
			if m.Cmd == "set_ioboard" || m.Cmd == "ioboard_tune" {
				// I2C commands can wait up to ~2 s; run off the read loop so
				// tx_heartbeat keeps flowing.
				go func(cmd string, reqID int64, raw json.RawMessage) {
					err := s.dispatch(id, cmd, raw)
					ok := err == nil
					ack := outbound{Type: "ack", ID: reqID, OK: &ok}
					if err != nil {
						ack.Error = err.Error()
					}
					enqueue(ack)
				}(m.Cmd, m.ID, m.Data)
				continue
			}
			err := s.dispatch(id, m.Cmd, m.Data)
			ok := err == nil
			ack := outbound{Type: "ack", ID: m.ID, OK: &ok}
			if err != nil {
				ack.Error = err.Error()
			}
			enqueue(ack)
		default:
			enqueue(outbound{Type: "error", ID: m.ID, Error: fmt.Sprintf("unknown message type %q", m.Type)})
		}
	}
}

// dispatch executes one control command for operator id.
func (s *Server) dispatch(id, cmd string, data json.RawMessage) error {
	switch cmd {
	case "session_handover", "session_decline", "set_operator":
		var a struct {
			To   string `json:"to"`
			Call string `json:"call"`
			Name string `json:"name"`
			Desc string `json:"desc"`
		}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &a); err != nil {
				return fmt.Errorf("%s: %w", cmd, err)
			}
		}
		switch cmd {
		case "session_handover":
			return s.ops.handOver(id, a.To)
		case "session_decline":
			return s.ops.decline(id, a.To)
		default:
			s.ops.setIdentity(id, a.Call, a.Name, a.Desc)
			return nil
		}
	}
	st := s.st
	var a struct {
		Hz      float64         `json:"hz"`
		VFO     string          `json:"vfo"`
		On      bool            `json:"on"`
		TwoTone bool            `json:"two_tone"`
		RxAnt   *int            `json:"rx_ant"`
		TxAnt   *int            `json:"tx_ant"`
		RFInput *int            `json:"rf_input"`
		ATUAuto *bool           `json:"atu_auto"`
		Text    string          `json:"text"`
		WPM     int             `json:"wpm"`
		Mode    string          `json:"mode"`
		Low     float64         `json:"low"`
		High    float64         `json:"high"`
		DB      int             `json:"db"`
		Power   *float64        `json:"power"`
		PA      *bool           `json:"pa"`
		Band    string          `json:"band"`
		Notches []dsp.Notch     `json:"notches"`
		Cmd     string          `json:"cmd"`
		Args    json.RawMessage `json:"args"`
		Zoom    float64         `json:"zoom"`
		Slot    int             `json:"slot"`
		PanHz   float64         `json:"pan_hz"`
	}
	needArgs := cmd != "set_dsp" && cmd != "set_tx_audio" && cmd != "set_rx2_dsp" && cmd != "set_ps" && cmd != "set_bandplan" && cmd != "set_master_af"
	if needArgs && len(data) > 0 {
		if err := json.Unmarshal(data, &a); err != nil {
			return fmt.Errorf("%s: %w", cmd, err)
		}
	}
	switch cmd {
	case "set_freq":
		if a.VFO == "" {
			a.VFO = "a"
		}
		return st.SetFreq(a.VFO, a.Hz)
	case "set_rx2":
		return st.SetRX2(a.On)
	case "set_rx2_mode":
		return st.SetRx2Mode(a.Mode)
	case "set_rx2_filter":
		return st.SetRx2Filter(a.Low, a.High)
	case "set_rx2_dsp":
		return st.SetRx2DSP(data)
	case "set_ps":
		return st.SetPS(data)
	case "ps_cal":
		return st.PSCalibrate()
	case "ps_reset":
		return st.PSReset()
	case "set_wideband":
		return st.SetWideband(a.On)
	case "set_ioboard":
		if a.RxAnt != nil || a.TxAnt != nil {
			cur := st.State().IOBoard
			rx, tx := cur.RxAnt, cur.TxAnt
			if a.RxAnt != nil {
				rx = *a.RxAnt
			}
			if a.TxAnt != nil {
				tx = *a.TxAnt
			}
			if err := st.SetIOBoardAntennas(rx, tx); err != nil {
				return err
			}
		}
		if a.RFInput != nil {
			if err := st.SetIOBoardRFInput(*a.RFInput); err != nil {
				return err
			}
		}
		if a.ATUAuto != nil {
			st.SetIOBoardATUAuto(*a.ATUAuto)
		}
		return nil
	case "set_master_af":
		var p struct {
			DB   *float64 `json:"db"`
			Mute *bool    `json:"mute"`
		}
		if len(data) > 0 {
			if err := json.Unmarshal(data, &p); err != nil {
				return fmt.Errorf("set_master_af: %w", err)
			}
		}
		return st.SetMasterAF(p.DB, p.Mute)
	case "ioboard_tune":
		return st.IOBoardTune(id, a.On)
	case "cw_send":
		return st.SendCW(id, a.Text, a.WPM)
	case "cw_stop":
		return st.StopCW(id)
	case "set_ctun":
		return st.SetCTUN(a.On)
	case "set_split":
		return st.SetSplit(a.On)
	case "set_mode":
		return st.SetMode(a.Mode)
	case "set_filter":
		return st.SetFilter(a.Low, a.High)
	case "set_tx_filter":
		return st.SetTxFilter(a.Low, a.High)
	case "set_rit", "set_xit":
		// both fields optional: {"on": true}, {"hz": -120} or both
		var r struct {
			On *bool    `json:"on"`
			Hz *float64 `json:"hz"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return fmt.Errorf("%s: %w", cmd, err)
		}
		if cmd == "set_rit" {
			return st.SetRIT(r.On, r.Hz)
		}
		return st.SetXIT(r.On, r.Hz)
	case "set_lna":
		return st.SetLNA(a.DB)
	case "set_drive":
		if a.Power == nil {
			return errors.New("set_drive: power required")
		}
		return st.SetDrive(*a.Power, a.PA)
	case "set_dsp":
		return st.SetDSP(data)
	case "set_tx_audio":
		return st.SetTxAudio(data)
	case "set_ptt":
		return st.SetPTT(id, a.On, false)
	case "set_tune":
		if a.TwoTone && a.On {
			return st.SetTwoTone(id, true)
		}
		return st.TriggerTune(id, a.On)
	case "set_notch":
		return st.SetNotches(a.Notches)
	case "set_band":
		return st.SetBand(a.Band)
	case "save_memory":
		return st.SaveMemory(a.Slot)
	case "recall_memory":
		return st.RecallMemory(a.Slot)
	case "amp_cmd":
		return st.AmpCommand(a.Cmd, a.Args)
	case "ext_cat_cmd":
		return st.ExtCATCommand(a.Cmd, data)
	case "set_spectrum":
		return st.SetSpectrumView(dsp.SpectrumView{Zoom: a.Zoom, PanHz: a.PanHz})
	case "clear_interlock":
		st.ClearInterlock()
		return nil
	case "set_radio_power":
		return st.SetRadioPower(a.On, s.ops.who(id))
	case "set_bandplan":
		var bp station.BandplanConfig
		if err := json.Unmarshal(data, &bp); err != nil {
			return fmt.Errorf("set_bandplan: %w", err)
		}
		st.SetBandplan(bp)
		return nil
	}
	return fmt.Errorf("unknown command %q", cmd)
}
