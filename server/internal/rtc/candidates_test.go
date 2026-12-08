// SPDX-License-Identifier: GPL-2.0-or-later

package rtc

import (
	"net"
	"testing"

	"github.com/pion/ice/v4"
)

func TestKeepInterface(t *testing.T) {
	for name, want := range map[string]bool{
		"eth0": true, "enp3s0": true, "wg0": true, "tailscale0": true,
		"docker0": false, "br-352a610ed8a5": false, "veth12ab": false, "virbr0": false,
	} {
		if got := keepInterface(name, nil); got != want {
			t.Errorf("keepInterface(%q) = %v, want %v", name, got, want)
		}
	}
	if keepInterface("eth0", []string{"wg0"}) || !keepInterface("wg0", []string{"eth0", "wg0"}) {
		t.Error("explicit allow list not honoured")
	}
}

type fixedMux struct {
	ice.UDPMux
	addrs []net.Addr
}

func (m fixedMux) GetListenAddresses() []net.Addr { return m.addrs }

func TestFilteredMuxLoopbackAndFallback(t *testing.T) {
	lo := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	other := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 50000} // TEST-NET-1, not a local interface
	m := filteredMux{UDPMux: fixedMux{addrs: []net.Addr{lo, other}}}
	if got := m.GetListenAddresses(); len(got) != 1 || got[0] != other {
		t.Fatalf("loopback not dropped: %v", got)
	}
	m.loopback = true
	if got := m.GetListenAddresses(); len(got) != 2 {
		t.Fatalf("loopback dropped although enabled: %v", got)
	}
	// everything filtered -> fall back to the unfiltered list
	m = filteredMux{UDPMux: fixedMux{addrs: []net.Addr{lo}}}
	if got := m.GetListenAddresses(); len(got) != 1 {
		t.Fatalf("no fallback: %v", got)
	}
}
