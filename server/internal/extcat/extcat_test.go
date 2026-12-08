// SPDX-License-Identifier: GPL-2.0-or-later

package extcat

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestExtCATTCPProtocol(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var cmds []string
	var tripMask = "0"
	var zzzs = "0"

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					cmd, err := readFrame(c)
					if err != nil {
						return
					}
					mu.Lock()
					cmds = append(cmds, cmd)
					tm := tripMask
					zs := zzzs
					if cmd == "ZZTU1;" {
						zzzs = "1"
					} else if cmd == "ZZTU0;" {
						zzzs = "0"
					} else if cmd == "ZZZA32;" {
						tripMask = "0"
					}
					mu.Unlock()
					switch cmd {
					case "ZZZA;":
						_, _ = c.Write([]byte("ZZZA" + tm + ";"))
					case "ZZZS;":
						_, _ = c.Write([]byte("ZZZS" + zs + ";"))
					}
				}
			}(c)
		}
	}()

	var trippedReason string
	var tripMu sync.Mutex
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc := New(ctx, Config{
		Enabled:         true,
		Transport:       "tcp",
		Address:         ln.Addr().String(),
		PollIntervalMs:  200,
		InterlockOnTrip: true,
		FollowFreq:      true,
		FollowAnt:       true,
	}, Hooks{
		OnTrip: func(r string) {
			tripMu.Lock()
			trippedReason = r
			tripMu.Unlock()
		},
	})
	defer svc.Close()

	svc.SetFreqHz(14_074_000)
	svc.SetAntennas(1, 2)

	deadline := time.Now().Add(3 * time.Second)
	hasCmd := func(want string) bool {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range cmds {
			if c == want {
				return true
			}
		}
		return false
	}
	for time.Now().Before(deadline) {
		if svc.State().Connected && hasCmd("ZZFT00014074000;") && hasCmd("ZZOC3;") && hasCmd("ZZOZ2;") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !svc.State().Connected || !hasCmd("ZZFT00014074000;") || !hasCmd("ZZOC3;") || !hasCmd("ZZOZ2;") {
		t.Fatalf("missing commands or not connected: st=%+v", svc.State())
	}

	if err := svc.Tune(true); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !hasCmd("ZZTU1;") {
		time.Sleep(15 * time.Millisecond)
	}
	if !hasCmd("ZZTU1;") {
		t.Fatalf("expected ZZTU1; command")
	}

	// Simulate PA trip returned by ZZZA; poll.
	mu.Lock()
	tripMask = "4"
	mu.Unlock()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tripMu.Lock()
		tr := trippedReason
		tripMu.Unlock()
		if tr != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	tripMu.Lock()
	tr := trippedReason
	tripMu.Unlock()
	if !strings.Contains(tr, "0x4") || svc.State().TripMask != 4 {
		t.Fatalf("expected trip callback 0x4, got reason=%q mask=%d", tr, svc.State().TripMask)
	}

	if err := svc.ResetTrip(); err != nil {
		t.Fatal(err)
	}
	if !hasCmd("ZZZA32;") || svc.State().TripMask != 0 {
		t.Fatalf("expected ZZZA32; reset and mask=0, got mask=%d", svc.State().TripMask)
	}
}
