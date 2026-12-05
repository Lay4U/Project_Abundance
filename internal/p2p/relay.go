// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"fmt"
	"sort"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"
)

// RelayConfig is the NAT-traversal policy of one node. A zero value is a node
// that dials directly and relays nothing, which is the P1-a behaviour.
type RelayConfig struct {
	// Service makes this node a Circuit Relay v2 server for peers that cannot be
	// dialled directly. It is opt-in because it spends this node's bandwidth.
	Service bool
	// MaxKbps caps the traffic the relay service carries. It is required when
	// Service is set. See relayLimit for what the cap does and does not enforce.
	MaxKbps int
	// AllowPrivateAddrs lets the relay advertise private and loopback addresses
	// in reservations. The default, public addresses only, is right for an
	// internet relay; a LAN relay or the loopback test needs this set.
	AllowPrivateAddrs bool
	// StaticRelays are multiaddrs (with /p2p/ID) of relays this node reserves a
	// slot on, so that it stays reachable while behind NAT.
	StaticRelays []string
}

// relayCircuitDuration is how long one relayed connection may live before
// relayv2 resets it; it matches the library default.
const relayCircuitDuration = 2 * time.Minute

// relayLimit converts a kbps cap into the per-circuit byte budget that relayv2
// enforces. Circuit v2 has no rate limiter, only a limit on data per circuit
// (per direction) and on circuit lifetime, so the cap bounds how much one
// relayed connection may carry in its lifetime. It is not live rate shaping.
func relayLimit(maxKbps int) *relayv2.RelayLimit {
	bytesPerCircuit := int64(maxKbps) * 1000 / 8 * int64(relayCircuitDuration/time.Second)
	return &relayv2.RelayLimit{Duration: relayCircuitDuration, Data: bytesPerCircuit}
}

// validateRelayConfig rejects a relay service with no budget. An unlimited
// relay is the one thing the opt-in exists to prevent.
func validateRelayConfig(rc RelayConfig) error {
	if rc.Service && rc.MaxKbps <= 0 {
		return fmt.Errorf("p2p: relay service needs a positive MaxKbps")
	}
	return nil
}

// parseRelays turns static relay multiaddrs into the AddrInfo the autorelay
// subsystem dials. Each entry must name its relay's peer ID.
func parseRelays(raw []string) ([]peer.AddrInfo, error) {
	out := make([]peer.AddrInfo, 0, len(raw))
	for _, s := range raw {
		info, err := peer.AddrInfoFromString(s)
		if err != nil {
			return nil, fmt.Errorf("p2p: relay address %q: %w", s, err)
		}
		out = append(out, *info)
	}
	return out, nil
}

// startRelayService runs the circuit v2 relay on this node's host when the
// policy asks for it. It returns nil when the node is not a relay.
func startRelayService(n *Node, rc RelayConfig) (*relayv2.Relay, error) {
	if !rc.Service {
		return nil, nil
	}
	opts := []relayv2.Option{relayv2.WithLimit(relayLimit(rc.MaxKbps))}
	if rc.AllowPrivateAddrs {
		opts = append(opts, relayv2.WithReservationAddressFilter(func(ma.Multiaddr) bool { return true }))
	}
	rel, err := relayv2.New(n.h, opts...)
	if err != nil {
		return nil, fmt.Errorf("p2p: starting relay service: %w", err)
	}
	return rel, nil
}

// reservationRenewMargin renews a relay reservation this long before it expires.
const reservationRenewMargin = time.Minute

// relayReservation is one slot this node holds on a relay.
type relayReservation struct {
	relay   peer.AddrInfo
	expires time.Time
}

// keepReservations holds a reservation on each static relay and renews it before
// it expires. It runs on its own clock, not the reconnect loop, so a node with
// DisableReconnect still keeps its reservations.
func (n *Node) keepReservations(relays []peer.AddrInfo) {
	defer close(n.resDone)
	t := time.NewTicker(n.watch)
	defer t.Stop()
	for {
		n.reserveRelays(relays)
		select {
		case <-n.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reserveRelays connects to each relay that lacks a live reservation and asks it
// for one. A relay that cannot be reached is retried on the next tick.
func (n *Node) reserveRelays(relays []peer.AddrInfo) {
	now := time.Now()
	for _, info := range relays {
		n.mu.Lock()
		cur, held := n.reservations[info.ID]
		n.mu.Unlock()
		if held && now.Before(cur.expires.Add(-reservationRenewMargin)) {
			continue
		}
		if err := n.Connect(n.ctx, info); err != nil {
			n.log.Debug("reaching a relay", "relay", shortID(info.ID.String()), "error", err)
			n.telemetry.Record(StageEvent{Stage: StageRelayReservation, Result: "unreachable", Peer: info.ID.String(), Reason: err.Error()})
			continue
		}
		res, err := client.Reserve(n.ctx, n.h, info)
		if err != nil {
			n.log.Debug("reserving a relay slot", "relay", shortID(info.ID.String()), "error", err)
			n.telemetry.Record(StageEvent{Stage: StageRelayReservation, Result: "failed", Peer: info.ID.String(), Reason: err.Error()})
			continue
		}
		n.telemetry.Record(StageEvent{Stage: StageRelayReservation, Result: "reserved", Peer: info.ID.String(), Reason: "expires " + res.Expiration.UTC().Format(time.RFC3339)})
		n.mu.Lock()
		n.reservations[info.ID] = relayReservation{relay: info, expires: res.Expiration}
		n.mu.Unlock()
	}
}

// RelayAddrs are the circuit addresses peers can dial this node on while it holds
// a reservation: the relay's address, then /p2p-circuit, then this node's ID.
// Node does not publish them anywhere; the operator hands them out.
func (n *Node) RelayAddrs() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	var out []string
	for _, r := range n.reservations {
		if !now.Before(r.expires) {
			continue
		}
		for _, a := range r.relay.Addrs {
			out = append(out, PeerAddr(r.relay.ID, a)+"/p2p-circuit/p2p/"+n.id.ID.String())
		}
	}
	sort.Strings(out)
	return out
}
