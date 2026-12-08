// SPDX-License-Identifier: GPL-2.0-or-later

package rtc

import (
	"net"
	"strings"

	"github.com/pion/ice/v4"
)

// virtualIfacePrefixes are host-local bridges (Docker, libvirt, veth pairs):
// a remote browser can never reach them, but with the mux socket bound to
// 0.0.0.0 pion would advertise one host candidate per interface — a Docker
// host easily has a dozen, and the browser probes every one of them.
var virtualIfacePrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "kube-", "lxcbr", "lxdbr"}

// keepInterface reports whether candidates of interface name are advertised.
// allow, when non-empty, is the explicit list (WEBRTC_INTERFACES).
func keepInterface(name string, allow []string) bool {
	if len(allow) > 0 {
		for _, a := range allow {
			if a == name {
				return true
			}
		}
		return false
	}
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	return true
}

// filteredMux narrows the addresses the mux reports for host candidates.
type filteredMux struct {
	ice.UDPMux
	allow    []string
	loopback bool
}

func (m filteredMux) GetListenAddresses() []net.Addr {
	all := m.UDPMux.GetListenAddresses()
	ifaces, err := net.Interfaces()
	if err != nil {
		return all
	}
	keepIP := map[string]bool{}
	for _, ifc := range ifaces {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		keep := keepInterface(ifc.Name, m.allow)
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok {
				keepIP[ipn.IP.String()] = keep
			}
		}
	}
	out := make([]net.Addr, 0, len(all))
	for _, a := range all {
		ua, ok := a.(*net.UDPAddr)
		if !ok {
			out = append(out, a)
			continue
		}
		if ua.IP.IsLoopback() {
			if m.loopback {
				out = append(out, a)
			}
			continue
		}
		if keep, known := keepIP[ua.IP.String()]; !known || keep {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return all // never leave the browser without a candidate
	}
	return out
}
