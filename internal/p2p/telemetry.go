// SPDX-License-Identifier: Apache-2.0
package p2p

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/p2p/protocol/holepunch"
)

// Connectivity stages reported by Telemetry. They follow the order a node
// goes through when it is behind NAT: what AutoNAT says about reachability,
// whether a relay reservation was made, whether DCUtR hole punching was tried,
// and finally which path the connection ended on.
const (
	StageAutoNAT          = "autonat"
	StageRelayReservation = "relay_reservation"
	StageDCUtR            = "dcutr"
	StageConnection       = "connection"
)

// Connection types recorded by the connection stage.
const (
	ConnDirect  = "direct"
	ConnRelayed = "relayed"
)

// StageEvent is one line of connectivity telemetry. Fields that do not apply to
// a stage are left empty and omitted from the JSON.
type StageEvent struct {
	Time   string `json:"time"`
	Stage  string `json:"stage"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
	Peer   string `json:"peer,omitempty"`
	// Attempt is set for DCUtR attempts; zero means not applicable.
	Attempt int `json:"attempt,omitempty"`
	// ElapsedMS is the time the stage took, when the library reports it.
	ElapsedMS int64 `json:"elapsed_ms,omitempty"`
}

// Telemetry writes one JSON object per line to its writer. A nil *Telemetry is
// valid and records nothing, so callers never need to check whether it is on.
type Telemetry struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
}

// NewTelemetry returns a recorder that writes JSON lines to w, or nil when w is
// nil, which turns telemetry off.
func NewTelemetry(w io.Writer) *Telemetry {
	if w == nil {
		return nil
	}
	return &Telemetry{w: w, now: time.Now}
}

// Record writes one stage event. The time is filled in here. Write errors are
// dropped on purpose: diagnostics must never change how the node behaves.
func (t *Telemetry) Record(ev StageEvent) {
	if t == nil {
		return
	}
	ev.Time = t.now().UTC().Format(time.RFC3339Nano)
	line, err := json.Marshal(ev)
	if err != nil {
		return
	}
	line = append(line, '\n')
	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = t.w.Write(line)
}

// ConnectionType names the path a connection took. libp2p marks a connection
// that runs through a circuit relay as limited; anything else is direct.
func ConnectionType(stat network.ConnStats) string {
	if stat.Limited {
		return ConnRelayed
	}
	return ConnDirect
}

// holePunchTracer maps libp2p's hole punching trace onto StageDCUtR. It is
// installed with holepunch.WithTracer and runs inside libp2p's goroutines, so it
// only calls Record, which is safe for concurrent use.
type holePunchTracer struct {
	t *Telemetry
}

// Trace implements holepunch.EventTracer.
func (h holePunchTracer) Trace(evt *holepunch.Event) {
	if h.t == nil || evt == nil {
		return
	}
	peerID := evt.Remote.String()
	switch e := evt.Evt.(type) {
	case *holepunch.HolePunchAttemptEvt:
		h.t.Record(StageEvent{Stage: StageDCUtR, Result: "attempt", Peer: peerID, Attempt: e.Attempt})
	case *holepunch.EndHolePunchEvt:
		ev := StageEvent{Stage: StageDCUtR, Result: "failure", Peer: peerID, ElapsedMS: e.EllapsedTime.Milliseconds(), Reason: e.Error}
		if e.Success {
			ev.Result = "success"
			ev.Reason = ""
		}
		h.t.Record(ev)
	case *holepunch.DirectDialEvt:
		ev := StageEvent{Stage: StageDCUtR, Result: "direct_dial_failure", Peer: peerID, ElapsedMS: e.EllapsedTime.Milliseconds(), Reason: e.Error}
		if e.Success {
			ev.Result = "direct_dial_success"
			ev.Reason = ""
		}
		h.t.Record(ev)
	case *holepunch.ProtocolErrorEvt:
		h.t.Record(StageEvent{Stage: StageDCUtR, Result: "protocol_error", Peer: peerID, Reason: e.Error})
	}
}

// startTelemetry hooks the connection and AutoNAT stages into the host. It does
// nothing when telemetry is off, so a node without it pays no subscription cost.
func (n *Node) startTelemetry() {
	if n.telemetry == nil {
		return
	}
	n.h.Network().Notify(&network.NotifyBundle{
		ConnectedF: func(_ network.Network, c network.Conn) {
			n.telemetry.Record(StageEvent{
				Stage:  StageConnection,
				Result: ConnectionType(c.Stat()),
				Peer:   c.RemotePeer().String(),
				Reason: "remote " + c.RemoteMultiaddr().String(),
			})
		},
	})
	sub, err := n.h.EventBus().Subscribe(new(event.EvtLocalReachabilityChanged))
	if err != nil {
		n.log.Debug("subscribing to reachability", "error", err)
		return
	}
	go func() {
		defer func() { _ = sub.Close() }()
		for {
			select {
			case <-n.ctx.Done():
				return
			case v, ok := <-sub.Out():
				if !ok {
					return
				}
				if e, ok := v.(event.EvtLocalReachabilityChanged); ok {
					n.telemetry.Record(StageEvent{Stage: StageAutoNAT, Result: e.Reachability.String()})
				}
			}
		}
	}()
}
