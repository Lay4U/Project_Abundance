// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sort"
	"sync"
	"time"

	kad "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	relayv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/relay"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/project-abundance/abundance/internal/store"
	absync "github.com/project-abundance/abundance/internal/sync"
	"github.com/project-abundance/abundance/protocol"
)

// DefaultRequestTimeout bounds one sync request on one stream. It is a per
// request budget rather than a per connection budget: a long paged Get is
// allowed to take as many budgets as it needs, while a peer that stops
// answering is dropped in seconds instead of hanging a SyncFrom forever.
const DefaultRequestTimeout = 15 * time.Second

// DefaultListenAddrs bind TCP and QUIC over loopback on OS-chosen ports, which
// is the transport pair DEVELOPMENT.md §2.3 names. A real node passes its own
// public addresses instead.
var DefaultListenAddrs = []string{"/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1"}

// DefaultWatchInterval is how often the reconnect loop looks at known peers.
const DefaultWatchInterval = 2 * time.Second

// ErrClosed reports an operation on a node whose transport is already shut down.
var ErrClosed = errors.New("p2p: node is closed")

// Config configures one node. A zero Config is not useful because Index is
// required, but everything else has a default, so a test node and a production
// node differ only by the paths and addresses they pass.
type Config struct {
	// Identity is the node's key. When nil, KeyFile is loaded, or a fresh
	// Ed25519 identity is generated and saved to KeyFile when one is named.
	Identity *Identity
	// KeyFile is where the node key is read from and written to. Empty means
	// the identity lives in memory only.
	KeyFile string
	// Index is the local event index this node serves and ingests into. A peer
	// never touches another node's SQLite; it only sees what this method allows.
	Index *store.Index
	// NetworkID restricts which events this node gossips and ingests. Defaults
	// to protocol.DefaultNetworkID, so an in-process test network cannot mix
	// with the production one.
	NetworkID string
	// ListenAddrs overrides DefaultListenAddrs. The transports a node runs are
	// derived from these addresses: a TCP-only list gives a TCP-only node.
	ListenAddrs []string
	// PeerFile is the known-peer list. Empty disables persistence.
	PeerFile string
	// DisablePubSub turns off GossipSub, for a node that only ever syncs on
	// request.
	DisablePubSub bool
	// DisableReconnect stops the dial loop, for a test that dials by hand.
	DisableReconnect bool
	// RequestTimeout overrides DefaultRequestTimeout.
	RequestTimeout time.Duration
	// WatchInterval overrides DefaultWatchInterval.
	WatchInterval time.Duration
	// ReconnectBase and ReconnectMax override the backoff defaults.
	ReconnectBase time.Duration
	ReconnectMax  time.Duration
	// GossipHeartbeat speeds up or slows down GossipSub's own clock. Zero keeps
	// the library default; tests shorten it so a three-node mesh converges
	// without the test waiting on a one-second heartbeat.
	GossipHeartbeat time.Duration
	// DHT turns on Kademlia discovery under DHTProtocolPrefix. It is opt-in so a
	// test node that dials by hand runs no background routing traffic.
	DHT bool
	// BootstrapPeers are the multiaddrs (with /p2p/ID) the DHT starts from, in
	// order. Nothing is hardcoded: an empty list means this node knows only the
	// peers it was given. Dead entries are tolerated.
	BootstrapPeers []string
	// Relay is the Circuit Relay v2 policy: whether this node relays for others,
	// and which relays it reserves a slot on.
	Relay RelayConfig
	// ArchiveMaxBytes, when positive, makes this node an archive that stores
	// pulled artifacts up to that many bytes. Zero means no archive role.
	ArchiveMaxBytes int64
	// Log receives this node's transport decisions: a peer dialed, a frame
	// refused, an announcement pulled. Nil means quiet.
	Log *slog.Logger
	// Telemetry receives per-stage connectivity records (AutoNAT, relay
	// reservation, DCUtR, final connection type) as JSON lines. Nil turns it off.
	Telemetry io.Writer
	// Limits bounds what each remote peer may ask of this node. Zero fields take
	// the Default* values in limits.go.
	Limits Limits
}

// Node is one abundance node on the libp2p transport: a host that serves the
// sync protocol over streams, gossips event announcements over GossipSub, and
// keeps its known peers connected with backoff.
type Node struct {
	cfg    Config
	id     *Identity
	h      host.Host
	index  *store.Index
	local  absync.Local
	book   *PeerBook
	gossip *gossip
	dht    *kad.IpfsDHT
	relay  *relayv2.Relay
	// reservations are the relay slots this node holds, keyed by relay peer. resDone
	// closes when the goroutine that keeps them alive has returned.
	reservations map[peer.ID]relayReservation
	resDone      chan struct{}
	timeout      time.Duration
	budget       *budgets
	watch        time.Duration
	retry        *retryTable
	log          *slog.Logger
	telemetry    *Telemetry

	mu       sync.Mutex
	closed   bool
	campaign map[string]*campaignWatch
	seen     int

	// pullSem (one slot) serializes this node's sync exchanges. DEVELOPMENT.md §2.5 asks for
	// a small replication plan rather than a fan-out, and it keeps one node from
	// writing its own SQLite from a gossip-triggered pull and a manual sync at the
	// same moment.
	pullSem chan struct{}

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

// NewNode builds a node: identity, libp2p host (TCP and QUIC, Noise
// encryption, yamux), the sync stream handler, the GossipSub router, and the
// persisted known-peer list.
func NewNode(ctx context.Context, cfg Config) (*Node, error) {
	if cfg.Index == nil {
		return nil, fmt.Errorf("p2p: Config.Index is required")
	}
	id, err := identityFor(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.NetworkID == "" {
		cfg.NetworkID = protocol.DefaultNetworkID
	}
	if cfg.NetworkID == "" {
		return nil, fmt.Errorf("p2p: Config.NetworkID is required and protocol.DefaultNetworkID is unset")
	}
	cfg.Index.SetNetworkID(cfg.NetworkID)
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	watch := cfg.WatchInterval
	if watch <= 0 {
		watch = DefaultWatchInterval
	}
	lim, err := cfg.Limits.resolved()
	if err != nil {
		return nil, err
	}
	addrs, err := parseAddrs(cfg.ListenAddrs)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		if addrs, err = parseAddrs(DefaultListenAddrs); err != nil {
			return nil, err
		}
	}

	if err := validateRelayConfig(cfg.Relay); err != nil {
		return nil, err
	}
	boot, err := parseBootstrap(cfg.BootstrapPeers)
	if err != nil {
		return nil, err
	}
	// The sync side is validated before the host exists, so a bad budget does
	// not leave a listening socket behind.
	var local absync.Local = cfg.Index
	if cfg.ArchiveMaxBytes > 0 {
		al, err := newArchiveLocal(cfg.Index, cfg.ArchiveMaxBytes)
		if err != nil {
			return nil, err
		}
		local = al
	}

	tel := NewTelemetry(cfg.Telemetry)
	h, err := newHost(id, addrs, cfg, tel)
	if err != nil {
		return nil, err
	}

	book, err := OpenPeerBook(cfg.PeerFile)
	if err != nil {
		_ = h.Close()
		return nil, err
	}

	nodeCtx, cancel := context.WithCancel(ctx)
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	n := &Node{
		cfg:          cfg,
		id:           id,
		h:            h,
		index:        cfg.Index,
		local:        local,
		pullSem:      make(chan struct{}, 1),
		book:         book,
		timeout:      timeout,
		budget:       newBudgets(lim, time.Now),
		watch:        watch,
		retry:        newRetryTable(cfg.ReconnectBase, cfg.ReconnectMax),
		log:          log,
		telemetry:    tel,
		campaign:     map[string]*campaignWatch{},
		reservations: map[peer.ID]relayReservation{},
		ctx:          nodeCtx,
		cancel:       cancel,
		done:         make(chan struct{}),
	}

	h.SetStreamHandler(ProtocolID, n.handleStream)

	if !cfg.DisablePubSub {
		g, err := newGossip(nodeCtx, h, n)
		if err != nil {
			_ = h.Close()
			return nil, err
		}
		n.gossip = g
		// Only peers the operator configured (--peer, persisted in the peer book)
		// become GossipSub direct peers. A direct peer skips mesh scoring, so an
		// arbitrary inbound connection must not get that status.
		h.Network().Notify(&network.NotifyBundle{
			ConnectedF: func(_ network.Network, conn network.Conn) {
				if n.isConfiguredPeer(conn.RemotePeer()) {
					g.addDirectPeer(peer.AddrInfo{ID: conn.RemotePeer()})
				}
			},
		})
	}
	n.startTelemetry()
	rel, err := startRelayService(n, cfg.Relay)
	if err != nil {
		cancel()
		_ = h.Close()
		return nil, err
	}
	n.relay = rel
	if relays, err := parseRelays(cfg.Relay.StaticRelays); err != nil {
		cancel()
		_ = h.Close()
		return nil, err
	} else if len(relays) > 0 {
		if n.gossip != nil {
			for _, ri := range relays {
				n.gossip.addDirectPeer(ri)
			}
		}
		n.resDone = make(chan struct{})
		go n.keepReservations(relays)
	}
	if cfg.DHT {
		d, err := startDHT(nodeCtx, n, boot)
		if err != nil {
			cancel()
			if n.relay != nil {
				_ = n.relay.Close()
			}
			_ = h.Close()
			return nil, err
		}
		n.dht = d
	}
	// The dial loop always runs so Close has a goroutine to wait for; a node with
	// DisableReconnect keeps it alive but idle.
	go n.reconnectLoop()
	return n, nil
}

// identityFor resolves the node key: an explicit identity, a key file, or a
// fresh key written to the key file so the next run is the same node.
func identityFor(cfg Config) (*Identity, error) {
	if cfg.Identity != nil {
		if cfg.KeyFile == "" {
			return cfg.Identity, nil
		}
		stored, err := LoadIdentity(cfg.KeyFile)
		switch {
		case err == nil:
			if stored.ID != cfg.Identity.ID {
				return nil, fmt.Errorf("p2p: %s already holds node key %s; Config.Identity is %s", cfg.KeyFile, stored.ID, cfg.Identity.ID)
			}
			return stored, nil
		case errors.Is(err, os.ErrNotExist):
			if err := cfg.Identity.Save(cfg.KeyFile); err != nil {
				return nil, err
			}
			return cfg.Identity, nil
		default:
			return nil, err
		}
	}
	if cfg.KeyFile != "" {
		return LoadOrCreateIdentity(cfg.KeyFile)
	}
	return NewIdentity()
}

// PeerID is this node's libp2p peer ID.
func (n *Node) PeerID() peer.ID { return n.id.ID }

// AuthorKey is the hex Ed25519 public key this node signs events with.
func (n *Node) AuthorKey() string { return n.id.AuthorKey }

// Identity returns the node identity, for signing events.
func (n *Node) Identity() *Identity { return n.id }

// SignEvent signs an event with this node's own author key and returns it with
// its event id and signature filled in.
func (n *Node) SignEvent(e *protocol.Event) (*protocol.Event, error) { return n.id.SignEvent(e) }

// Host returns the libp2p host for a caller that needs the transport directly.
func (n *Node) Host() host.Host { return n.h }

// Index returns the local event index this node serves.
func (n *Node) Index() *store.Index { return n.index }

// NetworkID is the event namespace this node gossips and ingests.
func (n *Node) NetworkID() string { return n.cfg.NetworkID }

// Addrs are this node's listen addresses with its peer ID appended: what
// `abundance status` prints and what another node is given to dial it.
func (n *Node) Addrs() []string {
	out := make([]string, 0, len(n.h.Addrs()))
	for _, a := range n.h.Addrs() {
		out = append(out, PeerAddr(n.id.ID, a))
	}
	sort.Strings(out)
	return out
}

// AddrInfo is this node in the shape PeerBook and Connect take.
func (n *Node) AddrInfo() peer.AddrInfo {
	return peer.AddrInfo{ID: n.id.ID, Addrs: n.h.Addrs()}
}

// AddPeer records a peer from a multiaddr that names it
// (/ip4/127.0.0.1/tcp/4001/p2p/12D3...) and dials it now. This is
// DEVELOPMENT.md §4.1 route 1, "a user manually adds a peer address". The peer
// is saved before the dial so a failed dial still leaves a peer to retry.
func (n *Node) AddPeer(ctx context.Context, raw string) (peer.ID, error) {
	info, err := n.book.AddMultiaddr(raw)
	if err != nil {
		return "", err
	}
	if info.ID == n.id.ID {
		// A node is not its own peer, and it does not keep the address it was
		// asked to add: a saved self address would be retried forever.
		if err := n.book.Remove(info.ID); err != nil {
			return "", err
		}
		if err := n.book.Save(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("p2p: node %s cannot be its own peer", info.ID)
	}
	if err := n.book.Save(); err != nil {
		return "", err
	}
	if n.gossip != nil {
		n.gossip.addDirectPeer(info)
	}
	if err := n.Connect(ctx, info); err != nil {
		return info.ID, err
	}
	return info.ID, nil
}

// ForgetPeer removes a peer from the persisted list and closes its connections.
func (n *Node) ForgetPeer(id peer.ID) error {
	if err := n.book.Remove(id); err != nil {
		return err
	}
	if err := n.book.Save(); err != nil {
		return err
	}
	if n.gossip != nil {
		n.gossip.removeDirectPeer(id)
	}
	for _, c := range n.h.Network().ConnsToPeer(id) {
		_ = c.Close()
	}
	n.retry.reset(id)
	return nil
}

// Connect dials a known peer over every address the book holds for it.
func (n *Node) Connect(ctx context.Context, info peer.AddrInfo) error {
	if n.isClosed() {
		return ErrClosed
	}
	if info.ID == "" {
		return fmt.Errorf("p2p: connecting to a peer with no ID")
	}
	if info.ID == n.id.ID {
		return fmt.Errorf("p2p: node %s cannot be its own peer", info.ID)
	}
	if len(info.Addrs) == 0 {
		info = n.peerInfo(info.ID)
		if info.ID == "" {
			return fmt.Errorf("%w: %s", ErrUnknownPeer, info.ID)
		}
	}
	if n.isLive(info.ID) {
		n.retry.reset(info.ID)
		return nil
	}
	dialCtx, cancel := context.WithTimeout(ctx, n.timeout)
	defer cancel()
	if err := n.h.Connect(dialCtx, info); err != nil {
		n.retry.fail(info.ID, time.Now())
		return fmt.Errorf("p2p: dialing %s: %w", info.ID, err)
	}
	n.retry.reset(info.ID)
	return nil
}

// isConfiguredPeer reports whether the operator added this peer by hand.
func (n *Node) isConfiguredPeer(id peer.ID) bool { return n.book.Info(id).ID != "" }

// KnownPeers returns the persisted peer list, sorted by peer ID.
func (n *Node) KnownPeers() []peer.AddrInfo { return n.book.All() }

// ConnectedPeers returns the peers this node has a live connection to, which is
// the number `abundance status` prints as its peer count.
func (n *Node) ConnectedPeers() []peer.ID {
	seen := map[peer.ID]struct{}{}
	for _, c := range n.h.Network().Conns() {
		seen[c.RemotePeer()] = struct{}{}
	}
	out := make([]peer.ID, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// IsConnected reports whether this node currently has a connection to a peer.
func (n *Node) IsConnected(id peer.ID) bool {
	return n.isLive(id)
}

// Announce ingests an event locally and gossips its announcement to the
// campaign topic, so a peer that asks is never told yes about something this
// node dropped.
func (n *Node) Announce(ctx context.Context, e *protocol.Event) error {
	if e == nil {
		return fmt.Errorf("p2p: announcing a nil event")
	}
	if e.NetworkID != n.cfg.NetworkID {
		return fmt.Errorf("p2p: event %s belongs to network %q, this node gossips %q", e.EventID, e.NetworkID, n.cfg.NetworkID)
	}
	if _, err := n.local.Ingest(ctx, e); err != nil {
		return fmt.Errorf("p2p: ingesting event %s: %w", e.EventID, err)
	}
	if n.gossip == nil {
		return nil
	}
	if err := n.gossip.announce(ctx, e); err != nil {
		return err
	}
	return nil
}

// WatchCampaign joins one campaign's gossip topic and keeps pulling announced
// events from the peer that announced them. It returns when ctx is cancelled or
// the node closes.
func (n *Node) WatchCampaign(ctx context.Context, campaignID string) error {
	if n.gossip == nil {
		return fmt.Errorf("p2p: this node has pubsub disabled")
	}
	w, err := n.watchFor(ctx, campaignID)
	if err != nil {
		return err
	}
	return w.run(ctx)
}

// StopWatchingCampaign leaves one campaign topic and stops its pull loop.
func (n *Node) StopWatchingCampaign(campaignID string) {
	n.mu.Lock()
	w := n.campaign[campaignID]
	delete(n.campaign, campaignID)
	n.mu.Unlock()
	if w != nil {
		w.stop()
	}
}

// SyncPeer runs a full internal/sync exchange with one peer and ingests what it
// returns. This is the manual path of DEVELOPMENT.md §4.1 route 1.
func (n *Node) SyncPeer(ctx context.Context, id peer.ID) (absync.Result, error) {
	res, err := n.pullFrom(ctx, id)
	if res.Ingested > 0 {
		n.addSeen(res.Ingested)
	}
	return res, err
}

// Remote returns the typed client for one peer: it implements sync.Peer and
// sync.StrictPeer, so internal/sync can drive it directly.
func (n *Node) Remote(id peer.ID) (*Remote, error) {
	if n.isClosed() {
		return nil, ErrClosed
	}
	info := n.peerInfo(id)
	if info.ID == "" {
		return nil, fmt.Errorf("%w: %s", ErrUnknownPeer, id)
	}
	return &Remote{node: n, info: info, timeout: n.timeout}, nil
}

// SeenEvents counts events this node accepted from peers, through gossip pulls
// and manual sync alike.
func (n *Node) SeenEvents() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seen
}

// Close shuts down the dial loop, campaign watchers, subscriptions, the stream
// handler, and the host. It is safe to call twice.
func (n *Node) Close() error {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil
	}
	n.closed = true
	watches := make([]*campaignWatch, 0, len(n.campaign))
	for id, w := range n.campaign {
		watches = append(watches, w)
		delete(n.campaign, id)
	}
	n.mu.Unlock()

	n.cancel()
	<-n.done
	if n.resDone != nil {
		<-n.resDone
	}
	for _, w := range watches {
		w.stop()
	}
	n.h.RemoveStreamHandler(ProtocolID) // a nil handler would panic on streams that arrive during shutdown
	if n.gossip != nil {
		n.gossip.close()
	}
	if n.dht != nil {
		_ = n.dht.Close()
	}
	if n.relay != nil {
		_ = n.relay.Close()
	}
	saveErr := n.book.Save()
	if err := n.h.Close(); err != nil {
		return err
	}
	return saveErr
}

// watchFor returns the campaign watcher, creating and joining its topic once.
// Two callers watching the same campaign share one subscription, which is what
// keeps GossipSub from double-pulling the same announcement.
func (n *Node) watchFor(ctx context.Context, campaignID string) (*campaignWatch, error) {
	n.mu.Lock()
	if w := n.campaign[campaignID]; w != nil {
		n.mu.Unlock()
		return w, nil
	}
	n.mu.Unlock()

	if n.gossip == nil {
		return nil, fmt.Errorf("p2p: this node has pubsub disabled")
	}
	w, err := n.gossip.watch(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	if existing := n.campaign[campaignID]; existing != nil {
		n.mu.Unlock()
		w.stop()
		return existing, nil
	}
	n.campaign[campaignID] = w
	n.mu.Unlock()
	return w, nil
}

// peerInfo prefers the persisted book and falls back to a live connection's
// addresses, so a peer found through gossip is usable before it is ever saved.
func (n *Node) peerInfo(id peer.ID) peer.AddrInfo {
	if info := n.book.Info(id); info.ID != "" {
		return info
	}
	conns := n.h.Network().ConnsToPeer(id)
	if len(conns) == 0 {
		return peer.AddrInfo{}
	}
	addrs := make([]ma.Multiaddr, 0, len(conns))
	for _, c := range conns {
		addrs = append(addrs, c.RemoteMultiaddr())
	}
	return peer.AddrInfo{ID: id, Addrs: addrs}
}

// addSeen records events accepted from peers.
func (n *Node) addSeen(count int) {
	n.mu.Lock()
	n.seen += count
	n.mu.Unlock()
}

// reconnectLoop keeps known peers connected, one backoff clock per peer.
func (n *Node) reconnectLoop() {
	defer close(n.done)
	if n.cfg.DisableReconnect {
		<-n.ctx.Done()
		return
	}
	t := time.NewTicker(n.watch)
	defer t.Stop()
	for {
		select {
		case <-n.ctx.Done():
			return
		case now := <-t.C:
			n.refreshKnownPeers(n.ctx, now)
			n.advertiseToPeers(n.ctx)
			n.syncWithKnownPeers(n.ctx)
		}
	}
}

// isClosed reports whether Close has already started.
func (n *Node) isClosed() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.closed
}

// syncWithKnownPeers pulls from every connected peer. The pull is the whole
// internal/sync exchange, artifacts included, so a peer that was unreachable
// during a publish comes back whole instead of needing a second repair loop.
func (n *Node) syncWithKnownPeers(ctx context.Context) {
	for _, id := range n.ConnectedPeers() {
		if ctx.Err() != nil {
			return
		}
		res, err := n.pullFrom(ctx, id)
		if err != nil {
			n.log.Warn("syncing with a known peer", "peer", shortID(id.String()), "error", err)
			continue
		}
		if res.Ingested > 0 {
			n.addSeen(res.Ingested)
		}
		if err := res.Error(); err != nil {
			n.log.Warn("a peer sync reported rejections", "peer", shortID(id.String()), "error", err)
		}
	}
}

// refreshKnownPeers dials every known peer that is not connected. One backoff
// clock per peer: an unreachable peer is retried on its own schedule and never
// slows the reachable ones down.
func (n *Node) refreshKnownPeers(ctx context.Context, now time.Time) {
	for _, info := range n.book.All() {
		if ctx.Err() != nil {
			return
		}
		if n.isLive(info.ID) {
			n.retry.reset(info.ID)
			continue
		}
		if n.retry.wait(info.ID, now) {
			continue
		}
		if err := n.Connect(ctx, info); err != nil {
			n.retry.fail(info.ID, now)
			n.log.Debug("reconnecting to a known peer", "peer", info.ID.String(), "error", err)
			continue
		}
		n.retry.reset(info.ID)
	}
}

// advertiseToPeers publishes this node's newest known event in each campaign it
// follows, for the peers the gossip mesh does not carry yet: a peer added by
// multiaddr, or a peer that has just come back.
//
// It says nothing about events the peer is missing. It is what makes §4.1 route 1
// and route 3 work without either side being told which campaigns exist: the
// announcement lands on the campaign topic, the peer's watcher pulls, and the
// pull is a whole exchange.
func (n *Node) advertiseToPeers(ctx context.Context) {
	if n.gossip == nil {
		return
	}
	campaigns := n.Watching()
	if len(campaigns) == 0 {
		return
	}
	peers := n.ConnectedPeers()
	if len(peers) == 0 {
		return
	}
	for _, campaignID := range campaigns {
		needsAnnounce := false
		for _, id := range peers {
			if !n.peerFollowsCampaign(campaignID, id) {
				needsAnnounce = true
				break
			}
		}
		if !needsAnnounce {
			continue
		}
		latest := n.latestCampaignEvent(ctx, campaignID)
		if latest == nil {
			continue
		}
		if err := n.gossip.announce(ctx, latest); err != nil {
			n.log.Debug("advertising a campaign to peers", "campaign", campaignID, "error", err)
		}
	}
}

// peerFollowsCampaign reports whether GossipSub already carries a peer on this
// campaign topic, in which case an announcement would only start another sync.
func (n *Node) peerFollowsCampaign(campaignID string, id peer.ID) bool {
	if n.gossip == nil {
		return false
	}
	for _, p := range n.GossipPeers(campaignID) {
		if p == id {
			return true
		}
	}
	return false
}

// latestCampaignEvent returns the newest event this node holds in one campaign,
// or nil when it holds none. §5.2 fixes created_at to a 1 second UTC resolution,
// so the newest event is the one whose timestamp string is largest.
func (n *Node) latestCampaignEvent(ctx context.Context, campaignID string) *protocol.Event {
	events, err := n.index.EventsByCampaign(ctx, campaignID)
	if err != nil || len(events) == 0 {
		return nil
	}
	var best *protocol.Event
	for _, e := range events {
		if best == nil || e.CreatedAt > best.CreatedAt {
			best = e
		}
	}
	return best
}

// sleepWithContext waits for d, or returns false when ctx ends first.
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// shortID keeps an id readable in a log line without hiding it entirely.
func shortID(s string) string {
	if len(s) <= 14 {
		return s
	}
	return s[:8] + "\xe2\x80\xa6" + s[len(s)-4:]
}

// isLive reports whether a peer has a usable connection, direct or relayed. A
// relayed connection is reported by libp2p as Limited, not Connected, and it is
// a working connection for sync, so both count.
func (n *Node) isLive(id peer.ID) bool {
	switch n.h.Network().Connectedness(id) {
	case network.Connected, network.Limited:
		return true
	default:
		return false
	}
}
