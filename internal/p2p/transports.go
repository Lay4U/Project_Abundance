// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"fmt"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/net/connmgr"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	quictransport "github.com/libp2p/go-libp2p/p2p/transport/quic"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	ma "github.com/multiformats/go-multiaddr"
)

// newHost builds the libp2p host described by DEVELOPMENT.md §2.3: an Ed25519
// identity, QUIC and TCP transports chosen by the listen addresses, Noise
// channel encryption, yamux (libp2p's default muxer). On top of that it runs
// the NAT-traversal pieces of §4.2: a Circuit Relay v2 client (dialling and
// holding reservations through relays), DCUtR hole punching, and AutoNAT. The
// relay service is not set here; Node starts it only when asked.
func newHost(id *Identity, addrs []ma.Multiaddr, cfg Config, tel *Telemetry) (host.Host, error) {
	mgr, err := connmgr.NewConnManager(1, 24, connmgr.WithGracePeriod(time.Second))
	if err != nil {
		return nil, fmt.Errorf("p2p: connection manager: %w", err)
	}
	limits := rcmgr.DefaultLimits
	mgrLimits, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(limits.AutoScale()))
	if err != nil {
		return nil, fmt.Errorf("p2p: resource manager: %w", err)
	}

	opts := []libp2p.Option{
		libp2p.Identity(id.PrivKey),
		libp2p.ListenAddrs(addrs...),
		libp2p.Security(noise.ID, noise.New),
		libp2p.ConnectionManager(mgr),
		libp2p.ResourceManager(mgrLimits),
		libp2p.EnableRelay(),
		libp2p.EnableHolePunching(holepunch.WithTracer(holePunchTracer{t: tel})),
		// AutoNAT v2 reports reachability per address; the results reach the
		// telemetry as EvtHostReachableAddrsChanged (see telemetry.go).
		libp2p.EnableAutoNATv2(),
	}
	if cfg.Relay.Service {
		// A relay serves AutoNAT dial-backs so that peers behind NAT can learn
		// their own reachability from it.
		opts = append(opts, libp2p.EnableNATService())
	}
	// Relay reservations are made by Node, not by libp2p's autorelay: autorelay
	// drops private addresses from a relay's advertised set, so it never builds a
	// circuit address for a relay on loopback. See Node.keepReservations.
	// The transports follow the listen addresses, so one list decides both what
	// this node answers on and what it can dial: a QUIC-only test node has no
	// TCP fallback hiding a QUIC failure.
	if wantsTransport(addrs, ma.P_TCP) {
		opts = append(opts, libp2p.Transport(tcp.NewTCPTransport))
	}
	if wantsTransport(addrs, ma.P_QUIC_V1) {
		opts = append(opts, libp2p.Transport(quictransport.NewTransport))
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("p2p: creating libp2p host: %w", err)
	}
	return h, nil
}

// parseAddrs turns configured listen addresses into multiaddrs, rejecting an
// address that names no transport.
func parseAddrs(raw []string) ([]ma.Multiaddr, error) {
	out := make([]ma.Multiaddr, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		m, err := ma.NewMultiaddr(s)
		if err != nil {
			return nil, fmt.Errorf("p2p: bad listen address %q: %w", s, err)
		}
		if len(m.Protocols()) == 0 {
			return nil, fmt.Errorf("p2p: listen address %q names no transport", s)
		}
		out = append(out, m)
	}
	return out, nil
}

// wantsTransport reports whether any address uses the given transport protocol.
func wantsTransport(addrs []ma.Multiaddr, proto int) bool {
	for _, a := range addrs {
		for _, p := range a.Protocols() {
			if p.Code == proto {
				return true
			}
		}
	}
	return false
}

// PeerAddr renders an address with its peer ID appended, the form a user types
// into `abundance peer add` and the form the status command prints.
func PeerAddr(id peer.ID, a ma.Multiaddr) string {
	return a.String() + "/p2p/" + id.String()
}

// PeerAddrs renders a whole AddrInfo in the same form.
func PeerAddrs(info peer.AddrInfo) []string {
	out := make([]string, 0, len(info.Addrs))
	for _, a := range info.Addrs {
		out = append(out, PeerAddr(info.ID, a))
	}
	return out
}
