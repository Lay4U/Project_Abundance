// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
)

// Default budgets. A peer that stays inside them is never refused; they are
// well above what one sync round or one campaign's announcement burst needs.
const (
	DefaultRequestsPerSec      = 50.0
	DefaultRequestBurst        = 100
	DefaultBytesPerSec         = 4 << 20
	DefaultBytesBurst          = 8 << 20
	DefaultStreamsPerPeer      = 8
	DefaultMaxStreams          = 256
	DefaultAnnouncementsPerSec = 10.0
	DefaultAnnouncementBurst   = 20
	// DefaultGlobalAnnouncementsPerSec bounds announcements across all senders.
	// The per-sender bucket is keyed by a message author a peer can mint freely,
	// so this global bucket is the bound that does not depend on who sends.
	DefaultGlobalAnnouncementsPerSec = 40.0
	DefaultGlobalAnnouncementBurst   = 80
)

// sweepAbove is the number of tracked peers above which idle budgets are
// dropped. An idle budget is one that would be full again by now, so dropping
// it changes nothing a peer can observe.
const sweepAbove = 1024

var (
	// ErrRateLimited reports a peer that spent its request, byte or announcement
	// budget. The stream carrying the request is closed after this frame.
	ErrRateLimited = errors.New("p2p: peer exceeded its sync budget, retry later")
	// ErrTooManyStreams reports a stream refused by the per-peer or global cap.
	ErrTooManyStreams = errors.New("p2p: too many concurrent sync streams")
)

// Limits bounds what remote peers may ask of this node. Each peer gets its own
// token buckets, so one flooding peer exhausts only its own budget. A zero
// field takes its default; a negative field is a configuration error.
type Limits struct {
	// RequestsPerSec is the sustained sync request rate per peer and
	// RequestBurst the bucket size that allows short bursts.
	RequestsPerSec float64
	RequestBurst   int
	// BytesPerSec is the sustained byte budget per peer, counting inbound
	// request frames and outbound answers, and BytesBurst its bucket size. A
	// request is admitted while the budget is not overdrawn; its bytes are
	// charged as they move, so one large answer delays the next request.
	BytesPerSec int64
	BytesBurst  int64
	// StreamsPerPeer caps concurrent inbound sync streams from one peer, and
	// MaxStreams caps them across all peers.
	StreamsPerPeer int
	MaxStreams     int
	// AnnouncementsPerSec and AnnouncementBurst bound the GossipSub announcements
	// processed per sender. Announcements over budget are dropped before any
	// pull; anti-entropy sync repairs what a dropped announcement would have said.
	AnnouncementsPerSec float64
	AnnouncementBurst   int
	// GlobalAnnouncementsPerSec and GlobalAnnouncementBurst bound announcements
	// processed across all senders together.
	GlobalAnnouncementsPerSec float64
	GlobalAnnouncementBurst   int
}

// resolved fills defaults into zero fields and rejects negative ones.
func (l Limits) resolved() (Limits, error) {
	if l.RequestsPerSec < 0 || l.RequestBurst < 0 || l.BytesPerSec < 0 || l.BytesBurst < 0 ||
		l.StreamsPerPeer < 0 || l.MaxStreams < 0 || l.AnnouncementsPerSec < 0 || l.AnnouncementBurst < 0 ||
		l.GlobalAnnouncementsPerSec < 0 || l.GlobalAnnouncementBurst < 0 {
		return Limits{}, fmt.Errorf("p2p: Config.Limits must not be negative")
	}
	def := func(v, d float64) float64 {
		if v == 0 {
			return d
		}
		return v
	}
	defInt := func(v, d int) int {
		if v == 0 {
			return d
		}
		return v
	}
	out := Limits{
		RequestsPerSec:      def(l.RequestsPerSec, DefaultRequestsPerSec),
		RequestBurst:        defInt(l.RequestBurst, DefaultRequestBurst),
		BytesPerSec:         int64(def(float64(l.BytesPerSec), DefaultBytesPerSec)),
		BytesBurst:          int64(def(float64(l.BytesBurst), DefaultBytesBurst)),
		StreamsPerPeer:      defInt(l.StreamsPerPeer, DefaultStreamsPerPeer),
		MaxStreams:          defInt(l.MaxStreams, DefaultMaxStreams),
		AnnouncementsPerSec: def(l.AnnouncementsPerSec, DefaultAnnouncementsPerSec),
		AnnouncementBurst:   defInt(l.AnnouncementBurst, DefaultAnnouncementBurst),

		GlobalAnnouncementsPerSec: def(l.GlobalAnnouncementsPerSec, DefaultGlobalAnnouncementsPerSec),
		GlobalAnnouncementBurst:   defInt(l.GlobalAnnouncementBurst, DefaultGlobalAnnouncementBurst),
	}
	if out.StreamsPerPeer > out.MaxStreams {
		return Limits{}, fmt.Errorf("p2p: Config.Limits.StreamsPerPeer (%d) exceeds MaxStreams (%d)", out.StreamsPerPeer, out.MaxStreams)
	}
	return out, nil
}

// Metrics counts refusals. They are cumulative since the node started.
type Metrics struct {
	// RejectedByRate counts requests, announcements and byte budgets refused by
	// a per-peer token bucket.
	RejectedByRate int64
	// RejectedBySize counts frames declared over MaxFrameBytes, refused before
	// the payload was read.
	RejectedBySize int64
	// RejectedByStreams counts streams refused by the per-peer or global cap.
	RejectedByStreams int64
}

// bucket is a token bucket driven by an explicit clock, so the budget logic is
// deterministic under test.
type bucket struct {
	tokens float64
	rate   float64 // tokens per second
	burst  float64
	last   time.Time
}

func newBucket(rate, burst float64, now time.Time) bucket {
	return bucket{tokens: burst, rate: rate, burst: burst, last: now}
}

func (b *bucket) refill(now time.Time) {
	if now.After(b.last) {
		b.tokens = math.Min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
		b.last = now
	}
}

// has reports whether at least need tokens are available now.
func (b *bucket) has(now time.Time, need float64) bool {
	b.refill(now)
	return b.tokens >= need
}

// spend removes cost tokens. The bucket may go negative; that debt is what
// the next has call sees.
func (b *bucket) spend(now time.Time, cost float64) {
	b.refill(now)
	b.tokens -= cost
}

func (b *bucket) full(now time.Time) bool {
	b.refill(now)
	return b.tokens >= b.burst
}

// peerBudget is everything one remote peer is held to.
type peerBudget struct {
	requests      bucket
	bytes         bucket
	announcements bucket
	streams       int
}

// idle reports whether forgetting this peer would be invisible: no stream open
// and every bucket already back at its burst.
func (pb *peerBudget) idle(now time.Time) bool {
	return pb.streams == 0 && pb.requests.full(now) && pb.bytes.full(now) && pb.announcements.full(now)
}

// budgets enforces Limits across all peers of one node.
type budgets struct {
	lim Limits
	now func() time.Time

	rejectedByRate    atomic.Int64
	rejectedBySize    atomic.Int64
	rejectedByStreams atomic.Int64

	mu      sync.Mutex
	peers   map[peer.ID]*peerBudget
	streams int
	allAnn  bucket
}

func newBudgets(lim Limits, now func() time.Time) *budgets {
	return &budgets{
		lim: lim, now: now, peers: map[peer.ID]*peerBudget{},
		allAnn: newBucket(lim.GlobalAnnouncementsPerSec, float64(lim.GlobalAnnouncementBurst), now()),
	}
}

// peer returns the budget for id, creating it full. Callers hold b.mu.
func (b *budgets) peer(id peer.ID, now time.Time) *peerBudget {
	if pb := b.peers[id]; pb != nil {
		return pb
	}
	if len(b.peers) >= sweepAbove {
		for k, pb := range b.peers {
			if pb.idle(now) {
				delete(b.peers, k)
			}
		}
	}
	pb := &peerBudget{
		requests:      newBucket(b.lim.RequestsPerSec, float64(b.lim.RequestBurst), now),
		bytes:         newBucket(float64(b.lim.BytesPerSec), float64(b.lim.BytesBurst), now),
		announcements: newBucket(b.lim.AnnouncementsPerSec, float64(b.lim.AnnouncementBurst), now),
	}
	b.peers[id] = pb
	return pb
}

// openStream reserves a stream slot for id, or refuses it at the per-peer or
// global cap.
func (b *budgets) openStream(id peer.ID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	pb := b.peer(id, b.now())
	if b.streams >= b.lim.MaxStreams || pb.streams >= b.lim.StreamsPerPeer {
		b.rejectedByStreams.Add(1)
		return false
	}
	pb.streams++
	b.streams++
	return true
}

// closeStream releases a slot taken by openStream.
func (b *budgets) closeStream(id peer.ID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	pb := b.peers[id]
	if pb == nil {
		return
	}
	pb.streams--
	b.streams--
	if now := b.now(); pb.idle(now) {
		delete(b.peers, id)
	}
}

// admitRequest charges one sync request and its inbound frame bytes to id.
// It refuses when the peer has no request token or its byte budget is overdrawn.
func (b *budgets) admitRequest(id peer.ID, inbound int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	pb := b.peer(id, now)
	if !pb.requests.has(now, 1) || !pb.bytes.has(now, 0) {
		b.rejectedByRate.Add(1)
		return false
	}
	pb.requests.spend(now, 1)
	pb.bytes.spend(now, float64(inbound))
	return true
}

// chargeBytes charges the bytes of an answer already written to id's stream.
func (b *budgets) chargeBytes(id peer.ID, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if pb := b.peers[id]; pb != nil {
		pb.bytes.spend(b.now(), float64(n))
	}
}

// admitAnnouncement charges one GossipSub announcement to id.
func (b *budgets) admitAnnouncement(id peer.ID) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	pb := b.peer(id, now)
	if !pb.announcements.has(now, 1) {
		b.rejectedByRate.Add(1)
		return false
	}
	if !b.allAnn.has(now, 1) {
		b.rejectedByRate.Add(1)
		return false
	}
	pb.announcements.spend(now, 1)
	b.allAnn.spend(now, 1)
	return true
}

func (b *budgets) countOversize() { b.rejectedBySize.Add(1) }

func (b *budgets) snapshot() Metrics {
	return Metrics{
		RejectedByRate:    b.rejectedByRate.Load(),
		RejectedBySize:    b.rejectedBySize.Load(),
		RejectedByStreams: b.rejectedByStreams.Load(),
	}
}

// Metrics returns the refusal counters of this node.
func (n *Node) Metrics() Metrics { return n.budget.snapshot() }
