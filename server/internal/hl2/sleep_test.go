// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"testing"
	"time"
)

// Sleep stops the stream both ways (the simulator stops sending EP6, the
// client stops sending EP2); Wake restarts it with the controls changed in the
// meantime. Neither counts as a restart.
func TestSleepWake(t *testing.T) {
	sim := startSim(t)
	c := startClient(t, sim, DefaultControls(), nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })

	c.Sleep()
	waitFor(t, "asleep", 2*time.Second, func() bool { return c.State() == StateSleeping && !sim.State().Running })
	time.Sleep(50 * time.Millisecond) // packets still in flight
	s0, sim0 := c.Stats(), sim.Stats()
	time.Sleep(400 * time.Millisecond)
	s1, sim1 := c.Stats(), sim.Stats()
	if s1.EP6Packets != s0.EP6Packets || s1.EP2Packets != s0.EP2Packets || sim1.EP6Sent != sim0.EP6Sent || sim1.EP2Packets != sim0.EP2Packets {
		t.Fatalf("traffic while asleep: client ep6 %d→%d ep2 %d→%d, simulator ep6 %d→%d ep2 %d→%d",
			s0.EP6Packets, s1.EP6Packets, s0.EP2Packets, s1.EP2Packets, sim0.EP6Sent, sim1.EP6Sent, sim0.EP2Packets, sim1.EP2Packets)
	}
	if c.State() != StateSleeping {
		t.Fatalf("state %v after 400 ms asleep (the RX timeout must not restart a sleeping stream)", c.State())
	}

	c.SetRxFreq(0, 14_200_000) // tuned while asleep (a CAT client would wake it first, this is the client alone)
	c.Wake()
	waitFor(t, "running again", 3*time.Second, func() bool { return c.State() == StateRunning && sim.State().Running })
	waitFor(t, "EP6 and EP2 flowing", 2*time.Second, func() bool {
		s := c.Stats()
		return s.EP6Packets > s1.EP6Packets+20 && s.EP2Packets > s1.EP2Packets+5
	})
	waitFor(t, "the new frequency in the radio", 2*time.Second, func() bool { return sim.State().Controls.RxFreqHz[0] == 14_200_000 })
	if s := c.Stats(); s.Restarts != 0 || s.Sleeps != 1 {
		t.Fatalf("restarts %d sleeps %d, want 0 and 1", s.Restarts, s.Sleeps)
	}
}

// Bursts of Sleep / Wake end in the state asked for last, without counting
// restarts; Close works while asleep and stops the simulator stream.
func TestSleepWakeBursts(t *testing.T) {
	sim := startSim(t)
	c := startClient(t, sim, DefaultControls(), nil)
	waitFor(t, "running", 3*time.Second, func() bool { return c.State() == StateRunning })
	for i := 0; i < 30; i++ {
		c.Sleep()
		time.Sleep(time.Duration(i%4) * 3 * time.Millisecond)
		c.Wake()
		time.Sleep(time.Duration(i%3) * 2 * time.Millisecond)
	}
	waitFor(t, "running after the bursts", 3*time.Second, func() bool { return c.State() == StateRunning && sim.State().Running })
	time.Sleep(200 * time.Millisecond)
	if c.State() != StateRunning {
		t.Fatalf("state %v, want running", c.State())
	}
	c.Wake()
	c.Sleep()
	waitFor(t, "asleep after the last Sleep", 3*time.Second, func() bool { return c.State() == StateSleeping && !sim.State().Running })
	if r := c.Stats().Restarts; r != 0 {
		t.Fatalf("%d restarts counted for sleep / wake", r)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if c.State() != StateStopped {
		t.Fatalf("state %v after Close", c.State())
	}
}

// Asleep while the radio does not answer: the client stops retrying (nothing
// is sent to the address) and starts again on Wake.
func TestSleepWhileStarting(t *testing.T) {
	sim := startSim(t)
	sim.Pause(true) // the radio sends no EP6: the client keeps retrying the start
	c := startClient(t, sim, DefaultControls(), func(cfg *Config) { cfg.StartTimeout = 200 * time.Millisecond })
	waitFor(t, "starting", time.Second, func() bool { return c.State() == StateStarting })
	waitFor(t, "a retry", 2*time.Second, func() bool { return sim.Stats().Starts > 1 })
	c.Sleep()
	waitFor(t, "asleep", 2*time.Second, func() bool { return c.State() == StateSleeping })
	time.Sleep(50 * time.Millisecond)
	s0 := sim.Stats()
	time.Sleep(700 * time.Millisecond)
	if s1 := sim.Stats(); s1.Starts != s0.Starts || s1.Stops != s0.Stops || s1.EP2Packets != s0.EP2Packets {
		t.Fatalf("sent while asleep: starts %d→%d stops %d→%d ep2 %d→%d", s0.Starts, s1.Starts, s0.Stops, s1.Stops, s0.EP2Packets, s1.EP2Packets)
	}
	sim.Pause(false)
	c.Wake()
	waitFor(t, "running after wake", 3*time.Second, func() bool { return c.State() == StateRunning })
}
