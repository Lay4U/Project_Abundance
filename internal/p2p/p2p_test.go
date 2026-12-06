// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/project-abundance/abundance/internal/store"
	absync "github.com/project-abundance/abundance/internal/sync"
	"github.com/project-abundance/abundance/protocol"
)

// This file is TASK_P1-a's acceptance slice: three libp2p hosts in one test
// process on 127.0.0.1 only, no central server, real QUIC/TCP sockets, real
// Noise, real GossipSub, and each node's own SQLite index. The §15 acceptance
// items are named in the test names: A01 (an event created on A reaches B and
// C; after A and B are gone C keeps exchanging) and A05 (an oversized message is
// rejected).
//
// No test here reaches a non-loopback address.

// testNetworkID is the event namespace these tests use: the real network ID, not
// a stand-in, so a test that mixes networks fails for the reason a production
// node would.
const testNetworkID = protocol.DefaultNetworkID

// waitTimeout bounds one "until the network converges" poll. These nodes run a
// 200 ms GossipSub heartbeat and a 200 ms dial loop, so the bound is generous
// rather than necessary.
const waitTimeout = 40 * time.Second

// pollInterval is how often a convergence poll looks.
const pollInterval = 50 * time.Millisecond

// testNode is one participant: its own key file, index, CAS, peer list, host.
type testNode struct {
	t        *testing.T
	name     string
	dir      string
	index    *store.Index
	node     *Node
	keyFile  string
	peerFile string
}

// startNode builds a node in a fresh directory with the timing knobs a test
// needs, so a test proves the behavior instead of the default delays.
func startNode(t *testing.T, name string, listen []string, quiet ...bool) *testNode {
	t.Helper()
	return startNodeIn(t, name, filepath.Join(t.TempDir(), name), listen, quiet...)
}

// startNodeIn builds a node in a specific directory. A restart test calls it
// twice on one directory with one listen list, which is how a real node comes
// back as the same peer.
func startNodeIn(t *testing.T, name, dir string, listen []string, quiet ...bool) *testNode {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("%s: mkdir %s: %v", name, dir, err)
	}
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatalf("%s: NewCAS: %v", name, err)
	}
	index, err := store.OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("%s: OpenIndex: %v", name, err)
	}
	cfg := Config{
		Index:           index,
		KeyFile:         filepath.Join(dir, "node.key"),
		PeerFile:        filepath.Join(dir, "peers.json"),
		ListenAddrs:     listen,
		NetworkID:       testNetworkID,
		WatchInterval:   200 * time.Millisecond,
		ReconnectBase:   100 * time.Millisecond,
		ReconnectMax:    2 * time.Second,
		GossipHeartbeat: 200 * time.Millisecond,
		RequestTimeout:  10 * time.Second,
	}
	// A quiet node keeps its connections but starts no background sync or
	// announcement loop, so a test that drives one exchange itself measures that
	// exchange and nothing else.
	if len(quiet) > 0 && quiet[0] {
		cfg.DisableReconnect = true
	}
	node, err := NewNode(context.Background(), cfg)
	if err != nil {
		t.Fatalf("%s: NewNode: %v", name, err)
	}
	n := &testNode{
		t: t, name: name, dir: dir, index: index, node: node,
		keyFile: cfg.KeyFile, peerFile: cfg.PeerFile,
	}
	t.Cleanup(func() {
		_ = node.Close()
		_ = index.Close()
	})
	return n
}

// restart closes the node and its index and reopens both from the same directory
// and listen addresses: the DEVELOPMENT.md §4 "the node restarts" path.
func (n *testNode) restart(t *testing.T, listen []string) *testNode {
	t.Helper()
	if err := n.node.Close(); err != nil {
		t.Fatalf("%s: closing node: %v", n.name, err)
	}
	if err := n.index.Close(); err != nil {
		t.Fatalf("%s: closing index: %v", n.name, err)
	}
	return startNodeIn(t, n.name, n.dir, listen)
}

// firstAddr is the address a test dials: TCP when the node has one, so a test
// that is not about QUIC does not depend on UDP.
func (n *testNode) firstAddr() string {
	n.t.Helper()
	addrs := n.node.Addrs()
	if len(addrs) == 0 {
		n.t.Fatalf("%s: node reports no listen addresses", n.name)
	}
	for _, a := range addrs {
		if strings.Contains(a, "/tcp/") {
			return a
		}
	}
	return addrs[0]
}

// addPeer records and dials a peer by multiaddr: DEVELOPMENT.md §4.1 route 1.
func (n *testNode) addPeer(other *testNode) peer.ID {
	n.t.Helper()
	id, err := n.node.AddPeer(context.Background(), other.firstAddr())
	if err != nil {
		n.t.Fatalf("%s: adding peer %s: %v", n.name, other.name, err)
	}
	return id
}

// watch follows one campaign and reports a watcher that dies for a reason the
// test did not expect.
func (n *testNode) watch(campaignID string) {
	n.t.Helper()
	go func() {
		err := n.node.WatchCampaign(context.Background(), campaignID)
		if err != nil && !errors.Is(err, ErrClosed) && !errors.Is(err, context.Canceled) {
			n.t.Errorf("%s: watching campaign %s: %v", n.name, short(campaignID), err)
		}
	}()
}

// announce signs and gossips one event this node created.
func (n *testNode) announce(kind, campaignID, taskID string, parents []string, at int64, payload map[string]any) *protocol.Event {
	n.t.Helper()
	e := n.event(kind, campaignID, taskID, parents, at, payload)
	if err := n.node.Announce(context.Background(), e); err != nil {
		n.t.Fatalf("%s: announcing %s: %v", n.name, kind, err)
	}
	return e
}

// event signs an event with this node's own node key: the node that created the
// event is its author, as §5.1 requires.
func (n *testNode) event(kind, campaignID, taskID string, parents []string, at int64, payload map[string]any) *protocol.Event {
	n.t.Helper()
	if parents == nil {
		parents = []string{}
	}
	e := &protocol.Event{
		Kind:       kind,
		NetworkID:  testNetworkID,
		CampaignID: campaignID,
		TaskID:     taskID,
		Parents:    parents,
		CreatedAt:  protocol.Timestamp(time.Unix(at, 0).UTC()),
		Payload:    payload,
	}
	signed, err := n.node.SignEvent(e)
	if err != nil {
		n.t.Fatalf("%s: signing a %s event: %v", n.name, kind, err)
	}
	return signed
}

// has reports whether this node's index holds an event.
func (n *testNode) has(eventID string) bool {
	n.t.Helper()
	ok, err := n.index.Has(context.Background(), eventID)
	if err != nil {
		n.t.Fatalf("%s: Has(%s): %v", n.name, short(eventID), err)
	}
	return ok
}

// count returns how many events this node holds.
func (n *testNode) count() int {
	n.t.Helper()
	c, err := n.index.Count(context.Background())
	if err != nil {
		n.t.Fatalf("%s: Count: %v", n.name, err)
	}
	return c
}

// ids lists the event ids this node's index holds.
func (n *testNode) ids() []string {
	n.t.Helper()
	ids, err := n.index.HaveIDs(context.Background())
	if err != nil {
		n.t.Fatalf("%s: HaveIDs: %v", n.name, err)
	}
	sort.Strings(ids)
	return ids
}

// storeArtifact writes bytes to this node's CAS and returns their address.
func (n *testNode) storeArtifact(data []byte) string {
	n.t.Helper()
	hash, err := n.index.PutArtifact(context.Background(), data)
	if err != nil {
		n.t.Fatalf("%s: PutArtifact: %v", n.name, err)
	}
	return hash
}

// verifyArtifacts reports the artifacts this node registered but cannot read
// intact from its own CAS.
func (n *testNode) verifyArtifacts() []string {
	n.t.Helper()
	bad, err := n.index.VerifyArtifacts(context.Background())
	if err != nil {
		n.t.Fatalf("%s: VerifyArtifacts: %v", n.name, err)
	}
	return bad
}

// waitFor polls a condition until it holds or the budget runs out.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", waitTimeout, what)
		}
		time.Sleep(pollInterval)
	}
}

// waitForGossipMesh blocks until every node sees every other node as a follower
// of the campaign topic, then lets two heartbeats pass so a publish that follows
// is not racing mesh formation.
func waitForGossipMesh(t *testing.T, campaignID string, nodes ...*testNode) {
	t.Helper()
	waitFor(t, "gossip mesh for campaign "+short(campaignID), func() bool {
		for _, n := range nodes {
			for _, other := range nodes {
				if other == n {
					continue
				}
				if !hasPeer(n.node.GossipPeers(campaignID), other.node.PeerID()) {
					return false
				}
			}
		}
		return true
	})
	time.Sleep(2 * time.Second)
}

// waitForConnected blocks until a node has a live connection to a peer.
func waitForConnected(t *testing.T, from *testNode, to peer.ID) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%s connected to %s", from.name, short(to.String())), func() bool {
		return from.node.IsConnected(to)
	})
}

// waitForJoined blocks until a node reports that it follows a campaign.
func waitForJoined(t *testing.T, n *testNode, campaignID string) {
	t.Helper()
	waitFor(t, n.name+" joined campaign "+short(campaignID), func() bool {
		return contains(n.node.Watching(), campaignID)
	})
}

// freePort reserves an unused loopback TCP port, so a restart test can bind the
// address a peer already saved.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a loopback port: %v", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func tcpListen(port int) []string { return []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", port)} }
func quicListen(port int) []string {
	return []string{fmt.Sprintf("/ip4/127.0.0.1/udp/%d/quic-v1", port)}
}

// refOf spells a campaign or task id the way §5.2 does.
func refOf(s string) string { return protocol.Ref(store.Hash([]byte(s))) }

func hasPeer(ids []peer.ID, want peer.ID) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

func short(s string) string {
	if len(s) <= 14 {
		return s
	}
	return s[:10] + "..."
}

// firstRejections keeps a failure message readable when a sync rejected many
// events, without hiding the reason of the first few.
func firstRejections(rs []absync.Rejection) []string {
	out := make([]string, 0, 3)
	for i, r := range rs {
		if i == 3 {
			out = append(out, fmt.Sprintf("... and %d more", len(rs)-3))
			break
		}
		out = append(out, short(r.ID)+": "+r.Reason.Error())
	}
	return out
}

// A01. Three hosts in one process: an event created on A reaches B and C, and
// after A is gone B and C keep exchanging new events between themselves.
func TestEventCreatedOnAReachesBandCAndNetworkSurvivesALoss(t *testing.T) {
	a := startNode(t, "A", nil)
	b := startNode(t, "B", nil)
	c := startNode(t, "C", nil)

	// A full triangle. The second half of this test depends on B and C being
	// able to reach each other with A gone, so the B-C edge is a fact of the
	// test, not something gossip has to discover.
	a.addPeer(b)
	a.addPeer(c)
	b.addPeer(c)
	campaign := refOf("campaign-p1a-three-hosts")
	for _, n := range []*testNode{a, b, c} {
		n.watch(campaign)
		waitForJoined(t, n, campaign)
	}
	waitForGossipMesh(t, campaign, a, b, c)

	root := a.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700000000,
		map[string]any{"title": "three hosts on loopback"})

	waitFor(t, "B received A's event", func() bool { return b.has(root.EventID) })
	waitFor(t, "C received A's event", func() bool { return c.has(root.EventID) })

	// What arrived is a whole event, verified against the author key of the node
	// that signed it, not something A merely claimed.
	got, err := b.index.Event(context.Background(), root.EventID)
	if err != nil {
		t.Fatalf("B.Event(%s): %v", short(root.EventID), err)
	}
	if got.AuthorKey != a.node.AuthorKey() {
		t.Fatalf("B stored an event authored by %s, want A's key %s", short(got.AuthorKey), short(a.node.AuthorKey()))
	}
	if err := protocol.Verify(got); err != nil {
		t.Fatalf("the event B received does not verify: %v", err)
	}
	if b.node.SeenEvents() == 0 || c.node.SeenEvents() == 0 {
		t.Fatalf("B and C must both report pulled events, got %d and %d", b.node.SeenEvents(), c.node.SeenEvents())
	}

	// Kill A. B and C must keep replicating new events.
	if err := a.node.Close(); err != nil {
		t.Fatalf("closing A: %v", err)
	}
	waitFor(t, "B noticed A is gone", func() bool { return !b.node.IsConnected(a.node.PeerID()) })
	waitFor(t, "C noticed A is gone", func() bool { return !c.node.IsConnected(a.node.PeerID()) })

	submit := b.announce(protocol.KindResultSubmitted, campaign, refOf("task-p1a"), []string{root.EventID}, 1700000100, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": b.storeArtifact([]byte("a result written by B\n")),
	})
	waitFor(t, "C received B's event after A left", func() bool { return c.has(submit.EventID) })

	report := c.announce(protocol.KindVerifyReport, campaign, refOf("task-p1a"), []string{submit.EventID}, 1700000200,
		map[string]any{"outcome": "verified", "note": "C verified B's result"})
	waitFor(t, "B received C's event after A left", func() bool { return b.has(report.EventID) })

	// Both survivors hold the whole DAG, in the DAG order §5.2 defines, and the
	// artifact that travelled with the event hashes to its own address.
	for _, n := range []*testNode{b, c} {
		for _, id := range []string{root.EventID, submit.EventID, report.EventID} {
			if !n.has(id) {
				t.Fatalf("%s is missing %s; it holds %d events", n.name, short(id), n.count())
			}
		}
		parents, err := n.index.ParentsOf(context.Background(), report.EventID)
		if err != nil {
			t.Fatalf("%s: ParentsOf: %v", n.name, err)
		}
		if len(parents) != 1 || parents[0] != submit.EventID {
			t.Fatalf("%s: the verify.report event has parents %v, want the result.submitted event", n.name, parents)
		}
		// Gossip delivers the event and registers its artifact address, but the
		// bytes arrive only in a later sync pull. Wait for that pull to finish
		// instead of checking while the address is still registered without bytes.
		waitFor(t, n.name+" holds every artifact the events reference", func() bool {
			return len(n.verifyArtifacts()) == 0
		})
	}
}

// A05. An oversized frame is refused before its payload is read, the stream
// ends, and nothing is ingested.
func TestOversizedFrameIsRejected(t *testing.T) {
	client := startNode(t, "client", nil)
	server := startNode(t, "server", nil)
	client.addPeer(server)
	waitForConnected(t, client, server.node.PeerID())

	before := server.count()

	s, err := client.node.Host().NewStream(context.Background(), server.node.PeerID(), ProtocolID)
	if err != nil {
		t.Fatalf("opening a raw %s stream: %v", ProtocolID, err)
	}
	defer func() { _ = s.Reset() }()
	if err := s.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatalf("setting a stream deadline: %v", err)
	}

	// Declare a 4 MiB frame: four times the cap, with no payload written after
	// it. A node that must read the payload to learn it is too large has missed
	// the point of the cap.
	const oversized = 4 * MaxFrameBytes
	if _, err := s.Write(binary.AppendUvarint(nil, oversized)); err != nil {
		t.Fatalf("writing an oversized frame length: %v", err)
	}

	_, err = readResponse(bufio.NewReader(s))
	if err == nil {
		t.Fatal("an oversized frame was accepted, want a refusal")
	}
	if !errors.Is(err, ErrPeerRefused) {
		t.Fatalf("oversized frame error %#v, want %v", err, ErrPeerRefused)
	}
	if !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("the refusal does not name the message cap: %v", err)
	}

	// One refusal ends the stream, and the refusal moved no data.
	if _, err := readResponse(bufio.NewReader(s)); err == nil {
		t.Fatal("the server answered a second request after refusing one, want the stream closed")
	}
	if after := server.count(); after != before {
		t.Fatalf("an oversized frame changed the server index from %d to %d events", before, after)
	}

	// The cap holds on this node's own writes too: a node never sends what it
	// knows a peer must refuse.
	if err := writeRawFrame(io.Discard, make([]byte, MaxFrameBytes+1)); err == nil {
		t.Fatal("writing a frame larger than the cap reported no error")
	} else if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized write error %#v, want %v", err, ErrFrameTooLarge)
	}
}

// A05's other half: a frame this protocol does not define is refused with a
// reason, and one bad frame ends one stream rather than one node.
func TestMalformedAndUnknownRequestsAreRefused(t *testing.T) {
	client := startNode(t, "client", nil)
	server := startNode(t, "server", nil)
	client.addPeer(server)
	waitForConnected(t, client, server.node.PeerID())

	cases := []struct {
		name     string
		frame    string
		wantText string
	}{
		{"unknown request kind", `{"kind":"destroy_everything"}`, "unknown request kind"},
		{"unknown field", `{"kind":"have","paging":true}`, "malformed frame"},
		{"not JSON", `not json at all`, "malformed frame"},
		{"get with an id that is not a hash", `{"kind":"get","ids":["event-1"]}`, "not a content hash"},
		{"get_artifact with no address", `{"kind":"get_artifact"}`, "no address"},
	}
	for _, tc := range cases {
		s, err := client.node.Host().NewStream(context.Background(), server.node.PeerID(), ProtocolID)
		if err != nil {
			t.Fatalf("%s: opening stream: %v", tc.name, err)
		}
		if err := s.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			s.Reset()
			t.Fatalf("%s: setting a stream deadline: %v", tc.name, err)
		}
		if err := writeRawFrame(s, []byte(tc.frame)); err != nil {
			s.Reset()
			t.Fatalf("%s: writing frame: %v", tc.name, err)
		}
		_, err = readResponse(bufio.NewReader(s))
		if !errors.Is(err, ErrPeerRefused) {
			t.Errorf("%s: error %#v, want a refusal of the request", tc.name, err)
		} else if !strings.Contains(err.Error(), tc.wantText) {
			t.Errorf("%s: refusal %q does not explain %q", tc.name, err.Error(), tc.wantText)
		}
		_ = s.Close()
		_ = s.Reset()
	}

	// A refused request costs one stream: the same client still completes a full
	// sync with the same server afterwards.
	campaign := refOf("campaign-p1a-after-refusals")
	ev := client.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700000300,
		map[string]any{"title": "still works"})
	res, err := server.node.SyncPeer(context.Background(), client.node.PeerID())
	if err != nil {
		t.Fatalf("syncing after refusals: %v", err)
	}
	if res.Ingested != 1 || !server.has(ev.EventID) {
		t.Fatalf("sync after refusals ingested %d events, want 1 (%s)", res.Ingested, short(ev.EventID))
	}
}

// §4.1 and §4.2: a peer that restarts is dialled again from the saved address,
// with backoff, and replication continues from where it stopped.
func TestPeerRestartReconnectsAndKeepsSyncing(t *testing.T) {
	dir := t.TempDir()
	portA, portB := freePort(t), freePort(t)

	a := startNodeIn(t, "A", filepath.Join(dir, "A"), tcpListen(portA))
	b := startNodeIn(t, "B", filepath.Join(dir, "B"), tcpListen(portB))

	a.addPeer(b)
	waitForConnected(t, a, b.node.PeerID())
	bID := b.node.PeerID()

	campaign := refOf("campaign-p1a-restart")
	a.watch(campaign)
	b.watch(campaign)
	waitForGossipMesh(t, campaign, a, b)

	first := a.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700000400,
		map[string]any{"title": "before the restart"})
	waitFor(t, "B received the event published before its restart", func() bool { return b.has(first.EventID) })

	b = b.restart(t, tcpListen(portB))
	b.watch(campaign)

	if b.node.PeerID() != bID {
		t.Fatalf("a restarted node changed peer id from %s to %s", short(bID.String()), short(b.node.PeerID().String()))
	}
	if !b.has(first.EventID) {
		t.Fatal("a restarted node lost the events it had stored")
	}

	// A reconnects on its own: A's peer book still holds B's address and its
	// retry loop is allowed to keep dialing.
	waitForConnected(t, a, bID)
	waitFor(t, "B reconnected to A", func() bool { return b.node.IsConnected(a.node.PeerID()) })

	second := a.announce(protocol.KindResultSubmitted, campaign, refOf("task-restart"), []string{first.EventID}, 1700000500,
		map[string]any{"status": "succeeded"})
	waitFor(t, "restarted B received a new event from A", func() bool { return b.has(second.EventID) })

	// The restarted node can also pull, on request, what it missed while down.
	res, err := b.node.SyncPeer(context.Background(), a.node.PeerID())
	if err != nil {
		t.Fatalf("restarted B syncing from A: %v", err)
	}
	if !b.has(second.EventID) {
		t.Fatalf("restarted B still lacks %s after a sync that pulled %d events", short(second.EventID), res.Pulled)
	}
	if !b.has(first.EventID) {
		t.Fatalf("the restarted node lost %s during a sync", short(first.EventID))
	}
}

// §4.1 route 4: known peers survive a restart and are usable again, not merely
// readable.
func TestKnownPeersPersistAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	portA := freePort(t)

	a := startNodeIn(t, "A", filepath.Join(dir, "A"), tcpListen(portA))
	b := startNodeIn(t, "B", filepath.Join(dir, "B"), nil)
	c := startNodeIn(t, "C", filepath.Join(dir, "C"), nil)

	a.addPeer(b)
	a.addPeer(c)
	waitForConnected(t, a, b.node.PeerID())
	waitForConnected(t, a, c.node.PeerID())

	if got := len(a.node.KnownPeers()); got != 2 {
		t.Fatalf("A knows %d peers before its restart, want the 2 it was given", got)
	}
	campaign := refOf("campaign-p1a-peer-persistence")
	a.watch(campaign)
	b.watch(campaign)
	waitForGossipMesh(t, campaign, a, b)
	ev := a.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700000600,
		map[string]any{"title": "persist the peer list"})
	waitFor(t, "B received the event", func() bool { return b.has(ev.EventID) })

	a = a.restart(t, tcpListen(portA))

	peers := a.node.KnownPeers()
	if len(peers) != 2 {
		t.Fatalf("A knows %d peers after its restart, want the 2 it saved", len(peers))
	}
	for _, want := range []peer.ID{b.node.PeerID(), c.node.PeerID()} {
		found := false
		for _, p := range peers {
			if p.ID == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("the saved peer list does not contain %s: %v", short(want.String()), peers)
		}
	}
	waitForConnected(t, a, b.node.PeerID())
	waitForConnected(t, a, c.node.PeerID())

	// A new event published after the restart reaches a saved peer, and a peer
	// that was never connected before the restart can still pull from it.
	second := a.announce(protocol.KindTaskClaim, campaign, refOf("task-persist"), []string{ev.EventID}, 1700000700,
		map[string]any{"role": "compute", "worker": a.node.AuthorKey()})
	waitFor(t, "B received the post-restart event", func() bool { return b.has(second.EventID) })

	res, err := c.node.SyncPeer(context.Background(), a.node.PeerID())
	if err != nil {
		t.Fatalf("C syncing from restarted A: %v (rejected: %v)", err, firstRejections(res.Rejected))
	}
	if !c.has(second.EventID) || res.RemoteIDs != 2 {
		t.Fatalf("the manual sync reached restarted A with %d advertised events (pulled %d, ingested %d, not served %v) from %s; C holds %v, A holds %v",
			res.RemoteIDs, res.Pulled, res.Ingested, res.NotServed, short(a.node.PeerID().String()), c.ids(), a.ids())
	}
}

// §9 and §4.3: the node key is one file, written once, and a restart with it
// produces the same peer, while a key file that is not a node key is refused.
func TestNodeIdentityIsPersistedToKeyFile(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "node.key")

	firstIndex := openIndex(t, dir, "first")
	first, err := NewNode(context.Background(), Config{
		Index: firstIndex, KeyFile: keyFile, NetworkID: testNetworkID,
	})
	if err != nil {
		t.Fatalf("first NewNode: %v", err)
	}
	id, authorKey := first.PeerID(), first.AuthorKey()
	signed, err := first.SignEvent(&protocol.Event{
		Kind:       protocol.KindCampaignCreate,
		NetworkID:  testNetworkID,
		CampaignID: refOf("campaign-key-file"),
		Parents:    []string{},
		CreatedAt:  protocol.Timestamp(time.Unix(1700000800, 0).UTC()),
		Payload:    map[string]any{"title": "signed with the node key"},
	})
	if err != nil {
		t.Fatalf("SignEvent: %v", err)
	}
	if err := protocol.Verify(signed); err != nil {
		t.Fatalf("an event signed with the node key does not verify: %v", err)
	}
	if signed.AuthorKey != authorKey {
		t.Fatalf("the event author key %s is not the node's key %s", short(signed.AuthorKey), short(authorKey))
	}
	if err := first.Close(); err != nil {
		t.Fatalf("closing the node: %v", err)
	}
	if err := firstIndex.Close(); err != nil {
		t.Fatalf("closing the index: %v", err)
	}

	st, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("the key file was not written: %v", err)
	}
	if st.Mode().Perm()&0o077 != 0 {
		// Not fatal on a platform that ignores POSIX modes, but the node must
		// say so instead of accepting a readable key silently.
		reloaded, err := LoadIdentity(keyFile)
		if err != nil {
			t.Fatalf("LoadIdentity: %v", err)
		}
		if reloaded.Warning() == "" {
			t.Fatalf("key file mode %04o is readable by others and the identity reports no warning", st.Mode().Perm())
		}
	}

	secondIndex := openIndex(t, dir, "second")
	second, err := NewNode(context.Background(), Config{
		Index: secondIndex, KeyFile: keyFile, NetworkID: testNetworkID,
	})
	if err != nil {
		t.Fatalf("second NewNode: %v", err)
	}
	defer func() { _ = second.Close() }()
	if second.PeerID() != id {
		t.Fatalf("the reloaded node is %s, want the saved peer %s", short(second.PeerID().String()), short(id.String()))
	}
	if second.AuthorKey() != authorKey {
		t.Fatalf("the reloaded node author key is %s, want %s", short(second.AuthorKey()), short(authorKey))
	}

	// A PEM file that is not a node key is refused rather than guessed at.
	badDir := t.TempDir()
	badPath := filepath.Join(badDir, "node.key")
	if err := os.WriteFile(badPath, []byte("-----BEGIN CERTIFICATE-----\nZm9v\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatalf("writing a bad key file: %v", err)
	}
	if _, err := LoadIdentity(badPath); err == nil {
		t.Fatal("a PEM file that is not a node key was accepted")
	} else if !strings.Contains(err.Error(), "PEM type") {
		t.Fatalf("bad key file error %q, want it to name the key type problem", err.Error())
	}

	// An explicit identity that disagrees with a saved key is an error, not a
	// silent overwrite: two nodes must not overwrite each other's key.
	other, err := NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	conflictIndex := openIndex(t, dir, "conflict")
	defer func() { _ = conflictIndex.Close() }()
	if _, err := NewNode(context.Background(), Config{
		Index: conflictIndex, Identity: other, KeyFile: keyFile, NetworkID: testNetworkID,
	}); err == nil {
		t.Fatal("an identity that conflicts with the saved key file was accepted")
	} else if !strings.Contains(err.Error(), "already holds") {
		t.Fatalf("conflict error %q, want it to name the key file", err.Error())
	}
}

// The 1 MiB cap is a framing rule, not a size hint: a long answer is split into
// cap-sized frames, and a long id list is paged into cap-sized requests.
func TestLargeHaveAnswersAreChunkedAndPaged(t *testing.T) {
	holder := startNode(t, "holder", nil, true)
	puller := startNode(t, "puller", nil, true)
	puller.addPeer(holder)
	waitForConnected(t, puller, holder.node.PeerID())

	campaign := refOf("campaign-p1a-paging")
	const total = 600     // more than MaxIDsPerRequest, so the Get must page
	const bodySize = 4000 // big enough that one 256-event answer needs several frames

	root := holder.event(protocol.KindCampaignCreate, campaign, "", nil, 1700001000,
		map[string]any{"title": "paging"})
	if _, err := holder.index.Ingest(context.Background(), root); err != nil {
		t.Fatalf("ingesting the root event: %v", err)
	}
	ids := make([]string, 0, total)
	for i := 0; i < total; i++ {
		e := holder.event(protocol.KindResultSubmitted, campaign, refOf("task-paging"), []string{root.EventID},
			int64(1700001001+i), map[string]any{
				"seq":    i,
				"status": "succeeded",
				"body":   strings.Repeat("record", bodySize/6),
			})
		if _, err := holder.index.Ingest(context.Background(), e); err != nil {
			t.Fatalf("ingesting event %d: %v", i, err)
		}
		ids = append(ids, e.EventID)
	}
	if got := holder.count(); got != total+1 {
		t.Fatalf("the holder has %d events, want %d", got, total+1)
	}

	res, err := puller.node.SyncPeer(context.Background(), holder.node.PeerID())
	if err != nil {
		t.Fatalf("the puller syncing from the holder: %v (rejected: %v)", err, firstRejections(res.Rejected))
	}
	if res.RemoteIDs != total+1 {
		t.Fatalf("the holder advertised %d ids, want %d", res.RemoteIDs, total+1)
	}
	if res.Ingested != total+1 {
		t.Fatalf("the puller ingested %d events, want %d (missing %d, not served %v, rejected %v)",
			res.Ingested, total+1, res.MissingRequested, res.NotServed, res.Rejected)
	}
	if len(res.NotServed) != 0 || len(res.Rejected) != 0 {
		t.Fatalf("a clean bulk pull reported not-served %v and rejected %v", res.NotServed, res.Rejected)
	}
	for _, id := range append(ids, root.EventID) {
		if !puller.has(id) {
			t.Fatalf("the puller is missing %s after a chunked, paged sync", short(id))
		}
	}

	// Replaying the same sync adds nothing: the exchange is idempotent, which is
	// what makes a reconnect-triggered pull safe to run again.
	replay, err := puller.node.SyncPeer(context.Background(), holder.node.PeerID())
	if err != nil {
		t.Fatalf("replay sync: %v", err)
	}
	if replay.Ingested != 0 || replay.MissingRequested != 0 {
		t.Fatalf("a replay ingested %d events and requested %d, want 0 and 0", replay.Ingested, replay.MissingRequested)
	}
	if replay.RemoteIDs != total+1 {
		t.Fatalf("a replay saw %d remote ids, want %d", replay.RemoteIDs, total+1)
	}
}

// §2.3 names QUIC first: a node that speaks only QUIC must sync a node that
// speaks only QUIC, with no TCP fallback hiding a failure.
func TestQUICOnlyTransportSyncsEvents(t *testing.T) {
	a := startNode(t, "quic-A", quicListen(freePort(t)))
	b := startNode(t, "quic-B", quicListen(freePort(t)))
	for _, n := range []*testNode{a, b} {
		if !strings.Contains(n.firstAddr(), "quic-v1") {
			t.Fatalf("%s is not listening on QUIC: %s", n.name, n.firstAddr())
		}
		if strings.Contains(n.firstAddr(), "/tcp/") {
			t.Fatalf("%s also listens on TCP, so a TCP fallback could hide a QUIC failure", n.name)
		}
	}

	a.addPeer(b)
	waitForConnected(t, a, b.node.PeerID())

	conns := a.node.Host().Network().ConnsToPeer(b.node.PeerID())
	if len(conns) == 0 {
		t.Fatal("no connection was established over QUIC")
	}
	if !strings.Contains(conns[0].RemoteMultiaddr().String(), "quic-v1") {
		t.Fatalf("the connection uses %s, want a quic-v1 address", conns[0].RemoteMultiaddr())
	}

	campaign := refOf("campaign-p1a-quic")
	a.watch(campaign)
	b.watch(campaign)
	waitForGossipMesh(t, campaign, a, b)

	ev := a.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700001100,
		map[string]any{"title": "announced over QUIC"})
	waitFor(t, "B received the event announced over QUIC", func() bool { return b.has(ev.EventID) })

	res, err := b.node.SyncPeer(context.Background(), a.node.PeerID())
	if err != nil {
		t.Fatalf("syncing over QUIC: %v", err)
	}
	if res.RemoteIDs == 0 {
		t.Fatal("the sync over QUIC reported no remote event ids")
	}
	if !b.has(ev.EventID) {
		t.Fatalf("B lacks the event after a sync over QUIC")
	}
}

// §4.1: artifacts travel with the events that reference them, over the same
// stream protocol, and are re-hashed before a node trusts them.
func TestArtifactsTravelWithEvents(t *testing.T) {
	author := startNode(t, "author", nil)
	reader := startNode(t, "reader", nil)
	reader.addPeer(author)
	waitForConnected(t, reader, author.node.PeerID())

	campaign := refOf("campaign-p1a-artifacts")
	data := []byte("a result artifact the reader must re-hash\n")
	hash := author.storeArtifact(data)

	root := author.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700001200,
		map[string]any{"title": "artifacts travel"})
	submit := author.announce(protocol.KindResultSubmitted, campaign, refOf("task-artifacts"), []string{root.EventID},
		1700001201, map[string]any{"status": "succeeded", "artifact_sha256": hash})

	res, err := reader.node.SyncPeer(context.Background(), author.node.PeerID())
	if err != nil {
		t.Fatalf("the reader syncing from the author: %v (events rejected: %v; artifacts rejected: %v)",
			err, firstRejections(res.Rejected), firstRejections(res.ArtifactsRejected))
	}
	if res.Ingested != 2 {
		t.Fatalf("the reader ingested %d events, want 2 (rejected %v)", res.Ingested, res.Rejected)
	}
	if res.ArtifactsPulled != 1 {
		t.Fatalf("the reader pulled %d artifacts, want 1 (missing %v, rejected %v)",
			res.ArtifactsPulled, res.ArtifactsMissing, res.ArtifactsRejected)
	}
	got, err := reader.index.ArtifactBytes(context.Background(), hash)
	if err != nil {
		t.Fatalf("reader.ArtifactBytes(%s): %v", short(hash), err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("the artifact bytes differ: got %q", got)
	}
	if !reader.has(submit.EventID) {
		t.Fatal("the reader lacks the event that references the artifact")
	}
	scoped, err := reader.index.ArtifactsForCampaign(context.Background(), campaign)
	if err != nil {
		t.Fatalf("ArtifactsForCampaign: %v", err)
	}
	if len(scoped) != 1 || scoped[0] != hash {
		t.Fatalf("the reader's campaign artifacts are %v, want [%s]", scoped, short(hash))
	}
	if bad := reader.verifyArtifacts(); len(bad) > 0 {
		t.Fatalf("the reader's artifacts do not hash to their addresses: %v", bad)
	}
	if protocol.ContentAddress(submit.Payload["artifact_sha256"].(string)) != hash {
		t.Fatalf("the event's artifact reference does not address %s", short(hash))
	}
}

// A peer cannot make this node store an event its own signature does not back:
// the rejection is reported, and the valid events in the same answer still
// arrive. The peer here is a raw libp2p host that speaks the framing correctly
// and the content wrongly, which is the malicious case §12 rule 6 is about.
func TestEvilPeerCannotMakeThisNodeStoreAnInvalidEvent(t *testing.T) {
	puller := startNode(t, "puller", nil)

	evil := startEvilPeer(t)

	if _, err := puller.node.AddPeer(context.Background(), evil.addr); err != nil {
		t.Fatalf("adding the evil peer: %v", err)
	}
	res, err := puller.node.SyncPeer(context.Background(), evil.id)
	if err == nil {
		t.Fatalf("the sync reported no error, want the rejection it made: %+v", res)
	}
	if len(res.Rejected) == 0 {
		t.Fatalf("the sync reported no rejection: %+v", res)
	}
	if res.Rejected[0].ID != evil.bad.EventID {
		t.Fatalf("the rejection names %s, want the forged event %s",
			short(res.Rejected[0].ID), short(evil.bad.EventID))
	}
	if puller.has(evil.bad.EventID) {
		t.Fatalf("the puller stored the event it rejected for %v", res.Rejected[0].Reason)
	}
	if !puller.has(evil.good.EventID) {
		t.Fatalf("the puller lost the valid event the same answer carried")
	}
	if res.Pulled != 1 {
		t.Fatalf("the puller pulled %d events, want the 1 valid event the same answer carried", res.Pulled)
	}
	if got := puller.count(); got != 1 {
		t.Fatalf("the puller holds %d events while it pulled %d: a rejected event was stored", got, res.Pulled)
	}
	if res.Error() == nil {
		t.Fatal("a sync that rejected an event reported no error to the caller")
	}
}

// §4.1 route 1 and §4.2: a peer added by multiaddr while it is unreachable is
// kept, retried with backoff, and becomes usable the moment it appears.
func TestPeerAddedWhileUnreachableConnectsWhenItAppears(t *testing.T) {
	dir := t.TempDir()
	portB := freePort(t)

	a := startNodeIn(t, "A", filepath.Join(dir, "A"), nil)
	bDir := filepath.Join(dir, "B")

	// Start B once to learn its address, then take it down before A is given
	// that address.
	b := startNodeIn(t, "B", bDir, tcpListen(portB))
	bID, bAddr := b.node.PeerID(), b.firstAddr()
	if err := b.node.Close(); err != nil {
		t.Fatalf("closing B: %v", err)
	}
	if err := b.index.Close(); err != nil {
		t.Fatalf("closing B's index: %v", err)
	}

	if _, err := a.node.AddPeer(context.Background(), bAddr); err == nil {
		t.Fatal("adding a peer that is down reported no error")
	}
	if got := len(a.node.KnownPeers()); got != 1 {
		t.Fatalf("A knows %d peers after a failed add, want the 1 it must keep retrying", got)
	}

	b = startNodeIn(t, "B", bDir, tcpListen(portB))
	if b.node.PeerID() != bID {
		t.Fatalf("B restarted as %s, want %s", short(b.node.PeerID().String()), short(bID.String()))
	}
	waitForConnected(t, a, bID)

	campaign := refOf("campaign-p1a-late-peer")
	a.watch(campaign)
	b.watch(campaign)
	waitForGossipMesh(t, campaign, a, b)
	ev := a.announce(protocol.KindCampaignCreate, campaign, "", nil, 1700001400,
		map[string]any{"title": "a peer added while it was down"})
	waitFor(t, "B received the event from the node that kept retrying it", func() bool { return b.has(ev.EventID) })
}

// A node refuses to be its own peer, refuses to talk to a peer it was never
// told about, and refuses an address it cannot dial: the peer list is the
// boundary of what this node talks to.
func TestSelfPeerAndUnknownPeerAreRefused(t *testing.T) {
	solo := startNode(t, "solo", nil)

	if _, err := solo.node.AddPeer(context.Background(), solo.firstAddr()); err == nil {
		t.Fatal("a node accepted itself as a peer")
	} else if !strings.Contains(err.Error(), "own peer") {
		t.Fatalf("self peer error %q, want it to say a node cannot be its own peer", err.Error())
	}
	if _, err := solo.node.Remote(peer.ID("12D3KooWUnknownPeerId")); err == nil {
		t.Fatal("Remote accepted a peer this node never learned about")
	} else if !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("Remote error %#v, want %v", err, ErrUnknownPeer)
	}
	if _, err := solo.node.AddPeer(context.Background(), "/ip4/127.0.0.1/tcp/0"); err == nil {
		t.Fatal("a peer address with no peer id was accepted")
	}
	if _, err := solo.node.AddPeer(context.Background(), "not-a-multiaddr"); err == nil {
		t.Fatal("a string that is not a multiaddr was accepted")
	}
	if got := len(solo.node.KnownPeers()); got != 0 {
		t.Fatalf("the node knows %d peers, want none", got)
	}
	if got := len(solo.node.ConnectedPeers()); got != 0 {
		t.Fatalf("the node reports %d connected peers, want 0", got)
	}
	if _, err := solo.node.SyncPeer(context.Background(), peer.ID("12D3KooWUnknownPeerId")); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("SyncPeer of an unknown peer error %#v, want %v", err, ErrUnknownPeer)
	}
}

// The gossip topic is derived from the network and the campaign, and a campaign
// id that is not a content address never becomes a topic.
func TestGossipTopicsAreScopedPerNetworkAndCampaign(t *testing.T) {
	campaign := refOf("campaign-topic-shape")
	name, err := TopicFor(testNetworkID, campaign)
	if err != nil {
		t.Fatalf("TopicFor: %v", err)
	}
	if name != "/abundance/"+testNetworkID+"/"+campaign+"/events" {
		t.Fatalf("topic name %q is not the network+campaign shape", name)
	}
	other, err := TopicFor("another.network", campaign)
	if err != nil {
		t.Fatalf("TopicFor for another network: %v", err)
	}
	if other == name {
		t.Fatal("two networks share one gossip topic")
	}
	for _, bad := range []string{"campaign:local", "sha256:ABCD", "sha256:ab", "", "task", "sha256:" + strings.Repeat("z", 64)} {
		if _, err := TopicFor(testNetworkID, bad); err == nil {
			t.Errorf("campaign id %q was accepted as a topic", bad)
		}
	}
	for _, bad := range []string{"bad/network", "with space", ""} {
		if _, err := TopicFor(bad, campaign); err == nil {
			t.Errorf("network id %q was accepted into a topic name", bad)
		}
	}

	// Two campaigns on the same pair of nodes stay separate: an announcement on
	// a topic a node does not follow never lands in that node's index. Both nodes
	// are quiet here, so the gossip subscription is the only thing that could
	// carry the event, and the manual pull below is what has to bring it.
	a := startNode(t, "topic-A", nil, true)
	b := startNode(t, "topic-B", nil, true)
	a.addPeer(b)
	waitForConnected(t, a, b.node.PeerID())
	watched := refOf("campaign-watched")
	ignored := refOf("campaign-ignored")
	b.watch(watched)
	waitForJoined(t, b, watched)
	ev := a.announce(protocol.KindCampaignCreate, ignored, "", nil, 1700001500,
		map[string]any{"title": "a campaign this peer does not follow"})
	time.Sleep(1 * time.Second)
	if b.has(ev.EventID) {
		t.Fatal("B received an event announced on a campaign topic it never joined")
	}
	res, err := b.node.SyncPeer(context.Background(), a.node.PeerID())
	if err != nil {
		t.Fatalf("B syncing from A: %v", err)
	}
	if res.Ingested != 1 || !b.has(ev.EventID) {
		t.Fatalf("B pulled %d events, want the 1 event it asked for", res.Ingested)
	}
}

// The cap and the paging are framing rules, checked on both directions, and a
// long answer is reassembled byte for byte.
func TestWireCapIsEnforcedOnBothSides(t *testing.T) {
	// A declared length over the cap is refused without reading a payload byte,
	// and the refusal says how large the peer claimed to be.
	payload := bytes.Repeat([]byte("x"), 32)
	var buf bytes.Buffer
	buf.Write(binary.AppendUvarint(nil, 8*MaxFrameBytes))
	buf.Write(payload)
	_, err := readFrame(&buf)
	if !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("readFrame error %#v, want %v", err, ErrFrameTooLarge)
	}
	if !strings.Contains(err.Error(), fmt.Sprint(8*MaxFrameBytes)) {
		t.Fatalf("the refusal %q does not report the declared size", err.Error())
	}
	if buf.Len() != len(payload) {
		t.Fatalf("an oversized frame consumed %d payload bytes, want 0", len(payload)-buf.Len())
	}

	// A frame exactly at the cap is fine; one byte over is not.
	if err := writeRawFrame(io.Discard, make([]byte, MaxFrameBytes)); err != nil {
		t.Fatalf("a frame exactly at the cap was refused: %v", err)
	}
	if err := writeRawFrame(io.Discard, make([]byte, MaxFrameBytes+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("an over-cap write error %#v, want %v", err, ErrFrameTooLarge)
	}

	// A long list of ids is split into cap-sized frames and reassembled exactly.
	many := make([]string, 0, 20000)
	for i := 0; i < 20000; i++ {
		many = append(many, refOf(fmt.Sprintf("bulk-id-%d", i)))
	}
	var wire bytes.Buffer
	if err := writeResponse(&wire, Response{IDs: many}); err != nil {
		t.Fatalf("writing a chunked id list: %v", err)
	}
	got, err := readResponse(&wire)
	if err != nil {
		t.Fatalf("reading a chunked id list: %v", err)
	}
	if len(got.IDs) != len(many) {
		t.Fatalf("the reader reassembled %d ids, want %d", len(got.IDs), len(many))
	}
	for i := range many {
		if got.IDs[i] != many[i] {
			t.Fatalf("id %d changed while being chunked: got %q", i, got.IDs[i])
		}
	}

	// A long answer of events is chunked too, and the events survive intact.
	events := make([]protocol.Event, 0, 30)
	for i := 0; i < 30; i++ {
		e := &protocol.Event{
			Kind:       protocol.KindResultSubmitted,
			NetworkID:  testNetworkID,
			CampaignID: refOf("campaign-large"),
			TaskID:     refOf("task-large"),
			Parents:    []string{},
			CreatedAt:  protocol.Timestamp(time.Unix(1700002000+int64(i), 0).UTC()),
			Payload:    map[string]any{"seq": i, "body": strings.Repeat("a", 60000)},
		}
		signed, err := protocol.Sign(e, testKey(t))
		if err != nil {
			t.Fatalf("signing large event %d: %v", i, err)
		}
		events = append(events, *signed)
	}
	total := 0
	for i := range events {
		raw, err := jsonMarshalEvent(&events[i])
		if err != nil {
			t.Fatalf("marshalling event %d: %v", i, err)
		}
		total += len(raw)
	}
	if total <= MaxFrameBytes {
		t.Fatalf("the test events total %d bytes, want more than the %d byte cap to prove chunking", total, MaxFrameBytes)
	}
	wire.Reset()
	if err := writeResponse(&wire, Response{Events: events}); err != nil {
		t.Fatalf("writing a chunked event answer: %v", err)
	}
	if wire.Len() < total {
		t.Fatalf("wire bytes %d, want at least the %d encoded event bytes", wire.Len(), total)
	}
	got, err = readResponse(&wire)
	if err != nil {
		t.Fatalf("reading a chunked event answer: %v", err)
	}
	if len(got.Events) != len(events) {
		t.Fatalf("the reader reassembled %d events, want %d", len(got.Events), len(events))
	}
	for i := range got.Events {
		if got.Events[i].EventID != events[i].EventID {
			t.Fatalf("event %d changed while being chunked", i)
		}
		if err := protocol.Verify(&got.Events[i]); err != nil {
			t.Fatalf("event %d does not verify after reassembly: %v", i, err)
		}
	}

	// A malformed frame is a malformed frame, not a partial answer.
	for _, bad := range []string{"", "not json", `{"events":[`, `{"unknown":1}`} {
		var w bytes.Buffer
		if err := writeRawFrame(&w, []byte(bad)); err != nil {
			t.Fatalf("writing frame %q: %v", bad, err)
		}
		if _, err := readResponse(&w); !errors.Is(err, ErrMalformedFrame) {
			t.Errorf("readResponse(%q) error %#v, want %v", bad, err, ErrMalformedFrame)
		}
	}

	// A request list longer than this protocol allows is refused before it is
	// sent, and the refusal names the limit.
	oversized := make([]string, MaxIDsPerRequest+1)
	for i := range oversized {
		oversized[i] = refOf(fmt.Sprintf("oversized-%d", i))
	}
	err = writeRequest(io.Discard, Request{Kind: ReqGet, IDs: oversized})
	if !errors.Is(err, ErrProtocolViolation) {
		t.Fatalf("an oversized id list error %#v, want %v", err, ErrProtocolViolation)
	}
	if !strings.Contains(err.Error(), fmt.Sprint(MaxIDsPerRequest)) {
		t.Fatalf("the refusal %q does not name the limit", err.Error())
	}
}

// The known-peer list is the file a node restarts into: it validates what it
// stores, reloads what it wrote, and reports a file it did not write.
func TestPeerBookPersistsAndValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "peers.json")

	one, err := NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	two, err := NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}

	book, err := OpenPeerBook(path)
	if err != nil {
		t.Fatalf("OpenPeerBook on a missing file: %v", err)
	}
	if book.Len() != 0 {
		t.Fatalf("a new peer book has %d peers, want 0", book.Len())
	}
	if _, err := book.AddMultiaddr("/ip4/127.0.0.1/tcp/4001"); err == nil {
		t.Fatal("a peer address without a peer id was accepted")
	}
	tcpAddr := PeerAddr(one.ID, mustAddr(t, "/ip4/127.0.0.1/tcp/4001"))
	quicAddr := PeerAddr(two.ID, mustAddr(t, "/ip4/127.0.0.1/udp/4002/quic-v1"))
	if _, err := book.AddMultiaddr(tcpAddr); err != nil {
		t.Fatalf("AddMultiaddr(%s): %v", tcpAddr, err)
	}
	if _, err := book.AddMultiaddr(quicAddr); err != nil {
		t.Fatalf("AddMultiaddr(%s): %v", quicAddr, err)
	}
	if err := book.Add(peer.AddrInfo{ID: one.ID, Addrs: mustAddrs(t, "/ip4/10.0.0.1")}); err == nil {
		t.Fatal("an address with no transport was accepted")
	}
	if err := book.Add(peer.AddrInfo{ID: one.ID, Addrs: mustAddrs(t, "/ip4/10.0.0.1/tcp/1")}); err != nil {
		t.Fatalf("a plain TCP address was refused: %v", err)
	}
	if err := book.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloaded, err := OpenPeerBook(path)
	if err != nil {
		t.Fatalf("reloading the peer book: %v", err)
	}
	if reloaded.Len() != book.Len() {
		t.Fatalf("the reloaded book has %d peers, want %d", reloaded.Len(), book.Len())
	}
	for _, want := range []peer.AddrInfo{book.Info(one.ID), book.Info(two.ID)} {
		got := reloaded.Info(want.ID)
		if got.ID == "" {
			t.Fatalf("the reloaded book lost peer %s", short(want.ID.String()))
		}
		if len(got.Addrs) != len(want.Addrs) {
			t.Fatalf("peer %s has %d addresses after a reload, want %d", short(want.ID.String()), len(got.Addrs), len(want.Addrs))
		}
	}
	if err := reloaded.Remove(two.ID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if err := reloaded.Remove(two.ID); !errors.Is(err, ErrUnknownPeer) {
		t.Fatalf("removing an unknown peer error %#v, want %v", err, ErrUnknownPeer)
	}

	// A JSON file that is not a peer list is reported as such.
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte(`{"version":99,"peers":[]}`), 0o644); err != nil {
		t.Fatalf("writing a bad peer file: %v", err)
	}
	if _, err := OpenPeerBook(badPath); err == nil {
		t.Fatal("a peer file with an unknown version was accepted")
	} else if !strings.Contains(err.Error(), "version") {
		t.Fatalf("bad peer file error %q, want it to name the version", err.Error())
	}

	// Reconnect backoff grows per peer, stays bounded, and one unreachable peer
	// does not slow the reachable ones down.
	table := newRetryTable(100*time.Millisecond, 2*time.Second)
	var prev time.Duration
	for i := 0; i < 8; i++ {
		d := table.delay(peer.ID("unreachable"), time.Now())
		if d < prev {
			t.Fatalf("the backoff shrank from %v to %v", prev, d)
		}
		if d > 2*time.Second {
			t.Fatalf("the backoff exceeded its 2s ceiling: %v", d)
		}
		prev = d
		if !table.wait(peer.ID("unreachable"), time.Now()) {
			t.Fatal("a peer with a fresh failure is not inside its backoff window")
		}
	}
	table.reset(peer.ID("unreachable"))
	if table.wait(peer.ID("unreachable"), time.Now()) {
		t.Fatal("a peer that came back is still inside a backoff window")
	}
	if d := table.delay(peer.ID("reachable"), time.Now()); d != 100*time.Millisecond {
		t.Fatalf("a fresh peer's first delay is %v, want the 100ms base", d)
	}
}

// Test helpers.

func openIndex(t *testing.T, dir, name string) *store.Index {
	t.Helper()
	cas, err := store.NewCAS(filepath.Join(dir, name+"-cas"))
	if err != nil {
		t.Fatalf("%s: NewCAS: %v", name, err)
	}
	ix, err := store.OpenIndex(context.Background(), filepath.Join(dir, name+".db"), cas)
	if err != nil {
		t.Fatalf("%s: OpenIndex: %v", name, err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return ix
}

func mustAddr(t *testing.T, raw string) ma.Multiaddr {
	t.Helper()
	m, err := ma.NewMultiaddr(raw)
	if err != nil {
		t.Fatalf("bad multiaddr %q: %v", raw, err)
	}
	return m
}

func mustAddrs(t *testing.T, raw ...string) []ma.Multiaddr {
	t.Helper()
	out := make([]ma.Multiaddr, 0, len(raw))
	for _, s := range raw {
		out = append(out, mustAddr(t, s))
	}
	return out
}

// testKey is a fixed test-only signing key. TEST ONLY: never sign a real event
// with it.
func testKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = 0x07
	}
	return ed25519.NewKeyFromSeed(seed)
}

func jsonMarshalEvent(e *protocol.Event) ([]byte, error) { return json.Marshal(e) }

// The transport client must be usable by internal/sync unchanged. These are the
// "implements sync.Peer, sync.StrictPeer, sync.ArtifactPeer" requirements of
// TASK_P1-a, checked at compile time rather than by a test that could be skipped.
var (
	_ absync.Peer         = (*Remote)(nil)
	_ absync.StrictPeer   = (*Remote)(nil)
	_ absync.ArtifactPeer = (*Remote)(nil)
	_ absync.Local        = (*store.Index)(nil)
)

// evilPeer is a libp2p host that speaks this framing correctly and this content
// wrongly: it advertises two events and serves both, one of them with a payload
// changed after its signature was made.
type evilPeer struct {
	id   peer.ID
	addr string
	host host.Host
	bad  *protocol.Event
	good *protocol.Event
}

func startEvilPeer(t *testing.T) *evilPeer {
	t.Helper()

	author, err := NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity for the evil peer's author key: %v", err)
	}
	campaign := refOf("campaign-evil-peer")
	good, err := protocol.Sign(&protocol.Event{
		Kind:       protocol.KindResultSubmitted,
		NetworkID:  testNetworkID,
		CampaignID: campaign,
		TaskID:     refOf("task-evil"),
		Parents:    []string{},
		CreatedAt:  protocol.Timestamp(time.Unix(1700001300, 0).UTC()),
		Payload:    map[string]any{"status": "succeeded", "note": "this one is honest"},
	}, author.Ed25519)
	if err != nil {
		t.Fatalf("signing the honest event: %v", err)
	}
	forged, err := protocol.Sign(&protocol.Event{
		Kind:       protocol.KindResultSubmitted,
		NetworkID:  testNetworkID,
		CampaignID: campaign,
		TaskID:     refOf("task-evil"),
		Parents:    []string{},
		CreatedAt:  protocol.Timestamp(time.Unix(1700001301, 0).UTC()),
		Payload:    map[string]any{"status": "succeeded", "note": "the claim before it was changed"},
	}, author.Ed25519)
	if err != nil {
		t.Fatalf("signing the event to forge: %v", err)
	}
	// The id and signature of a signed event, with a payload that no longer
	// matches them: exactly what a peer could put on the wire.
	forged.Payload = map[string]any{"status": "succeeded", "note": "the claim a peer would rather this node stored"}
	if err := protocol.Verify(forged); err == nil {
		t.Fatal("the forged event verifies, so this test proves nothing")
	}

	h, err := libp2p.New(
		libp2p.Identity(author.PrivKey),
		libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"),
	)
	if err != nil {
		t.Fatalf("starting the evil peer host: %v", err)
	}
	id, err := peer.IDFromPrivateKey(author.PrivKey)
	if err != nil {
		t.Fatalf("peer id of the evil peer: %v", err)
	}
	serve := func(s network.Stream) {
		defer func() { _ = s.Close() }()
		r := bufio.NewReader(s)
		w := bufio.NewWriter(s)
		for {
			if err := s.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
				return
			}
			data, err := readFrame(r)
			if err != nil {
				return
			}
			req, err := decodeRequest(data)
			if err != nil {
				return
			}
			var resp Response
			switch req.Kind {
			case ReqHave:
				resp = Response{IDs: []string{forged.EventID, good.EventID}}
			case ReqGet:
				resp = Response{Events: []protocol.Event{*forged, *good}}
			case ReqHaveArtifacts:
				resp = Response{Artifacts: []string{}}
			default:
				resp = Response{Error: "the evil peer does not answer this request"}
			}
			if err := writeResponse(w, resp); err != nil {
				return
			}
		}
	}
	h.SetStreamHandler(ProtocolID, serve)

	addrs := h.Addrs()
	if len(addrs) == 0 {
		t.Fatal("the evil peer has no listen address")
	}
	ep := &evilPeer{id: id, addr: PeerAddr(id, addrs[0]), host: h, bad: forged, good: good}
	t.Cleanup(func() { _ = h.Close() })
	return ep
}
