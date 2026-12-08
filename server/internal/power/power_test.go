// SPDX-License-Identifier: GPL-2.0-or-later

package power

import (
	"testing"
	"time"
)

func TestConfigDefaults(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	var c Config
	if c.Usable() {
		t.Fatal("an empty config switches nothing")
	}
	if c.HoldOn() != DefaultHoldOn || c.MinOff() != DefaultMinOff {
		t.Fatalf("defaults %v / %v", c.HoldOn(), c.MinOff())
	}
	if c.payload(true) != "ON" || c.payload(false) != "OFF" {
		t.Fatal("default payloads")
	}
	c = Config{Enabled: true, Topic: " ", HoldOnS: f(90), MinOffS: f(-3), PayloadOn: "1", PayloadOff: "0"}
	if c.Usable() {
		t.Fatal("no topic: not usable")
	}
	c.Topic = "cmnd/relay/POWER"
	if !c.Usable() || c.HoldOn() != 90*time.Second || c.MinOff() != 0 || c.payload(true) != "1" || c.payload(false) != "0" {
		t.Fatalf("config %+v: %v %v", c, c.HoldOn(), c.MinOff())
	}
	if (Config{HoldOnS: f(1e9)}).HoldOn() != maxTime {
		t.Fatal("hold not limited")
	}
}

// A disabled switch never publishes and Set does not block.
func TestSwitchDisabled(t *testing.T) {
	s := New(nil)
	s.Reconfigure(Config{})
	s.Set(true)
	if st := s.Status(); st.Enabled || st.Connected || st.On == nil || !*st.On {
		t.Fatalf("status %+v", st)
	}
	s.Close()
}
