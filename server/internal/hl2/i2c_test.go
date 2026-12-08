// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestI2CCommandEncoding(t *testing.T) {
	if c := I2CCommand(false, 0x1D, 31, 0x21); c != 0x069D1F21 {
		t.Fatalf("write cmd %08x", c)
	}
	if c := I2CCommand(true, 0x41, 0, 0x55); c != 0x07C10000 {
		t.Fatalf("read cmd %08x", c)
	}
}

// Simulator only (no RF): bus-2 reads / writes, busy answers, and status
// telemetry untouched by the command responses that share its slots.
func TestI2CIOBoardSim(t *testing.T) {
	sim, err := NewSimulator(SimConfig{IOBoard: true})
	if err != nil {
		t.Fatal(err)
	}
	sim.Start(context.Background())
	t.Cleanup(func() { _ = sim.Close() })
	c := startClient(t, sim, DefaultControls(), nil)
	ctx := context.Background()

	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	id, err := c.I2CRead(ctx, 0x41, 0)
	if err != nil || id&0xFF != 0xF1 {
		t.Fatalf("IO board ID %08x err %v", id, err)
	}
	if err := c.I2CWrite(ctx, 0x1D, 31, 0x21); err != nil {
		t.Fatal(err)
	}
	if v := sim.PicoReg(31); v != 0x21 {
		t.Fatalf("pico reg 31 = %#x", v)
	}
	fw, err := c.I2CRead(ctx, 0x1D, 9)
	if err != nil || fw&0xFFFF != 0x0301 {
		t.Fatalf("firmware %08x err %v (want 1.3 in the low bytes)", fw, err)
	}
	// busy answers are retried transparently
	sim.SetI2CBusy(2)
	n0 := sim.I2CRequests()
	start := time.Now()
	if err := c.I2CWrite(ctx, 0x1D, 32, 1); err != nil {
		t.Fatalf("write after busy: %v", err)
	}
	if got := sim.I2CRequests() - n0; got != 3 || c.Stats().I2CBusy != 2 || sim.PicoReg(32) != 1 {
		t.Fatalf("busy retry: %d requests, busy %d, reg %d", got, c.Stats().I2CBusy, sim.PicoReg(32))
	}
	t.Logf("write with 2 busy answers took %v", time.Since(start).Round(time.Millisecond))
	// a burst of 20 transactions, serialised
	for i := 0; i < 20; i++ {
		if err := c.I2CWrite(ctx, 0x1D, byte(40+i), byte(i)); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	if sim.PicoReg(59) != 19 {
		t.Fatal("burst lost a write")
	}
	tel := c.Telemetry()
	if tel.FirmwareMajor != 74 || !tel.TxAllow {
		t.Fatalf("status telemetry disturbed by I2C responses: %+v", tel)
	}
	if st := c.Stats(); st.I2CTimeouts != 0 || st.EP6Bad != 0 {
		t.Fatalf("timeouts %d bad %d", st.I2CTimeouts, st.EP6Bad)
	}
	_ = c.Close()
	if _, err := c.I2CRead(ctx, 0x41, 0); !errors.Is(err, ErrI2CStopped) {
		t.Fatalf("read on a closed client: %v", err)
	}
}

// Simulator only: EP4 blocks arrive complete and in order.
func TestWidebandSim(t *testing.T) {
	sim := startSim(t)
	k := DefaultControls()
	c := startClient(t, sim, k, nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	c.SetWideband(true)
	got := 0
	deadline := time.After(3 * time.Second)
	for got < 20 {
		select {
		case b := <-c.Wideband():
			pk := float32(0)
			for _, v := range b {
				pk = max(pk, v, -v)
			}
			if pk == 0 || pk > 1 {
				t.Fatalf("block peak %v", pk)
			}
			c.ReleaseWideband(b)
			got++
		case <-deadline:
			t.Fatalf("only %d wideband blocks in 3 s (stats %+v)", got, c.Stats())
		}
	}
	st := c.Stats()
	t.Logf("EP4 packets %d, blocks %d, dropped %d, restarts %d", st.EP4Packets, st.WidebandBlocks, st.WidebandDropped, st.Restarts)
	if st.Restarts != 1 {
		t.Errorf("enabling wideband should restart the stream once, got %d", st.Restarts)
	}
	c.SetWideband(false)
}
