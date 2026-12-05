// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/store"
	absync "github.com/project-abundance/abundance/internal/sync"
	"github.com/project-abundance/abundance/protocol"
)

// This file is TASK_P1-b's acceptance slice: DHT bootstrap with a dead entry
// (DEVELOPMENT.md §15 A02), a device that only reaches its peer through a relay
// (A03, in-process and on loopback only), partition and rejoin (A04), and
// archive loss and recovery from another replica (A07). Every host binds
// 127.0.0.1 inside this test process.

// startCustom builds a node with the P1-b knobs. It reports the error instead of
// failing the test, so a test can assert that a bad configuration is refused.
func startCustom(t *testing.T, name string, tweak func(*Config)) (*testNode, error) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("%s: mkdir: %v", name, err)
	}
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatalf("%s: NewCAS: %v", name, err)
	}
	index, err := store.OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("%s: OpenIndex: %v", name, err)
	}
	t.Cleanup(func() { _ = index.Close() })
	cfg := Config{
		Index:            index,
		PeerFile:         filepath.Join(dir, "peers.json"),
		ListenAddrs:      []string{"/ip4/127.0.0.1/tcp/0"},
		NetworkID:        testNetworkID,
		DisablePubSub:    true,
		DisableReconnect: true,
		ReconnectBase:    100 * time.Millisecond,
		ReconnectMax:     2 * time.Second,
		RequestTimeout:   10 * time.Second,
		WatchInterval:    200 * time.Millisecond,
	}
	if tweak != nil {
		tweak(&cfg)
	}
	node, err := NewNode(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { _ = node.Close() })
	return &testNode{t: t, name: name, dir: dir, index: index, node: node, peerFile: cfg.PeerFile}, nil
}

// mustStart is startCustom for a node the test needs to exist.
func mustStart(t *testing.T, name string, tweak func(*Config)) *testNode {
	t.Helper()
	n, err := startCustom(t, name, tweak)
	if err != nil {
		t.Fatalf("%s: NewNode: %v", name, err)
	}
	return n
}

// withDHT turns on discovery for a node and, when given, its bootstrap list.
func withDHT(boot ...string) func(*Config) {
	return func(c *Config) {
		c.DHT = true
		c.BootstrapPeers = boot
	}
}

// TestDeadBootstrapEntryStillJoins is A02: the first bootstrap entry answers
// nothing, the second is live, and the joining node still reaches the network.
func TestDeadBootstrapEntryStillJoins(t *testing.T) {
	live := mustStart(t, "live", withDHT())
	deadID, err := NewIdentity()
	if err != nil {
		t.Fatalf("dead identity: %v", err)
	}
	dead := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", freePort(t), deadID.ID)
	joiner := mustStart(t, "joiner", withDHT(dead, live.firstAddr()))

	waitFor(t, "the joiner to reach the live bootstrap peer", func() bool {
		return joiner.node.IsConnected(live.node.PeerID()) && joiner.node.RoutingTableSize() > 0
	})
}

// TestCampaignProviderRecordIsFoundThroughDHT advertises a campaign on one node
// and finds it from another that knows only the bootstrap peer.
func TestCampaignProviderRecordIsFoundThroughDHT(t *testing.T) {
	hub := mustStart(t, "hub", withDHT())
	provider := mustStart(t, "provider", withDHT(hub.firstAddr()))
	seeker := mustStart(t, "seeker", withDHT(hub.firstAddr()))
	waitForConnected(t, provider, hub.node.PeerID())
	waitForConnected(t, seeker, hub.node.PeerID())

	campaign := "campaign-p1b-dht"
	waitFor(t, "the provider and the seeker to see the DHT", func() bool {
		return provider.node.RoutingTableSize() > 0 && seeker.node.RoutingTableSize() > 0
	})
	waitFor(t, "the provider record to be found", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.node.ProvideCampaign(ctx, campaign)
		found, err := seeker.node.CampaignProviders(ctx, campaign, 5)
		if err != nil {
			t.Fatalf("CampaignProviders: %v", err)
		}
		for _, info := range found {
			if info.ID == provider.node.PeerID() {
				return true
			}
		}
		return false
	})
}

// TestDeviceBehindRelayStillSyncs is the A03 slice. The device D is connected to
// the relay R and to nothing else. Its only route to the author A is a circuit
// address through R, which A reserves a slot on. D pulls A's events over it.
func TestDeviceBehindRelayStillSyncs(t *testing.T) {
	relay := mustStart(t, "relay", func(c *Config) {
		c.Relay = RelayConfig{Service: true, MaxKbps: 10_000, AllowPrivateAddrs: true}
	})
	relayAddr := relay.firstAddr()
	author := mustStart(t, "author", func(c *Config) {
		c.Relay = RelayConfig{StaticRelays: []string{relayAddr}}
	})
	device := mustStart(t, "device", func(c *Config) {
		c.Relay = RelayConfig{StaticRelays: []string{relayAddr}}
	})

	waitFor(t, "the author to hold a relay reservation", func() bool {
		return len(author.node.RelayAddrs()) > 0
	})

	root := author.announce(protocol.KindCampaignCreate, refOf("campaign-p1b-relay"), "", nil, 1700002200,
		map[string]any{"title": "reachable only through a relay"})
	if _, err := device.node.AddPeer(context.Background(), relayAddr); err != nil {
		t.Fatalf("device connecting to the relay: %v", err)
	}
	circuit := author.node.RelayAddrs()[0]
	if _, err := device.node.AddPeer(context.Background(), circuit); err != nil {
		t.Fatalf("device dialling the author through the relay: %v", err)
	}
	if !device.node.IsConnected(author.node.PeerID()) {
		t.Fatal("device is not connected to the author after the circuit dial")
	}

	res, err := device.node.SyncPeer(context.Background(), author.node.PeerID())
	if err != nil {
		t.Fatalf("device syncing through the relay: %v (rejected %v)", err, firstRejections(res.Rejected))
	}
	if res.Ingested != 1 || !device.has(root.EventID) {
		t.Fatalf("device ingested %d events, has root %v; want the author's root event", res.Ingested, device.has(root.EventID))
	}
}

// TestRelayServiceNeedsABudget refuses a relay with no bandwidth cap, because an
// unlimited relay is what the opt-in is meant to prevent.
func TestRelayServiceNeedsABudget(t *testing.T) {
	_, err := startCustom(t, "unbounded", func(c *Config) {
		c.Relay = RelayConfig{Service: true}
	})
	if err == nil {
		t.Fatal("a relay service with no MaxKbps started; want it refused")
	}
}

// TestPartitionAndRejoinConverges is A04: two nodes are split, each records its
// own result, and after they reconnect both hold both results.
func TestPartitionAndRejoinConverges(t *testing.T) {
	x := mustStart(t, "x", nil)
	y := mustStart(t, "y", nil)
	x.addPeer(y)
	waitForConnected(t, x, y.node.PeerID())

	campaign := refOf("campaign-p1b-partition")
	root := x.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700003200,
		map[string]any{"title": "partition"})
	if _, err := y.node.SyncPeer(context.Background(), x.node.PeerID()); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// Partition: the connection is cut and nothing redials it, because the test
	// node runs without a reconnect loop.
	for _, c := range x.node.Host().Network().ConnsToPeer(y.node.PeerID()) {
		_ = c.Close()
	}
	waitFor(t, "the partition to take effect", func() bool {
		return !x.node.IsConnected(y.node.PeerID())
	})

	xResult := x.event(protocol.KindResultSubmitted, campaign, refOf("task-x"), []string{root.EventID},
		1700003201, map[string]any{"status": "succeeded"})
	if err := x.node.Announce(context.Background(), xResult); err != nil {
		t.Fatalf("x recording its result: %v", err)
	}
	yResult := y.event(protocol.KindResultSubmitted, campaign, refOf("task-y"), []string{root.EventID},
		1700003202, map[string]any{"status": "failed"})
	if err := y.node.Announce(context.Background(), yResult); err != nil {
		t.Fatalf("y recording its result: %v", err)
	}

	// Rejoin: the two sides exchange in both directions and then agree.
	if _, err := x.node.AddPeer(context.Background(), y.firstAddr()); err != nil {
		t.Fatalf("rejoining: %v", err)
	}
	if _, err := x.node.SyncPeer(context.Background(), y.node.PeerID()); err != nil {
		t.Fatalf("x syncing after rejoin: %v", err)
	}
	if _, err := y.node.SyncPeer(context.Background(), x.node.PeerID()); err != nil {
		t.Fatalf("y syncing after rejoin: %v", err)
	}
	for _, n := range []*testNode{x, y} {
		if !n.has(xResult.EventID) || !n.has(yResult.EventID) {
			t.Fatalf("%s lost a result across the partition (has x=%v y=%v)",
				n.name, n.has(xResult.EventID), n.has(yResult.EventID))
		}
	}
	if fmt.Sprint(x.ids()) != fmt.Sprint(y.ids()) {
		t.Fatalf("the two sides did not converge: x=%v y=%v", x.ids(), y.ids())
	}
}

// artifactScenario publishes one artifact and a result that references it, from
// a seed node, and returns the seed and the artifact's address.
func artifactScenario(t *testing.T, seed *testNode, campaign string) ([]byte, string) {
	t.Helper()
	data := []byte("archived result bytes for P1-b\n")
	hash := seed.storeArtifact(data)
	root := seed.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700004200,
		map[string]any{"title": "archive"})
	seed.announce(protocol.KindResultSubmitted, campaign, refOf("task-archive"), []string{root.EventID},
		1700004201, map[string]any{"status": "succeeded", "artifact_sha256": hash})
	return data, hash
}

// TestArchiveRecoversAfterHostLoss is A07: the seed and the first archive are
// removed, and a new node recovers the artifact from the second archive, which
// got its copy from the first before the loss. While both are gone the second
// archive reports availability as insufficient.
func TestArchiveRecoversAfterHostLoss(t *testing.T) {
	campaign := refOf("campaign-p1b-archive")
	archiveCfg := func(c *Config) { c.ArchiveMaxBytes = 1 << 20 }

	seed := mustStart(t, "seed", nil)
	data, hash := artifactScenario(t, seed, campaign)

	arch1 := mustStart(t, "arch1", archiveCfg)
	arch2 := mustStart(t, "arch2", archiveCfg)
	if _, err := arch1.node.AddPeer(context.Background(), seed.firstAddr()); err != nil {
		t.Fatalf("arch1 dialling the seed: %v", err)
	}
	if res, err := arch1.node.SyncPeer(context.Background(), seed.node.PeerID()); err != nil || res.ArtifactsPulled != 1 {
		t.Fatalf("arch1 pulling from the seed: pulled %d, err %v", res.ArtifactsPulled, err)
	}
	if _, err := arch2.node.AddPeer(context.Background(), arch1.firstAddr()); err != nil {
		t.Fatalf("arch2 dialling arch1: %v", err)
	}
	if res, err := arch2.node.SyncPeer(context.Background(), arch1.node.PeerID()); err != nil || res.ArtifactsPulled != 1 {
		t.Fatalf("arch2 pulling from arch1: pulled %d, err %v", res.ArtifactsPulled, err)
	}

	// Lose the seed and the first archive. Only arch2 still holds the artifact.
	if err := seed.node.Close(); err != nil {
		t.Fatalf("closing the seed: %v", err)
	}
	if err := arch1.node.Close(); err != nil {
		t.Fatalf("closing arch1: %v", err)
	}
	report, err := arch2.node.ReplicaStatus(context.Background())
	if err != nil {
		t.Fatalf("replica status: %v", err)
	}
	if report.Sufficient() || len(report.Unavailable) != 1 || report.Unavailable[0] != hash {
		t.Fatalf("with no reachable holder the report is %+v; want the artifact unavailable", report)
	}

	// A new node recovers the bytes from the surviving archive.
	recovered := mustStart(t, "recovered", nil)
	if _, err := recovered.node.AddPeer(context.Background(), arch2.firstAddr()); err != nil {
		t.Fatalf("recovered node dialling arch2: %v", err)
	}
	res, err := recovered.node.SyncPeer(context.Background(), arch2.node.PeerID())
	if err != nil || res.ArtifactsPulled != 1 {
		t.Fatalf("recovery pulled %d artifacts, err %v (rejected %v)", res.ArtifactsPulled, err, firstRejections(res.ArtifactsRejected))
	}
	got, err := recovered.index.ArtifactBytes(context.Background(), hash)
	if err != nil || string(got) != string(data) {
		t.Fatalf("recovered artifact = %q, %v; want the original bytes", got, err)
	}
}

// TestArchiveBudgetRefusesArtifactsOverLimit shows the budget is enforced: an
// archive whose limit is smaller than the artifact stores nothing and reports it.
func TestArchiveBudgetRefusesArtifactsOverLimit(t *testing.T) {
	campaign := refOf("campaign-p1b-budget")
	seed := mustStart(t, "seed", nil)
	_, hash := artifactScenario(t, seed, campaign)

	tiny := mustStart(t, "tiny", func(c *Config) { c.ArchiveMaxBytes = 4 })
	if _, err := tiny.node.AddPeer(context.Background(), seed.firstAddr()); err != nil {
		t.Fatalf("tiny dialling the seed: %v", err)
	}
	res, err := tiny.node.SyncPeer(context.Background(), seed.node.PeerID())
	if err == nil && res.ArtifactsPulled != 0 {
		t.Fatalf("an over-budget artifact was stored (pulled %d)", res.ArtifactsPulled)
	}
	if !refusedForBudget(res.ArtifactsRejected) {
		t.Fatalf("the refusal is not reported as a budget refusal: %v", firstRejections(res.ArtifactsRejected))
	}
	if tiny.node.index.CAS().Has(hash) {
		t.Fatal("the over-budget artifact reached the CAS")
	}
}

// refusedForBudget reports whether a rejection carries ErrArchiveFull.
func refusedForBudget(rs []absync.Rejection) bool {
	for _, r := range rs {
		if errors.Is(r.Reason, ErrArchiveFull) {
			return true
		}
	}
	return false
}
