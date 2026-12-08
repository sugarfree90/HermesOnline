// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

// DefaultPort is the Protocol 1 UDP port of the radio.
const DefaultPort = 1024

// Board IDs (discovery reply byte 10).
const (
	BoardHermes       = 0x01
	BoardHermesLite   = 0x06
	hl2VersionMinimum = 40 // board 0x06 with gateware >= 40 is an HL2, else ANAN-10E/Hermes II
)

// Radio is a parsed discovery reply.
type Radio struct {
	Addr         netip.AddrPort // where the reply came from (send P1 here)
	MAC          net.HardwareAddr
	Busy         bool // 0x03: already streaming to some client
	BoardID      byte
	VersionMajor byte // byte 9
	VersionMinor byte // byte 21 (HL2)
	NumRx        int  // byte 19: receivers (DDCs) in the gateware
	FixedIP      netip.Addr
	IsHL2        bool
}

func (r Radio) String() string {
	kind := "HPSDR"
	if r.IsHL2 {
		kind = "Hermes-Lite 2"
	}
	state := "idle"
	if r.Busy {
		state = "busy"
	}
	return fmt.Sprintf("%s %s mac=%s gateware=%d.%d rx=%d (%s)", kind, r.Addr, r.MAC, r.VersionMajor, r.VersionMinor, r.NumRx, state)
}

// ParseDiscoveryReply decodes a 60-byte EF FE 02/03 reply.
func ParseDiscoveryReply(b []byte, from netip.AddrPort) (Radio, error) {
	if len(b) < 24 {
		return Radio{}, errors.New("hl2: discovery reply too short")
	}
	if b[0] != 0xEF || b[1] != 0xFE || (b[2] != 0x02 && b[2] != 0x03) {
		return Radio{}, errors.New("hl2: not a discovery reply")
	}
	r := Radio{
		Addr:         from,
		MAC:          net.HardwareAddr(append([]byte(nil), b[3:9]...)),
		Busy:         b[2] == 0x03,
		BoardID:      b[10],
		VersionMajor: b[9],
		NumRx:        int(b[19]),
		VersionMinor: b[21],
	}
	r.IsHL2 = r.BoardID == BoardHermesLite && r.VersionMajor >= hl2VersionMinimum
	if r.IsHL2 && b[11]&0x80 != 0 {
		r.FixedIP = netip.AddrFrom4([4]byte{b[13], b[14], b[15], b[16]})
	}
	return r, nil
}

// BuildDiscoveryReply builds the 60-byte reply the HL2 gateware sends
// (usopenhpsdr1.v), for the simulator.
func BuildDiscoveryReply(buf []byte, r Radio) []byte {
	b := buf[:DiscoveryReply]
	clear(b)
	b[0], b[1] = 0xEF, 0xFE
	b[2] = 0x02
	if r.Busy {
		b[2] = 0x03
	}
	copy(b[3:9], r.MAC)
	b[9] = r.VersionMajor
	b[10] = r.BoardID
	b[19] = byte(r.NumRx)
	b[20] = r.BoardID & 0x3F
	b[21] = r.VersionMinor
	return b
}

// DiscoveryOptions controls Discover.
type DiscoveryOptions struct {
	// Host, if valid, is queried directly (unicast) and broadcast is
	// skipped: the HL2_HOST setting, or the simulator address in tests.
	Host netip.AddrPort
	// Port for broadcasts (default 1024).
	Port uint16
	// Timeout waits for replies after the last request (default 500 ms).
	Timeout time.Duration
	// Attempts and Interval between requests (default 3 x 50 ms).
	Attempts int
	Interval time.Duration
	// StopAtFirst returns as soon as one HL2 answered.
	StopAtFirst bool
}

// Discover finds radios on the LAN (or at opts.Host). Non-HL2 boards are
// returned too, with IsHL2 false.
func Discover(ctx context.Context, opts DiscoveryOptions) ([]Radio, error) {
	if opts.Port == 0 {
		opts.Port = DefaultPort
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 500 * time.Millisecond
	}
	if opts.Attempts <= 0 {
		opts.Attempts = 3
	}
	if opts.Interval <= 0 {
		opts.Interval = 50 * time.Millisecond
	}

	var targets []netip.AddrPort
	if opts.Host.IsValid() {
		targets = []netip.AddrPort{opts.Host}
	} else {
		for _, a := range BroadcastAddrs() {
			targets = append(targets, netip.AddrPortFrom(a, opts.Port))
		}
		targets = append(targets, netip.AddrPortFrom(netip.AddrFrom4([4]byte{255, 255, 255, 255}), opts.Port))
	}

	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, fmt.Errorf("hl2: discovery socket: %w", err)
	}
	defer conn.Close()
	// Go enables SO_BROADCAST on every IPv4 UDP socket, so no extra setup.

	req := BuildDiscovery(make([]byte, DiscoverySize))
	go func() {
		for i := 0; i < opts.Attempts; i++ {
			for _, t := range targets {
				_, _ = conn.WriteToUDPAddrPort(req, t) // unreachable interfaces are expected
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(opts.Interval):
			}
		}
	}()

	deadline := time.Now().Add(time.Duration(opts.Attempts-1)*opts.Interval + opts.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	seen := map[string]bool{}
	var radios []Radio
	buf := make([]byte, 1500)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return radios, err
		}
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return radios, nil
			}
			return radios, err
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		r, err := ParseDiscoveryReply(buf[:n], from)
		if err != nil || seen[r.MAC.String()] {
			continue
		}
		seen[r.MAC.String()] = true
		radios = append(radios, r)
		if opts.StopAtFirst && r.IsHL2 {
			return radios, nil
		}
		if ctx.Err() != nil {
			return radios, ctx.Err()
		}
	}
}

// BroadcastAddrs returns the IPv4 directed-broadcast address of every up,
// broadcast-capable interface that is not loopback or a tunnel (WireGuard,
// tun/tap, Tailscale, ZeroTier, point-to-point links).
func BroadcastAddrs() []netip.Addr {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []netip.Addr
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 ||
			ifc.Flags&net.FlagPointToPoint != 0 || ifc.Flags&net.FlagBroadcast == 0 || isTunnelName(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipn.IP.To4()
			if ip4 == nil || len(ipn.Mask) != net.IPv4len {
				continue
			}
			var b [4]byte
			for i := range b {
				b[i] = ip4[i] | ^ipn.Mask[i]
			}
			out = append(out, netip.AddrFrom4(b))
		}
	}
	return out
}

func isTunnelName(name string) bool {
	n := strings.ToLower(name)
	for _, p := range []string{"tun", "tap", "wg", "tailscale", "zt", "ppp", "utun", "ipsec", "docker", "veth", "br-"} {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}
