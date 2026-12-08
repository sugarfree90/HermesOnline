// SPDX-License-Identifier: GPL-2.0-or-later

package cat

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func (f *fakeRadio) SetTune(owner string, on bool) error {
	if err := f.SetPTT(owner, on); err != nil {
		return err
	}
	f.mu.Lock()
	f.sn.Tune = on
	f.mu.Unlock()
	return nil
}

type tciClient struct {
	t   *testing.T
	c   *websocket.Conn
	ctx context.Context
}

func dialTCI(t *testing.T, s *TCIServer) *tciClient {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return &tciClient{t: t, c: c, ctx: ctx}
}

func (k *tciClient) send(msg string) {
	if err := k.c.Write(k.ctx, websocket.MessageText, []byte(msg)); err != nil {
		k.t.Fatal(err)
	}
}

// until reads messages until one equals want, returning everything read.
func (k *tciClient) until(want string) []string {
	k.t.Helper()
	var got []string
	for {
		_, b, err := k.c.Read(k.ctx)
		if err != nil {
			k.t.Fatalf("waiting for %q: %v (got %q)", want, err, got)
		}
		got = append(got, string(b))
		if string(b) == want {
			return got
		}
	}
}

func TestTCIInitAndControl(t *testing.T) {
	f := newFake()
	s := NewTCI(f, func() string { return "op" }, testLogf(t))
	k := dialTCI(t, s)
	init := strings.Join(k.until("ready;"), "")
	for _, want := range []string{"protocol:ExpertSDR3", "device:HermesLite2;", "vfo:0,0,14074000;", "vfo:0,1,14076000;", "modulation:0,USB;", "trx:0,false;", "drive:0,50;"} {
		if !strings.Contains(init, want) {
			t.Errorf("init lacks %q: %s", want, init)
		}
	}

	k.send("vfo:0,0,7150000;")
	k.until("vfo:0,0,7150000;")
	k.send("modulation:0,lsb;")
	k.until("modulation:0,LSB;")
	k.send("vfo:0,1,7152000;split_enable:0,true;")
	k.until("split_enable:0,true;")
	k.send("drive:0,30;")
	k.until("drive:0,30;")
	k.send("rx_filter_band:0,-2800,-200;")
	k.until("rx_filter_band:0,-2800,-200;")
	k.send("rx_smeter:0,0;")
	k.until("rx_smeter:0,0,-73;")
	sn := f.Snapshot()
	if sn.VFOA != 7_150_000 || sn.VFOB != 7_152_000 || sn.Mode != "LSB" || !sn.Split || sn.Drive != 0.3 || sn.Low != -2800 {
		t.Errorf("radio %+v", sn)
	}

	// a change made elsewhere (the browser) is reported
	_ = f.SetFreq("a", 14_200_000)
	k.until("vfo:0,0,14200000;")
}

func TestTCIPTTPolicy(t *testing.T) {
	f := newFake()
	op := "op"
	s := NewTCI(f, func() string { return op }, testLogf(t))
	k := dialTCI(t, s)
	k.until("ready;")

	// PTT off in the settings: refused
	k.send("trx:0,true;")
	k.until("trx:0,false;")
	if f.Snapshot().MOX {
		t.Fatal("keyed without allow_ptt")
	}

	s.mu.Lock()
	s.cfg.AllowPTT = true
	s.mu.Unlock()

	// audio over TCI: refused (the browser microphone would transmit)
	k.send("trx:0,true,tci;")
	k.until("trx:0,false;")
	if f.Snapshot().MOX {
		t.Fatal("keyed for TCI audio")
	}

	// keyed on behalf of the browser operator, released by TCI
	k.send("trx:0,true;")
	k.until("trx:0,true;")
	if sn := f.Snapshot(); !sn.MOX || sn.TxOwner != "op" {
		t.Fatalf("not keyed for the operator: %+v", sn)
	}
	k.send("trx:0,false;")
	k.until("trx:0,false;")
	if f.Snapshot().MOX {
		t.Fatal("not released")
	}

	// the operator's own TX is never cut by TCI
	_ = f.SetPTT("op", true)
	k.send("trx:0,false;")
	k.until("trx:0,true;")
	if !f.Snapshot().MOX {
		t.Fatal("TCI cut the operator's TX")
	}
	_ = f.SetPTT("op", false)
	k.send("trx:0;")
	k.until("trx:0,false;")

	// tune carrier
	k.send("tune:0,true;")
	k.until("tune:0,true;")
	k.send("tune:0,false;")
	k.until("tune:0,false;")
	if f.Snapshot().MOX {
		t.Fatal("tune not released")
	}

	// no browser operator: refused
	op = ""
	k.send("trx:0,true;")
	k.until("trx:0,false;")
	if f.Snapshot().MOX {
		t.Fatal("keyed with no operator")
	}
}

func TestTCIReconfigureAndClose(t *testing.T) {
	s := NewTCI(newFake(), nil, testLogf(t))
	if err := s.Reconfigure(TCIConfig{Enabled: true, Listen: "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	addr := s.Addr()
	if addr == nil {
		t.Fatal("not listening")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://"+addr.String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if _, b, err := c.Read(ctx); err != nil || !strings.HasPrefix(string(b), "protocol:") {
		t.Fatalf("first message %q, %v", b, err)
	}
	s.Close()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			break // the client is dropped
		}
	}
	if ctx.Err() != nil {
		t.Fatal("client not dropped on Close")
	}
	if s.Addr() != nil {
		t.Fatal("still listening")
	}
	if err := s.Reconfigure(TCIConfig{Enabled: false}); err != nil {
		t.Fatal(err)
	}
}

// testLogf logs through t until the test ends: a server goroutine may still
// log a disconnect after that, and t.Logf then is a data race.
func testLogf(t *testing.T) func(string, ...any) {
	var mu sync.Mutex
	done := false
	t.Cleanup(func() { mu.Lock(); done = true; mu.Unlock() })
	return func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		if !done {
			t.Logf(f, a...)
		}
	}
}
