// SPDX-License-Identifier: GPL-2.0-or-later

package cat

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeRadio struct {
	mu sync.Mutex
	sn Snapshot
}

func newFake() *fakeRadio {
	return &fakeRadio{sn: Snapshot{VFOA: 14_074_000, VFOB: 14_076_000, Mode: "USB", Low: 100, High: 2900, SdBm: -73, Drive: 0.5, CWPitch: 600}}
}

func (f *fakeRadio) Snapshot() Snapshot { f.mu.Lock(); defer f.mu.Unlock(); return f.sn }
func (f *fakeRadio) SetFreq(vfo string, hz float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if hz < 10_000 || hz > 60e6 {
		return errors.New("range")
	}
	if vfo == "b" {
		f.sn.VFOB = hz
	} else {
		f.sn.VFOA = hz
	}
	return nil
}
func (f *fakeRadio) SetMode(m string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sn.Mode = m
	f.sn.Low, f.sn.High = FilterForWidth(m, 2400, 600)
	return nil
}
func (f *fakeRadio) SetFilter(lo, hi float64) error {
	f.mu.Lock()
	f.sn.Low, f.sn.High = lo, hi
	f.mu.Unlock()
	return nil
}
func (f *fakeRadio) SetSplit(on bool) error   { f.mu.Lock(); f.sn.Split = on; f.mu.Unlock(); return nil }
func (f *fakeRadio) SetDrive(v float64) error { f.mu.Lock(); f.sn.Drive = v; f.mu.Unlock(); return nil }
func (f *fakeRadio) SetPTT(owner string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if on {
		if f.sn.MOX && f.sn.TxOwner != owner {
			return errors.New("owned")
		}
		f.sn.MOX, f.sn.TxOwner = true, owner
		return nil
	}
	f.sn.MOX, f.sn.TxOwner = false, ""
	return nil
}

func run(t *testing.T, s *Server, lines ...string) string {
	t.Helper()
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	sess := s.NewSession()
	for _, l := range lines {
		sess.HandleLine(w, l)
	}
	w.Flush()
	return buf.String()
}

func TestFreqModeSplit(t *testing.T) {
	r := newFake()
	s := New(r, nil, nil)
	if got := run(t, s, "f"); got != "14074000\n" {
		t.Fatalf("f = %q", got)
	}
	if got := run(t, s, "F 7074000.000000", "f"); got != "RPRT 0\n7074000\n" {
		t.Fatalf("F/f = %q", got)
	}
	if got := run(t, s, `\set_freq 99000000`); got != "RPRT -1\n" {
		t.Fatalf("out of range = %q", got)
	}
	if got := run(t, s, "m"); got != "USB\n2800\n" {
		t.Fatalf("m = %q", got)
	}
	if got := run(t, s, "M PKTUSB 0", "m"); got != "RPRT 0\nPKTUSB\n2400\n" || r.sn.Mode != "DIGU" {
		t.Fatalf("M PKTUSB = %q mode %s", got, r.sn.Mode)
	}
	if got := run(t, s, "M CW 500"); got != "RPRT 0\n" || r.sn.Mode != "CWU" || r.sn.Low != 350 || r.sn.High != 850 {
		t.Fatalf("M CW 500 = %q %+v", got, r.sn)
	}
	if got := run(t, s, "M FOO 0"); got != "RPRT -1\n" {
		t.Fatalf("bad mode = %q", got)
	}
	if got := run(t, s, "S 1 VFOB", "s", "I 14080000", "i"); got != "RPRT 0\n1\nVFOB\nRPRT 0\n14080000\n" {
		t.Fatalf("split = %q", got)
	}
	if got := run(t, s, "v", "V VFOA", `\chk_vfo`, "l STRENGTH", "L RFPOWER 0.25", "l RFPOWER"); got != "VFOA\nRPRT 0\n0\n0\nRPRT 0\n0.250\n" {
		t.Fatalf("misc = %q", got)
	}
	// Hamlib selects VFO B, then addresses it with plain F / f (per connection)
	if got := run(t, s, "V VFOB", "v", "F 14077000", "f", "V VFOA", "f"); got != "RPRT 0\nVFOB\nRPRT 0\n14077000\nRPRT 0\n7074000\n" || r.sn.VFOB != 14077000 {
		t.Fatalf("VFO B = %q (vfoB %v)", got, r.sn.VFOB)
	}
	if got := run(t, s, "f"); got != "7074000\n" {
		t.Fatalf("a new session starts on VFO A: %q", got)
	}
	if got := run(t, s, "w FA;"); got != "RPRT -4\n" {
		t.Fatalf("unknown = %q", got)
	}
}

func TestExtendedMode(t *testing.T) {
	s := New(newFake(), nil, nil)
	got := run(t, s, "+f", `+\set_freq 7100000`)
	want := "get_freq:\nFrequency: 14074000\nRPRT 0\nset_freq: 7100000\nRPRT 0\n"
	if got != want {
		t.Fatalf("ext = %q, want %q", got, want)
	}
}

func TestDumpState(t *testing.T) {
	got := run(t, New(newFake(), nil, nil), `\dump_state`)
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if lines[0] != "1" || lines[1] != "2" || lines[len(lines)-1] != "done" {
		t.Fatalf("dump_state head/tail: %q ... %q", lines[:2], lines[len(lines)-1])
	}
	// the range lists end with the 7-zero terminator, twice (RX, TX)
	if n := strings.Count(got, "\n0 0 0 0 0 0 0\n"); n != 2 {
		t.Fatalf("range terminators = %d", n)
	}
	if !strings.Contains(got, "ptt_type=0x1\n") {
		t.Fatal("ptt_type missing")
	}
}

func TestPTTSafety(t *testing.T) {
	r := newFake()
	op := ""
	s := New(r, func() string { return op }, nil)
	// disabled by default
	if got := run(t, s, "T 1"); got != "RPRT -9\n" || r.sn.MOX {
		t.Fatalf("PTT while disabled = %q mox=%v", got, r.sn.MOX)
	}
	s.cfg.AllowPTT = true
	// no browser operator: refused (nobody would send audio or the heartbeat)
	if got := run(t, s, "T 1"); got != "RPRT -9\n" || r.sn.MOX {
		t.Fatalf("PTT without operator = %q", got)
	}
	op = "browser-1"
	if got := run(t, s, "T 1", "t"); got != "RPRT 0\n1\n" || r.sn.TxOwner != "browser-1" {
		t.Fatalf("PTT on = %q owner %q", got, r.sn.TxOwner)
	}
	if got := run(t, s, "T 0", "t"); got != "RPRT 0\n0\n" || r.sn.MOX {
		t.Fatalf("PTT off = %q", got)
	}
	// the operator keys from the browser; a CAT "T 0" must not cut it
	_ = r.SetPTT("browser-1", true)
	if got := run(t, s, "T 0"); got != "RPRT 0\n" || !r.sn.MOX {
		t.Fatalf("T 0 cut the operator's TX: %q mox=%v", got, r.sn.MOX)
	}
	_ = r.SetPTT("browser-1", false)
	// CAT keys, TX ends elsewhere (Esc), operator keys manually, CAT polls
	// then sends T 0: the poll forgot the stale CAT key
	run(t, s, "T 1")
	_ = r.SetPTT("", false)
	run(t, s, "t")
	_ = r.SetPTT("browser-1", true)
	run(t, s, "T 0")
	if !r.sn.MOX {
		t.Fatal("stale CAT key released the operator's manual TX")
	}
	_ = r.SetPTT("", false)
	// TX owned by another operator: refused
	_ = r.SetPTT("browser-2", true)
	if got := run(t, s, "T 1"); got != "RPRT -9\n" || r.sn.TxOwner != "browser-2" {
		t.Fatalf("PTT over another owner = %q", got)
	}
}

func TestTCPServer(t *testing.T) {
	r := newFake()
	s := New(r, nil, nil)
	if err := s.Reconfigure(Config{Enabled: true, Listen: "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	rd := bufio.NewReader(c)
	if _, err := c.Write([]byte("F 3573000\nf\n")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"RPRT 0\n", "3573000\n"} {
		got, err := rd.ReadString('\n')
		if err != nil || got != want {
			t.Fatalf("got %q (%v), want %q", got, err, want)
		}
	}
	// disabling closes the listener and the connection
	if err := s.Reconfigure(Config{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if s.Addr() != nil {
		t.Fatal("still listening")
	}
	if _, err := rd.ReadString('\n'); err == nil {
		t.Fatal("connection not closed")
	}
}

// holdingRadio counts the CAT connections holding a sleeping radio awake.
type holdingRadio struct {
	*fakeRadio
	holds, peak int
}

func (h *holdingRadio) Hold() func() {
	h.mu.Lock()
	h.holds++
	h.peak = max(h.peak, h.holds)
	h.mu.Unlock()
	return func() { h.mu.Lock(); h.holds--; h.mu.Unlock() }
}

func (h *holdingRadio) count() (int, int) { h.mu.Lock(); defer h.mu.Unlock(); return h.holds, h.peak }

// Every CAT connection holds the radio awake until it closes (cat.Holder).
func TestConnectionsHoldTheRadio(t *testing.T) {
	r := &holdingRadio{fakeRadio: newFake()}
	s := New(r, nil, nil)
	if err := s.Reconfigure(Config{Enabled: true, Listen: "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	dial := func() (net.Conn, *bufio.Reader) {
		c, err := net.Dial("tcp", s.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		rd := bufio.NewReader(c)
		if _, err := c.Write([]byte("f\n")); err != nil { // served: the hold is taken before the first command
			t.Fatal(err)
		}
		if l, err := rd.ReadString('\n'); err != nil || l != "14074000\n" {
			t.Fatalf("f = %q %v", l, err)
		}
		return c, rd
	}
	a, _ := dial()
	b, _ := dial()
	if n, _ := r.count(); n != 2 {
		t.Fatalf("%d holds with two clients", n)
	}
	a.Close()
	b.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if n, peak := r.count(); n == 0 && peak == 2 {
			break
		}
		if time.Now().After(deadline) {
			n, peak := r.count()
			t.Fatalf("holds %d (peak %d) after both clients left", n, peak)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
