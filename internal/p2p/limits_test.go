// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/event"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/project-abundance/abundance/internal/store"
)

// fakeClock is the budget clock: tests move it instead of sleeping.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestBudgets(lim Limits) (*budgets, *fakeClock) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	lim, err := lim.resolved()
	if err != nil {
		panic(err)
	}
	return newBudgets(lim, clk.now), clk
}

func TestLimitsResolveDefaultsAndRejectNonsense(t *testing.T) {
	tests := []struct {
		name    string
		in      Limits
		wantErr bool
		check   func(t *testing.T, got Limits)
	}{
		{name: "zero value takes every default", check: func(t *testing.T, got Limits) {
			if got.RequestBurst != DefaultRequestBurst || got.MaxStreams != DefaultMaxStreams ||
				got.StreamsPerPeer != DefaultStreamsPerPeer || got.BytesBurst != DefaultBytesBurst {
				t.Fatalf("defaults not filled: %+v", got)
			}
		}},
		{name: "explicit values are kept", in: Limits{RequestBurst: 5, MaxStreams: 4, StreamsPerPeer: 2}, check: func(t *testing.T, got Limits) {
			if got.RequestBurst != 5 || got.MaxStreams != 4 || got.StreamsPerPeer != 2 {
				t.Fatalf("explicit values changed: %+v", got)
			}
		}},
		{name: "negative is an error", in: Limits{RequestBurst: -1}, wantErr: true},
		{name: "per-peer above global is an error", in: Limits{StreamsPerPeer: 9, MaxStreams: 3}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.resolved()
			if (err != nil) != tc.wantErr {
				t.Fatalf("resolved() error = %v, want error %v", err, tc.wantErr)
			}
			if tc.check != nil {
				tc.check(t, got)
			}
		})
	}
}

func TestRequestBudgetRefusesThenRefills(t *testing.T) {
	b, clk := newTestBudgets(Limits{RequestsPerSec: 1, RequestBurst: 3})
	id := peer.ID("flooder")
	for i := 0; i < 3; i++ {
		if !b.admitRequest(id, 0) {
			t.Fatalf("request %d within the burst was refused", i+1)
		}
	}
	if b.admitRequest(id, 0) {
		t.Fatal("request past the burst was admitted")
	}
	if got := b.snapshot().RejectedByRate; got != 1 {
		t.Fatalf("RejectedByRate = %d, want 1", got)
	}
	clk.advance(time.Second)
	if !b.admitRequest(id, 0) {
		t.Fatal("request after one refill second was refused")
	}
}

func TestPeersHaveIndependentBudgets(t *testing.T) {
	b, _ := newTestBudgets(Limits{RequestsPerSec: 0.001, RequestBurst: 1})
	if !b.admitRequest(peer.ID("a"), 0) {
		t.Fatal("first request of peer a refused")
	}
	if b.admitRequest(peer.ID("a"), 0) {
		t.Fatal("second request of peer a admitted past its budget")
	}
	if !b.admitRequest(peer.ID("b"), 0) {
		t.Fatal("peer b refused because peer a was flooding")
	}
}

func TestByteBudgetOverdraftDelaysNextRequest(t *testing.T) {
	b, clk := newTestBudgets(Limits{BytesPerSec: 100, BytesBurst: 100, RequestBurst: 10})
	id := peer.ID("big")
	if !b.admitRequest(id, 0) {
		t.Fatal("first request refused")
	}
	b.chargeBytes(id, 150) // an answer that overdraws the budget by 50
	if b.admitRequest(id, 0) {
		t.Fatal("request admitted while the byte budget is overdrawn")
	}
	clk.advance(500 * time.Millisecond) // 50 bytes back at 100 B/s
	if !b.admitRequest(id, 0) {
		t.Fatal("request refused after the overdraft was repaid")
	}
}

func TestStreamCapsPerPeerAndGlobal(t *testing.T) {
	b, _ := newTestBudgets(Limits{StreamsPerPeer: 1, MaxStreams: 2})
	a, bb, c := peer.ID("a"), peer.ID("b"), peer.ID("c")
	if !b.openStream(a) {
		t.Fatal("first stream of a refused")
	}
	if b.openStream(a) {
		t.Fatal("second stream of a admitted past the per-peer cap")
	}
	if !b.openStream(bb) {
		t.Fatal("first stream of b refused")
	}
	if b.openStream(c) {
		t.Fatal("stream of c admitted past the global cap")
	}
	if got := b.snapshot().RejectedByStreams; got != 2 {
		t.Fatalf("RejectedByStreams = %d, want 2", got)
	}
	b.closeStream(a)
	if !b.openStream(c) {
		t.Fatal("stream of c refused after a slot was released")
	}
}

func TestIdlePeersAreForgotten(t *testing.T) {
	b, clk := newTestBudgets(Limits{RequestsPerSec: 1, RequestBurst: 1})
	id := peer.ID("once")
	if !b.openStream(id) || !b.admitRequest(id, 0) {
		t.Fatal("setup refused")
	}
	b.closeStream(id) // request token is spent, so the budget is not full yet
	if _, ok := b.peers[id]; !ok {
		t.Fatal("a peer with a spent budget was forgotten")
	}
	clk.advance(time.Second)
	if !b.openStream(id) {
		t.Fatal("stream refused")
	}
	b.closeStream(id)
	if _, ok := b.peers[id]; ok {
		t.Fatal("a peer whose budget has refilled was kept")
	}
}

func TestAnnouncementBudgetPerSender(t *testing.T) {
	b, _ := newTestBudgets(Limits{AnnouncementsPerSec: 0.001, AnnouncementBurst: 2})
	id := peer.ID("chatty")
	if !b.admitAnnouncement(id) || !b.admitAnnouncement(id) {
		t.Fatal("announcements within the burst refused")
	}
	if b.admitAnnouncement(id) {
		t.Fatal("announcement past the burst admitted")
	}
	if !b.admitAnnouncement(peer.ID("quiet")) {
		t.Fatal("a quiet sender refused because another flooded")
	}
}

func TestAddrReachabilityEventsOnePerAddress(t *testing.T) {
	pub := mustAddr(t, "/ip4/203.0.113.5/tcp/4001")
	priv := mustAddr(t, "/ip4/198.51.100.7/udp/4001/quic-v1")
	unk := mustAddr(t, "/dns4/node.example/tcp/4001")
	got := addrReachabilityEvents(event.EvtHostReachableAddrsChanged{
		Reachable:   []ma.Multiaddr{pub},
		Unreachable: []ma.Multiaddr{priv},
		Unknown:     []ma.Multiaddr{unk},
	})
	want := []StageEvent{
		{Stage: StageAutoNATv2, Result: "reachable", Reason: pub.String()},
		{Stage: StageAutoNATv2, Result: "unreachable", Reason: priv.String()},
		{Stage: StageAutoNATv2, Result: "unknown", Reason: unk.String()},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// startLimitedNode is startNodeIn with a Limits policy. The node is closed by
// the test cleanup, and a test may close it earlier; Close is idempotent.
func startLimitedNode(t *testing.T, name string, lim Limits) *testNode {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatalf("%s: NewCAS: %v", name, err)
	}
	index, err := store.OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("%s: OpenIndex: %v", name, err)
	}
	cfg := Config{
		Index:          index,
		KeyFile:        filepath.Join(dir, "node.key"),
		PeerFile:       filepath.Join(dir, "peers.json"),
		ListenAddrs:    []string{"/ip4/127.0.0.1/tcp/0"},
		NetworkID:      testNetworkID,
		RequestTimeout: 10 * time.Second,
		Limits:         lim,
	}
	node, err := NewNode(context.Background(), cfg)
	if err != nil {
		t.Fatalf("%s: NewNode: %v", name, err)
	}
	t.Cleanup(func() {
		_ = node.Close()
		_ = index.Close()
	})
	return &testNode{t: t, name: name, dir: dir, index: index, node: node, keyFile: cfg.KeyFile, peerFile: cfg.PeerFile}
}

// TestFloodFromOnePeerIsRateLimitedAndOthersAreServed is the acceptance test
// for per-peer budgets: one peer exhausts its burst and is cut off with a
// protocol error, while another peer asking the same node is still answered.
func TestFloodFromOnePeerIsRateLimitedAndOthersAreServed(t *testing.T) {
	server := startLimitedNode(t, "server", Limits{RequestsPerSec: 0.001, RequestBurst: 3})
	flooder := startNode(t, "flooder", nil, true)
	other := startNode(t, "other", nil)
	flooder.addPeer(server)
	other.addPeer(server)
	waitForConnected(t, flooder, server.node.PeerID())
	waitForConnected(t, other, server.node.PeerID())

	s, err := flooder.node.Host().NewStream(context.Background(), server.node.PeerID(), ProtocolID)
	if err != nil {
		t.Fatalf("opening a stream: %v", err)
	}
	defer func() { _ = s.Reset() }()
	if err := s.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	w := bufio.NewWriter(s)
	r := bufio.NewReader(s)
	for i := 1; i <= 4; i++ {
		if err := writeFrame(w, Request{Kind: ReqHave}); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		if err := w.Flush(); err != nil {
			t.Fatalf("flushing request %d: %v", i, err)
		}
		_, err := readResponse(r)
		if i <= 3 && err != nil {
			t.Fatalf("request %d inside the burst failed: %v", i, err)
		}
		if i == 4 {
			if !errors.Is(err, ErrPeerRefused) || !strings.Contains(err.Error(), "sync budget") {
				t.Fatalf("request 4 error = %v, want a rate-limit refusal", err)
			}
		}
	}
	// The refused stream is closed: no fifth answer.
	if _, err := readResponse(r); err == nil {
		t.Fatal("the stream kept answering after a rate-limit refusal")
	}

	if got := server.node.Metrics().RejectedByRate; got < 1 {
		t.Fatalf("RejectedByRate = %d, want at least 1", got)
	}
	if _, err := other.node.SyncPeer(context.Background(), server.node.PeerID()); err != nil {
		t.Fatalf("a well-behaved peer was refused while another flooded: %v", err)
	}
}

func TestOversizedFrameIsCountedAsSizeRejection(t *testing.T) {
	server := startLimitedNode(t, "server", Limits{})
	client := startNode(t, "client", nil)
	client.addPeer(server)
	waitForConnected(t, client, server.node.PeerID())

	s, err := client.node.Host().NewStream(context.Background(), server.node.PeerID(), ProtocolID)
	if err != nil {
		t.Fatalf("opening a stream: %v", err)
	}
	defer func() { _ = s.Reset() }()
	if err := s.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	if _, err := s.Write(binary.AppendUvarint(nil, 4*MaxFrameBytes)); err != nil {
		t.Fatalf("writing the oversized length: %v", err)
	}
	if _, err := readResponse(bufio.NewReader(s)); !errors.Is(err, ErrPeerRefused) {
		t.Fatalf("oversized frame error = %v, want a refusal", err)
	}
	if got := server.node.Metrics().RejectedBySize; got != 1 {
		t.Fatalf("RejectedBySize = %d, want 1", got)
	}
}

// TestClosingNodesLeavesNoGoroutines runs traffic, including a refused flood,
// then closes both nodes and waits for the goroutine count to return to its
// starting level. The tolerance covers libp2p's own background work, which
// may still be winding down when Close returns.
func TestClosingNodesLeavesNoGoroutines(t *testing.T) {
	const tolerance = 10
	settle := func() int {
		runtime.GC()
		time.Sleep(100 * time.Millisecond)
		return runtime.NumGoroutine()
	}
	baseline := settle()

	server := startLimitedNode(t, "server", Limits{RequestsPerSec: 0.001, RequestBurst: 2, StreamsPerPeer: 1})
	client := startNode(t, "client", nil, true)
	client.addPeer(server)
	waitForConnected(t, client, server.node.PeerID())
	for i := 0; i < 3; i++ {
		s, err := client.node.Host().NewStream(context.Background(), server.node.PeerID(), ProtocolID)
		if err != nil {
			t.Fatalf("stream %d: %v", i, err)
		}
		w := bufio.NewWriter(s)
		_ = writeFrame(w, Request{Kind: ReqHave})
		_ = w.Flush()
		_, _ = readResponse(bufio.NewReader(s))
		_ = s.Reset()
	}
	if err := server.node.Close(); err != nil {
		t.Fatalf("closing server: %v", err)
	}
	if err := client.node.Close(); err != nil {
		t.Fatalf("closing client: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	var now int
	for {
		now = settle()
		if now <= baseline+tolerance || time.Now().After(deadline) {
			break
		}
	}
	if now > baseline+tolerance {
		t.Fatalf("goroutines after close = %d, started at %d (tolerance %d)", now, baseline, tolerance)
	}
}
