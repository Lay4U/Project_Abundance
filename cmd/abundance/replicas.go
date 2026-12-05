// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
)

// statusProbeTimeout bounds one dial during `status`. A probe that waits longer
// than this on a peer reports that peer as unreachable, which is the answer the
// operator needs.
const statusProbeTimeout = 3 * time.Second

// printPolicy writes the relay and archive settings `status` reports.
func printPolicy(out io.Writer, s settings) {
	if s.RelayService {
		fmt.Fprintf(out, "relay     service on, %d kbps budget per relayed connection\n", s.RelayMaxKbps)
	} else {
		fmt.Fprintln(out, "relay     service off")
	}
	if s.ArchiveMaxGB > 0 {
		fmt.Fprintf(out, "archive   on, up to %d GB of artifacts\n", s.ArchiveMaxGB)
	} else {
		fmt.Fprintln(out, "archive   off")
	}
	fmt.Fprintf(out, "bootstrap %d address(es) in settings\n", len(s.Bootstrap))
}

// reportReplicas probes the saved peers and prints how many reachable copies
// exist of this node's artifacts. With no saved peers, or with --no-probe, it
// says the replica state was not measured instead of guessing.
func reportReplicas(ctx context.Context, out io.Writer, index *store.Index, book *p2p.PeerBook, probe bool) error {
	if !probe {
		fmt.Fprintln(out, "replicas  not probed (--no-probe)")
		return nil
	}
	if book.Len() == 0 {
		fmt.Fprintln(out, "replicas  not probed: no saved peers to ask")
		return nil
	}
	rep, err := probeReplicas(ctx, index, book)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "replicas  %d artifacts, %d held locally, %d peer(s) answered\n", rep.Artifacts, rep.LocalCopies, rep.Peers)
	switch {
	case rep.Artifacts == 0:
		fmt.Fprintln(out, "availability no artifacts referenced yet")
	case !rep.Sufficient():
		fmt.Fprintf(out, "availability insufficient: %d artifact(s) have no reachable holder besides this node\n", len(rep.Unavailable))
	default:
		fmt.Fprintf(out, "availability ok: every artifact has at least %d reachable holder(s)\n", rep.MinHolders())
	}
	return nil
}

// probeReplicas runs an ephemeral node, with its own key rather than the stored
// one, dials each saved peer briefly and asks for its artifact list. It never
// answers as the node that `start` runs.
func probeReplicas(ctx context.Context, index *store.Index, book *p2p.PeerBook) (p2p.ReplicaReport, error) {
	node, err := p2p.NewNode(ctx, p2p.Config{
		Index:            index,
		DisablePubSub:    true,
		DisableReconnect: true,
		RequestTimeout:   statusProbeTimeout,
	})
	if err != nil {
		return p2p.ReplicaReport{}, fmt.Errorf("starting the probe: %w", err)
	}
	defer func() { _ = node.Close() }()
	for _, info := range book.All() {
		dialCtx, cancel := context.WithTimeout(ctx, statusProbeTimeout)
		_ = node.Connect(dialCtx, info) // an unreachable peer is simply not counted
		cancel()
	}
	return node.ReplicaStatus(ctx)
}
