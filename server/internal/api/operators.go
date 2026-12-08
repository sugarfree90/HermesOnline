// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// WS close codes for single-session enforcement.
const (
	WSCodeKicked websocket.StatusCode = 4009
	WSCodeBusy   websocket.StatusCode = 4010
)

// knockTTL: a knock not repeated for this long is dropped (the waiting
// browser repeats it every few seconds). grantTTL: how long a handed-over
// session stays reserved for the operator it was given to.
const (
	knockTTL = 30 * time.Second
	grantTTL = 15 * time.Second
)

// Operator identifies a browser session to the other operators of the same
// station: what the operator typed in at first start (call sign, computer
// name, description; kept in that browser only, never sent anywhere else)
// plus the address the server sees.
type Operator struct {
	ClientID string `json:"client_id"`
	Call     string `json:"call,omitempty"`
	Name     string `json:"name,omitempty"`
	Desc     string `json:"desc,omitempty"`
	IP       string `json:"ip,omitempty"`
	SinceMs  int64  `json:"since_ms,omitempty"`
	// again: a knocker the owner declined asks once more
	again bool
}

// Label is "SP5ABC · shack-pc (192.0.2.5)" for messages.
func (op Operator) Label() string {
	var parts []string
	if op.Call != "" {
		parts = append(parts, op.Call)
	}
	if op.Name != "" {
		parts = append(parts, op.Name)
	}
	s := strings.Join(parts, " · ")
	if s == "" {
		s = "another operator"
	}
	if op.IP != "" {
		s += " (" + op.IP + ")"
	}
	return s
}

// clip trims s to at most n runes of printable text.
func clip(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// operatorFromRequest reads the identity the browser sends with
// /ws/control (?call=&name=&desc=) and the client address.
func operatorFromRequest(r *http.Request, id string) Operator {
	q := r.URL.Query()
	return Operator{
		ClientID: id,
		Call:     strings.ToUpper(clip(q.Get("call"), 16)),
		Name:     clip(q.Get("name"), 40),
		Desc:     clip(q.Get("desc"), 120),
		IP:       clientIP(r),
		again:    q.Get("again") == "1",
	}
}

// clientIP is the browser's address: the peer, or, when the peer is this
// host or a Docker bridge (the HTTPS reverse proxy), the address the proxy
// reports in X-Real-IP / X-Forwarded-For.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip != nil && (ip.IsLoopback() || dockerNet.Contains(ip)) {
		if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(v) != nil {
			return v
		}
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if v := strings.TrimSpace(strings.Split(xff, ",")[0]); net.ParseIP(v) != nil {
				return v
			}
		}
	}
	return host
}

var dockerNet = func() *net.IPNet { _, n, _ := net.ParseCIDR("172.16.0.0/12"); return n }()

type knock struct {
	op       Operator
	at       time.Time
	declined bool
}

// operators enforces at most one active browser control session at a time,
// and lets another operator knock: the owner sees who it is and may hand
// the session over (or keep it); the knocker may still take it over.
type operators struct {
	mu           sync.Mutex
	activeID     string
	activeOp     Operator
	activeConn   *websocket.Conn
	activeCancel context.CancelFunc
	activeKick   func(code websocket.StatusCode, typ, msg string, data any)
	activeSend   func(typ string, data any)
	knocks       map[string]*knock
	grantID      string // handed over to this client id …
	grantUntil   time.Time
	now          func() time.Time
}

func (o *operators) clock() time.Time {
	if o.now != nil {
		return o.now()
	}
	return time.Now()
}

// busyInfo is sent with session_busy: who has the session and whether the
// owner has declined this knocker's request.
type busyInfo struct {
	Owner    Operator `json:"owner"`
	Declined bool     `json:"declined,omitempty"`
	// HandingTo: the session was just handed to another operator.
	HandingTo *Operator `json:"handing_to,omitempty"`
}

// tryAcquire claims the single active operator slot. If another client holds
// the slot and takeover is false, busy is non-nil (who holds it) and the
// caller must reject; the request is recorded as a knock and shown to the
// owner. If takeover is true or the same clientID is reconnecting, evict is
// non-nil and must be invoked outside locks to close the displaced session.
func (o *operators) tryAcquire(
	op Operator,
	takeover bool,
	conn *websocket.Conn,
	cancel context.CancelFunc,
	kick func(code websocket.StatusCode, typ, msg string, data any),
	send func(typ string, data any),
) (evictedID string, evict func(), busy *busyInfo) {
	o.mu.Lock()
	now := o.clock()
	id := op.ClientID
	granted := o.grantID != "" && now.Before(o.grantUntil)
	if o.activeConn == nil && granted && o.grantID != id && !takeover {
		// reserved for the operator it was handed to
		var to Operator
		if k := o.knocks[o.grantID]; k != nil {
			to = k.op
		}
		o.mu.Unlock()
		return "", nil, &busyInfo{Owner: to, HandingTo: &to}
	}
	if o.activeConn != nil && o.activeID != id && !takeover {
		k := o.knocks[id]
		if k == nil {
			if o.knocks == nil {
				o.knocks = map[string]*knock{}
			}
			k = &knock{}
			o.knocks[id] = k
		}
		k.op, k.at = op, now
		if op.again {
			k.declined = false
		}
		for kid, kk := range o.knocks { // forget knockers that went away
			if now.Sub(kk.at) > knockTTL {
				delete(o.knocks, kid)
			}
		}
		info := &busyInfo{Owner: o.activeOp, Declined: k.declined}
		send := o.activeSend
		o.mu.Unlock()
		if send != nil && !k.declined {
			send("session_knock", op)
		}
		return "", nil, info
	}
	if o.activeConn != nil {
		oldID := o.activeID
		oldKick := o.activeKick
		oldCancel := o.activeCancel
		evictedID = oldID
		msg := "The session was taken over by another window or device"
		var by any
		if oldID != id {
			msg = "The session was taken over by " + op.Label()
			by = op
		}
		evict = func() {
			if oldKick != nil {
				oldKick(WSCodeKicked, "kicked", msg, by)
			}
			if oldCancel != nil {
				oldCancel()
			}
		}
	}
	if o.activeID != id || o.activeConn == nil {
		op.SinceMs = now.UnixMilli()
	} else {
		op.SinceMs = o.activeOp.SinceMs // a reload keeps "since"
	}
	delete(o.knocks, id)
	o.grantID = ""
	o.activeID = id
	o.activeOp = op
	o.activeConn = conn
	o.activeCancel = cancel
	o.activeKick = kick
	o.activeSend = send
	o.mu.Unlock()
	return evictedID, evict, nil
}

// release clears the active slot only if conn is still the current owner.
func (o *operators) release(conn *websocket.Conn) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.activeConn != conn {
		return false
	}
	o.activeID = ""
	o.activeOp = Operator{}
	o.activeConn = nil
	o.activeCancel = nil
	o.activeKick = nil
	o.activeSend = nil
	return true
}

// handOver: the owner (id) gives the session to the knocker `to`: the slot
// is reserved for it for grantTTL and the owner is disconnected.
func (o *operators) handOver(id, to string) error {
	o.mu.Lock()
	if o.activeConn == nil || o.activeID != id {
		o.mu.Unlock()
		return errNotOwner
	}
	k := o.knocks[to]
	if k == nil {
		o.mu.Unlock()
		return errNoKnock
	}
	o.grantID, o.grantUntil = to, o.clock().Add(grantTTL)
	kick, cancel := o.activeKick, o.activeCancel
	label := k.op.Label()
	o.mu.Unlock()
	go func() { // after the ack has gone out
		time.Sleep(100 * time.Millisecond)
		if kick != nil {
			kick(WSCodeKicked, "kicked", "You handed the session over to "+label, k.op)
		}
		if cancel != nil {
			cancel()
		}
	}()
	return nil
}

// decline: the owner keeps the session; the knocker is told so and its
// repeated knocks no longer pop up.
func (o *operators) decline(id, to string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.activeConn == nil || o.activeID != id {
		return errNotOwner
	}
	if k := o.knocks[to]; k != nil {
		k.declined = true
	}
	return nil
}

// setIdentity updates the owner's call sign / name / description (edited in
// Settings while connected).
func (o *operators) setIdentity(id string, call, name, desc string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.activeConn != nil && o.activeID == id {
		o.activeOp.Call = strings.ToUpper(clip(call, 16))
		o.activeOp.Name = clip(name, 40)
		o.activeOp.Desc = clip(desc, 120)
	}
}

func (o *operators) isActive(id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.activeConn != nil && o.activeID == id && id != ""
}

// who names a session for the log: "ws3 SP5ABC (192.0.2.5)".
func (o *operators) who(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := id
	if o.activeConn == nil || o.activeID != id {
		return s
	}
	if o.activeOp.Call != "" {
		s += " " + o.activeOp.Call
	}
	if o.activeOp.IP != "" {
		s += " (" + o.activeOp.IP + ")"
	}
	return s
}

func (o *operators) active() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.activeConn == nil {
		return ""
	}
	return o.activeID
}

// ActiveOperator returns the active browser operator's client id ("" if none).
func (s *Server) ActiveOperator() string { return s.ops.active() }

var (
	errNotOwner = errors.New("this browser does not hold the session")
	errNoKnock  = errors.New("that operator is no longer asking for the session")
)

// closeReason fits a WebSocket close reason (at most 123 bytes, whole runes).
func closeReason(s string) string {
	for len(s) > 120 {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}
