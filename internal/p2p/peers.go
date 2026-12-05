// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
)

// PeerBookVersion tags the known-peers file so a reader can tell a peer list
// from some other JSON it did not write.
const PeerBookVersion = 1

// DefaultReconnectBase is the first wait before redialing a known peer, and
// DefaultReconnectMax the ceiling of the exponential backoff behind it
// (DEVELOPMENT.md §4.2: "실패하면 재시도/오프라인 대기").
const (
	DefaultReconnectBase = 500 * time.Millisecond
	DefaultReconnectMax  = 30 * time.Second
)

// ErrUnknownPeer reports a peer ID this node has never been told about.
var ErrUnknownPeer = errors.New("p2p: peer is not in the known peer list")

// peerBookFile is the persisted known-peer list: DEVELOPMENT.md §4.1 route 4,
// "reuse peer addresses saved from a previous run".
type peerBookFile struct {
	Version int          `json:"version"`
	Peers   []peerRecord `json:"peers"`
}

type peerRecord struct {
	ID    string   `json:"id"`
	Addrs []string `json:"addrs"`
}

// PeerBook is the node's list of peers to keep trying, persisted so a restart
// finds the network it already had.
type PeerBook struct {
	mu    sync.Mutex
	path  string
	peers map[peer.ID]peer.AddrInfo
}

// OpenPeerBook loads the peer list from path. A missing file is an empty book,
// not an error: a node's first run has no peers yet.
func OpenPeerBook(path string) (*PeerBook, error) {
	b := &PeerBook{path: path, peers: map[peer.ID]peer.AddrInfo{}}
	if path == "" {
		// An empty path is the documented "no persistence" setting: the book lives
		// in memory only, and Save is a no-op.
		return b, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return b, nil
		}
		return nil, fmt.Errorf("p2p: reading peer list: %w", err)
	}
	var f peerBookFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("p2p: %s is not a peer list: %w", path, err)
	}
	if f.Version != PeerBookVersion {
		return nil, fmt.Errorf("p2p: %s has peer list version %d, expected %d", path, f.Version, PeerBookVersion)
	}
	for _, rec := range f.Peers {
		id, err := peer.Decode(rec.ID)
		if err != nil {
			return nil, fmt.Errorf("p2p: %s: peer id %q: %w", path, rec.ID, err)
		}
		addrs := make([]ma.Multiaddr, 0, len(rec.Addrs))
		for _, s := range rec.Addrs {
			m, err := ma.NewMultiaddr(s)
			if err != nil {
				return nil, fmt.Errorf("p2p: %s: peer %s addr %q: %w", path, rec.ID, s, err)
			}
			addrs = append(addrs, m)
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("p2p: %s: peer %s has no address", path, rec.ID)
		}
		b.peers[id] = peer.AddrInfo{ID: id, Addrs: addrs}
	}
	return b, nil
}

// Add records (or refreshes) one peer. An address carrying a /p2p/<peerid>
// part supplies its own peer ID; otherwise the caller must have dialled it
// already and passes the ID it learned.
func (b *PeerBook) Add(info peer.AddrInfo) error {
	if info.ID == "" {
		return fmt.Errorf("p2p: peer has no ID")
	}
	if len(info.Addrs) == 0 {
		return fmt.Errorf("p2p: peer %s has no address", info.ID)
	}
	for _, a := range info.Addrs {
		if err := validateDialAddr(a); err != nil {
			return err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	prev, ok := b.peers[info.ID]
	merged := info.Addrs
	if ok {
		merged = mergeAddrs(prev.Addrs, info.Addrs)
	}
	b.peers[info.ID] = peer.AddrInfo{ID: info.ID, Addrs: merged}
	return nil
}

// AddMultiaddr parses a multiaddr and records the peer it names. This is the
// "manual peer add by multiaddr" path of DEVELOPMENT.md §4.1.
func (b *PeerBook) AddMultiaddr(raw string) (peer.AddrInfo, error) {
	m, err := ma.NewMultiaddr(raw)
	if err != nil {
		return peer.AddrInfo{}, fmt.Errorf("p2p: bad multiaddr %q: %w", raw, err)
	}
	info, err := peer.AddrInfoFromP2pAddr(m)
	if err != nil {
		return peer.AddrInfo{}, fmt.Errorf("p2p: multiaddr %q names no peer: %w", raw, err)
	}
	if err := b.Add(*info); err != nil {
		return peer.AddrInfo{}, err
	}
	return b.Info(info.ID), nil
}

// Remove forgets a peer.
func (b *PeerBook) Remove(id peer.ID) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.peers[id]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownPeer, id)
	}
	delete(b.peers, id)
	return nil
}

// Info returns the stored AddrInfo for a peer, or the zero value.
func (b *PeerBook) Info(id peer.ID) peer.AddrInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.peers[id]
}

// All returns every known peer, sorted by ID so a status listing and a test
// assertion are stable.
func (b *PeerBook) All() []peer.AddrInfo {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]peer.AddrInfo, 0, len(b.peers))
	for _, info := range b.peers {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Len reports how many peers this node knows.
func (b *PeerBook) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.peers)
}

// Path is the file this book reads and writes.
func (b *PeerBook) Path() string { return b.path }

// Save writes the book atomically: a crash mid-write must not leave a peer list
// that no run can load, because that is how a node forgets its whole network.
func (b *PeerBook) Save() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.path == "" {
		return nil
	}
	if dir := filepath.Dir(b.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("p2p: creating peer list directory: %w", err)
		}
	}
	f := peerBookFile{Version: PeerBookVersion, Peers: make([]peerRecord, 0, len(b.peers))}
	for _, info := range b.AllRef() {
		rec := peerRecord{ID: info.ID.String()}
		for _, a := range info.Addrs {
			rec.Addrs = append(rec.Addrs, a.String())
		}
		f.Peers = append(f.Peers, rec)
	}
	sort.Slice(f.Peers, func(i, j int) bool { return f.Peers[i].ID < f.Peers[j].ID })
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("p2p: encoding peer list: %w", err)
	}
	tmp := b.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("p2p: writing peer list: %w", err)
	}
	if err := os.Rename(tmp, b.path); err != nil {
		return fmt.Errorf("p2p: replacing peer list: %w", err)
	}
	return nil
}

// AllRef is the internal sorted view used by Save.
func (b *PeerBook) AllRef() []peer.AddrInfo {
	out := make([]peer.AddrInfo, 0, len(b.peers))
	for _, info := range b.peers {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// validateDialAddr rejects an address this node cannot dial: it must end in a
// transport, with the /p2p/<peer id> part ignored because libp2p authenticates
// the transport address with the peer's key.
func validateDialAddr(a ma.Multiaddr) error {
	if a == nil {
		return fmt.Errorf("p2p: nil multiaddr")
	}
	transport := dialAddr(a)
	if transport == nil {
		return fmt.Errorf("p2p: multiaddr %s names no transport", a)
	}
	protocols := transport.Protocols()
	last := protocols[len(protocols)-1].Code
	switch last {
	case ma.P_TCP, ma.P_QUIC_V1, ma.P_QUIC:
		return nil
	}
	return fmt.Errorf("p2p: multiaddr %s does not end in a transport this node dials", a)
}

// dialAddr strips the /p2p/<peer id> part of an address, returning the transport
// address, or nil when the address names no transport.
func dialAddr(a ma.Multiaddr) ma.Multiaddr {
	s := a.String()
	if i := strings.LastIndex(s, "/p2p/"); i > 0 {
		stripped, err := ma.NewMultiaddr(s[:i])
		if err != nil || stripped == nil || len(stripped.Protocols()) == 0 {
			return nil
		}
		return stripped
	}
	if len(a.Protocols()) == 0 {
		return nil
	}
	return a
}

// mergeAddrs unions two address lists for the same peer, keeping first-seen
// order so a re-dial prefers the address that worked before.
func mergeAddrs(old, fresh []ma.Multiaddr) []ma.Multiaddr {
	seen := make(map[string]struct{}, len(old)+len(fresh))
	out := make([]ma.Multiaddr, 0, len(old)+len(fresh))
	for _, a := range append(append([]ma.Multiaddr{}, old...), fresh...) {
		key := a.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, a)
	}
	return out
}

// retryTable holds one exponential backoff clock per peer, so one unreachable
// peer does not slow down the peers that are reachable.
type retryTable struct {
	mu     sync.Mutex
	base   time.Duration
	max    time.Duration
	states map[peer.ID]*retryState
}

type retryState struct {
	attempts int
	next     time.Time
}

func newRetryTable(base, max time.Duration) *retryTable {
	if base <= 0 {
		base = DefaultReconnectBase
	}
	if max < base {
		max = base
	}
	return &retryTable{base: base, max: max, states: map[peer.ID]*retryState{}}
}

// delay returns how long this peer should wait before its next attempt.
func (t *retryTable) delay(id peer.ID, now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.states[id]
	if st == nil {
		st = &retryState{}
		t.states[id] = st
	}
	d := t.base
	for i := 0; i < st.attempts; i++ {
		d *= 2
		if d >= t.max {
			d = t.max
			break
		}
	}
	if d > t.max {
		d = t.max
	}
	st.attempts++
	st.next = now.Add(d)
	return d
}

// wait reports whether this peer is still inside its backoff window.
func (t *retryTable) wait(id peer.ID, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.states[id]
	return st != nil && now.Before(st.next)
}

// fail records one failed dial.
func (t *retryTable) fail(id peer.ID, now time.Time) { t.delay(id, now) }

// reset forgets a peer's failures, so a peer that came back is retried fast.
func (t *retryTable) reset(id peer.ID) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.states, id)
}
