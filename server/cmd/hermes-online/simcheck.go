// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
)

// runSimCheck starts the built-in HL2 simulator on localhost, discovers it,
// streams for d at the given rate and fails on any lost / bad packet.
func runSimCheck(rate int, d time.Duration) int {
	ctx := context.Background()
	sim, err := hl2.NewSimulator(hl2.SimConfig{})
	if err != nil {
		fmt.Printf("FAIL  simulator: %v\n", err)
		return 1
	}
	sim.Start(ctx)
	defer sim.Close()

	radios, err := hl2.Discover(ctx, hl2.DiscoveryOptions{Host: sim.Addr(), StopAtFirst: true})
	if err != nil || len(radios) == 0 || !radios[0].IsHL2 {
		fmt.Printf("FAIL  discovery: %v (%d replies)\n", err, len(radios))
		return 1
	}
	fmt.Printf("OK    discovery: %s\n", radios[0])

	k := hl2.DefaultControls()
	k.SampleRate = rate
	c, err := hl2.NewClient(hl2.Config{Radio: radios[0].Addr, Controls: k})
	if err != nil {
		fmt.Printf("FAIL  client: %v\n", err)
		return 1
	}
	if err := c.Start(ctx); err != nil {
		fmt.Printf("FAIL  client: %v\n", err)
		return 1
	}
	defer c.Close()

	deadline := time.Now().Add(3 * time.Second)
	for c.State() != hl2.StateRunning {
		if time.Now().After(deadline) {
			fmt.Println("FAIL  stream did not start within 3 s")
			return 1
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := c.Stats()
	time.Sleep(d)
	st := c.Stats()
	tm := c.Telemetry()
	ep6 := st.EP6Packets - start.EP6Packets
	ep2 := st.EP2Packets - start.EP2Packets
	spp := hl2.SamplesPerPacket(1)
	expected := float64(rate) / float64(spp) * d.Seconds()

	fmt.Printf("      rate %d Hz, %v: EP6 %d packets (expected ~%.0f), EP2 %d packets, lost %d, out-of-order %d, bad %d, restarts %d\n",
		rate, d, ep6, expected, ep2, st.EP6Lost, st.EP6OutOfOrder, st.EP6Bad, st.Restarts)
	fmt.Printf("      telemetry: temp %.1f C, fwd %.2f W, SWR %.2f, ADC clip %v, status words %v\n",
		tm.TempC, tm.FwdW, tm.SWR, tm.ADCClip, tm.Updates)
	ss := sim.Stats()
	fmt.Printf("      simulator: EP6 sent %d, EP2 received %d, EP2 sequence errors %d\n", ss.EP6Sent, ss.EP2Packets, ss.EP2SeqErrors)

	switch {
	case st.EP6Lost != 0 || st.EP6OutOfOrder != 0 || st.EP6Bad != 0 || st.Restarts != 0 || ss.EP2SeqErrors != 0:
		fmt.Println("FAIL  packet loss or stream errors")
		return 1
	case float64(ep6) < 0.9*expected:
		fmt.Println("FAIL  EP6 rate too low")
		return 1
	}
	fmt.Println("OK    sim-check: 0 lost packets")
	return 0
}
