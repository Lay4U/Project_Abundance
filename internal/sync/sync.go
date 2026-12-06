// SPDX-License-Identifier: Apache-2.0

// Package sync implements transport-agnostic anti-entropy sync between two
// nodes of the Project Abundance network. It knows nothing about sockets,
// libp2p or HTTP: a remote node is only a Peer that can advertise the event ids
// it holds and return events for requested ids, exactly the "sync protocol that
// exchanges event id lists page by page and requests missing events" described
// in DEVELOPMENT.md §5.2.
package sync

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// DefaultPageSize is the number of event ids requested per Get round.
const DefaultPageSize = 128

// DefaultMaxRounds bounds the number of request rounds, so a peer that keeps
// advertising ids it cannot serve cannot make a sync loop forever.
const DefaultMaxRounds = 8

// Peer is a remote node as seen through any transport.
//
// Have returns the event ids the peer can serve. Get returns the events for the
// requested ids; ids it cannot serve are simply omitted. A peer may return
// additional events it thinks the local node is missing.
type Peer interface {
	Have() []string
	Get(ids []string) []protocol.Event
}

// StrictPeer is the same view with error reporting. When a Peer also implements
// StrictPeer, SyncFrom uses it so a transport or database failure is returned
// instead of being mistaken for "the peer has nothing".
type StrictPeer interface {
	HaveContext(ctx context.Context) ([]string, error)
	GetContext(ctx context.Context, ids []string) ([]protocol.Event, error)
}

// ArtifactPeer is an optional capability: a peer that can also serve artifact
// bytes for the addresses it advertises.
type ArtifactPeer interface {
	HaveArtifacts() []string
	GetArtifact(hash string) ([]byte, error)
}

// Local is the local side of a sync: the node's own durable event index.
// *store.Index satisfies it.
type Local interface {
	HaveIDs(ctx context.Context) ([]string, error)
	MissingIDs(ctx context.Context, ids []string) ([]string, error)
	Ingest(ctx context.Context, e *protocol.Event) (bool, error)
}

// ArtifactLocal is the optional local side of artifact anti-entropy: the index
// reports which registered artifacts are missing or tampered on disk, and which
// bytes it accepts after re-hashing them.
type ArtifactLocal interface {
	VerifyArtifacts(ctx context.Context) ([]string, error)
	StoreArtifact(ctx context.Context, hash string, data []byte) error
}

// ArtifactNeeder is the cheap form of ArtifactLocal's scan: it lists registered
// artifacts whose bytes are absent, by presence check and without re-hashing the
// whole store. SyncFrom prefers it over VerifyArtifacts.
type ArtifactNeeder interface {
	NeededArtifacts(ctx context.Context) ([]string, error)
}

// Defaults for the artifact pull of one SyncFrom call. A peer chooses which
// artifact addresses its events reference, so the pull is capped by count and
// by bytes; what is left over is fetched by a later round.
const (
	DefaultMaxArtifactsPerPull     = 256
	DefaultMaxArtifactBytesPerPull = 64 << 20
)

// Options tunes one sync round. The zero value means the defaults.
type Options struct {
	// PageSize is the number of ids per Get request. Zero means DefaultPageSize.
	PageSize int
	// MaxRounds is the maximum number of request rounds, including the parent
	// chase. Zero means DefaultMaxRounds.
	MaxRounds int
	// NoArtifacts disables the artifact pull that follows the event pull.
	NoArtifacts bool
	// MaxArtifacts and MaxArtifactBytes cap one artifact pull. Zero means
	// DefaultMaxArtifactsPerPull and DefaultMaxArtifactBytesPerPull.
	MaxArtifacts     int
	MaxArtifactBytes int64
}

// Rejection records one item the local node refused, with the reason.
type Rejection struct {
	ID     string
	Reason error
}

// Result is what one SyncFrom call did. Counts are always reported, including
// when the call ends with an error, so a partial sync is never mistaken for a
// full one.
type Result struct {
	// RemoteIDs is how many ids the peer advertised.
	RemoteIDs int
	// MissingRequested is how many of those ids this node did not have.
	MissingRequested int
	// Pulled counts events the peer returned and this node accepted as valid.
	Pulled int
	// Ingested counts events that created a new index row.
	Ingested int
	// Duplicates counts valid events this node already had, i.e. replays that
	// were detected and skipped instead of inserted twice.
	Duplicates int
	// Rejected lists events the peer returned that this node refused.
	Rejected []Rejection
	// NotServed lists ids the peer advertised but did not return.
	NotServed []string
	// MissingParents lists parent ids that are still absent locally, meaning the
	// local DAG is incomplete.
	MissingParents []string
	// ArtifactsPulled counts artifact bytes fetched, re-hashed and stored.
	ArtifactsPulled int
	// ArtifactsRejected lists artifacts the peer served that failed re-hashing.
	ArtifactsRejected []Rejection
	// ArtifactsMissing lists artifacts this node needs but no peer served.
	ArtifactsMissing []string
	// ArtifactsDeferred counts needed artifacts left for a later round because
	// the per-pull count or byte cap was reached.
	ArtifactsDeferred int
	// ArtifactsNotNeeded counts artifacts this node already had intact.
	ArtifactsNotNeeded int
	// Rounds is the number of request rounds used.
	Rounds int
}

// Error returns an error describing the rejections, or nil when nothing was
// rejected. A non-nil SyncFrom error and a non-empty Result.Rejected are the
// same event seen two ways; callers may use either.
func (r Result) Error() error {
	if len(r.Rejected) == 0 && len(r.ArtifactsRejected) == 0 {
		return nil
	}
	return fmt.Errorf("sync: %d event(s) rejected, %d artifact(s) rejected",
		len(r.Rejected), len(r.ArtifactsRejected))
}

// SyncFrom pulls everything local is missing from remote and ingests it.
//
// It asks remote which ids it has, requests only the ids local lacks, verifies
// every returned event with protocol.Verify, and ingests the valid ones. An
// event that fails verification is recorded in Result.Rejected and the rest of
// the batch continues; a tampered event can never abort a sync.
//
// Parents are fetched before their children whenever the peer can serve them, so
// the DAG is ingested parent-first. When a parent is not available anywhere, the
// child is still ingested and the parent id is reported in Result.MissingParents
// rather than losing the child event, because DEVELOPMENT.md §6.3 requires
// convergence without loss after a partition.
//
// When both sides support artifacts, the event pull is followed by an artifact
// pull: every artifact this node's index references but cannot read from its own
// CAS is requested, re-hashed, and only then stored.
func SyncFrom(ctx context.Context, local Local, remote Peer, opts ...Options) (Result, error) {
	options := Options{}
	if len(opts) > 0 {
		options = opts[0]
	}
	if options.PageSize <= 0 {
		options.PageSize = DefaultPageSize
	}
	if options.MaxRounds <= 0 {
		options.MaxRounds = DefaultMaxRounds
	}
	if options.MaxArtifacts <= 0 {
		options.MaxArtifacts = DefaultMaxArtifactsPerPull
	}
	if options.MaxArtifactBytes <= 0 {
		options.MaxArtifactBytes = DefaultMaxArtifactBytesPerPull
	}

	var err error
	res := Result{}

	remoteIDs, err := remoteHave(ctx, remote)
	if err != nil {
		return res, err
	}
	res.RemoteIDs = len(remoteIDs)

	localIDs, err := local.HaveIDs(ctx)
	if err != nil {
		return res, err
	}
	have := newIDSet(localIDs)

	missing, err := local.MissingIDs(ctx, remoteIDs)
	if err != nil {
		return res, err
	}
	missing = dedupIDs(missing)
	res.MissingRequested = len(missing)

	// want is the working set of ids this node still has to fetch. Missing
	// parents discovered during ingest are added to it and chased.
	want := make([]string, 0, len(missing))
	requested := newIDSet(missing)
	want = append(want, missing...)

	fetched := make(map[string]protocol.Event, len(missing))
	// refused holds ids this peer already served in a form this node rejected.
	// Keeping them out of the pending set is what stops a hostile peer from
	// making a sync re-request the same bad event in every round.
	refused := newIDSet(nil)
	var touchedParents []string

	for round := 0; round < options.MaxRounds; round++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		// An id stays pending only while this node neither holds it (ingested or
		// rejected in an earlier round) nor still has it buffered for ingest, so a
		// sync never re-requests an event it already took.
		pending := subtractSets(want, fetchedSet(fetched), have, refused)
		if len(pending) == 0 {
			break
		}
		res.Rounds++

		for _, page := range pageIDs(pending, options.PageSize) {
			events, err := remoteGet(ctx, remote, page)
			if err != nil {
				return res, err
			}
			served := make(map[string]struct{}, len(page))
			for i := range events {
				ev := events[i]
				e := &ev
				if e.EventID == "" {
					id, err := protocol.EventID(e)
					if err != nil {
						if _, dup := refused[""]; !dup {
							refused[""] = struct{}{}
							res.Rejected = append(res.Rejected, Rejection{Reason: err})
						}
						continue
					}
					e.EventID = id
				}
				served[e.EventID] = struct{}{}

				if verr := protocol.Verify(e); verr != nil {
					// One rejection per id: a peer may offer several bodies for
					// the same address, and only the valid one can be indexed.
					if _, dup := refused[e.EventID]; !dup {
						refused[e.EventID] = struct{}{}
						res.Rejected = append(res.Rejected, Rejection{ID: e.EventID, Reason: verr})
					}
					continue
				}
				res.Pulled++
				fetched[e.EventID] = *e

				// Parents the peer did not advertise are chased explicitly.
				parents := dedupIDs(e.Parents)
				touchedParents = append(touchedParents, parents...)
				for _, p := range parents {
					if _, ok := have[p]; ok {
						continue
					}
					if _, ok := fetched[p]; ok {
						continue
					}
					if _, seen := requested[p]; !seen {
						requested[p] = struct{}{}
						want = append(want, p)
					}
				}
			}
			for _, id := range page {
				if _, ok := served[id]; !ok {
					res.NotServed = append(res.NotServed, id)
				}
			}
		}

		// Ingest what is ready (all parents present), leave the rest for the
		// next round so a parent arriving later restores the DAG order.
		ingested, err := ingestOrdered(ctx, local, fetched, have, &res, false)
		if err != nil {
			return res, err
		}
		if ingested == 0 && len(subtractSets(want, fetchedSet(fetched), have, refused)) == 0 {
			break
		}
	}

	// Anything still un-ingested has parents no peer can serve. Ingest it
	// anyway and report the gap instead of dropping the event.
	if _, err := ingestOrdered(ctx, local, fetched, have, &res, true); err != nil {
		return res, err
	}
	res.MissingParents, err = missingParents(ctx, local, touchedParents)
	if err != nil {
		return res, err
	}

	if !options.NoArtifacts {
		pulled, _, err := syncArtifacts(ctx, local, remote, &res, options)
		if err != nil {
			return res, err
		}
		res.ArtifactsPulled += pulled
	}

	sortRejections(&res)
	return res, res.Error()
}

// ingestOrdered ingests every fetched event whose parents are all present
// locally, repeatedly, so parents always land before children. With force set,
// the remaining events are ingested even with unobtainable parents, which is how
// a sync converges instead of dropping an orphaned child.
func ingestOrdered(ctx context.Context, local Local, fetched map[string]protocol.Event, have map[string]struct{}, res *Result, force bool) (int, error) {
	count := 0
	for {
		progressed := false
		for _, id := range sortedKeys(fetched) {
			e := fetched[id]
			parentsReady := true
			for _, p := range e.Parents {
				if _, ok := have[p]; !ok {
					parentsReady = false
					break
				}
			}
			if !parentsReady && !force {
				continue
			}
			ev := e
			inserted, err := local.Ingest(ctx, &ev)
			if err != nil {
				if isDuplicate(err) {
					res.Duplicates++
					have[id] = struct{}{}
					delete(fetched, id)
					progressed = true
					continue
				}
				res.Rejected = append(res.Rejected, Rejection{ID: id, Reason: err})
				have[id] = struct{}{}
				delete(fetched, id)
				progressed = true
				continue
			}
			have[id] = struct{}{}
			delete(fetched, id)
			if inserted {
				res.Ingested++
			} else {
				res.Duplicates++
			}
			count++
			progressed = true
		}
		if !progressed {
			return count, nil
		}
	}
}

// missingParents reports which of the given parent ids this node still cannot
// find locally.
func missingParents(ctx context.Context, local Local, parents []string) ([]string, error) {
	if len(parents) == 0 {
		return nil, nil
	}
	return local.MissingIDs(ctx, dedupIDs(parents))
}

// syncArtifacts pulls the artifacts this node's index references but cannot read
// from its own CAS, verifies their hash, and stores them. The second result is
// false when either side lacks artifact support.
func syncArtifacts(ctx context.Context, local Local, remote Peer, res *Result, options Options) (int, bool, error) {
	localArt, ok := local.(ArtifactLocal)
	if !ok {
		return 0, false, nil
	}
	artPeer, ok := remote.(ArtifactPeer)
	if !ok {
		return 0, false, nil
	}

	var needed []string
	var err error
	if nd, ok := local.(ArtifactNeeder); ok {
		needed, err = nd.NeededArtifacts(ctx)
	} else {
		needed, err = localArt.VerifyArtifacts(ctx)
	}
	if err != nil {
		// An index without a CAS cannot store artifact bytes; that is not a
		// sync failure, it just means artifacts stay with the peer.
		if errors.Is(err, store.ErrNoCAS) {
			return 0, false, nil
		}
		return 0, true, err
	}
	if len(needed) == 0 {
		return 0, true, nil
	}
	neededSet := newIDSet(needed)

	remoteArt := artPeer.HaveArtifacts()
	res.ArtifactsNotNeeded = len(needed) - countIn(needed, remoteArt)

	pulled := 0
	var pulledBytes int64
	for _, hash := range remoteArt {
		if _, ok := neededSet[hash]; !ok {
			continue
		}
		if pulled >= options.MaxArtifacts || pulledBytes >= options.MaxArtifactBytes {
			res.ArtifactsDeferred++
			continue
		}
		data, err := artPeer.GetArtifact(hash)
		if err != nil {
			res.ArtifactsRejected = append(res.ArtifactsRejected, Rejection{ID: hash, Reason: err})
			continue
		}
		if err := localArt.StoreArtifact(ctx, hash, data); err != nil {
			res.ArtifactsRejected = append(res.ArtifactsRejected, Rejection{ID: hash, Reason: err})
			continue
		}
		delete(neededSet, hash)
		pulled++
		pulledBytes += int64(len(data))
	}
	for hash := range neededSet {
		res.ArtifactsMissing = append(res.ArtifactsMissing, hash)
	}
	return pulled, true, nil
}

// StorePeer adapts a local node's index into a Peer another node can sync from.
// It is how in-process tests and, later, a real transport present the same
// view of a node.
type StorePeer struct {
	ix  *store.Index
	err error
}

// NewStorePeer returns a Peer view of the node's event index.
func NewStorePeer(ix *store.Index) *StorePeer { return &StorePeer{ix: ix} }

// Have advertises the indexed event ids. If the index failed, the ids are empty
// and the failure is available from Err.
func (p *StorePeer) Have() []string {
	ids, err := p.ix.HaveIDs(context.Background())
	if err != nil {
		p.err = err
	}
	return ids
}

// Get returns the requested events, omitting ids this node does not hold.
func (p *StorePeer) Get(ids []string) []protocol.Event {
	events, err := p.GetContext(context.Background(), ids)
	if err != nil {
		p.err = err
	}
	return events
}

// HaveContext implements StrictPeer.
func (p *StorePeer) HaveContext(ctx context.Context) ([]string, error) {
	return p.ix.HaveIDs(ctx)
}

// GetContext implements StrictPeer.
func (p *StorePeer) GetContext(ctx context.Context, ids []string) ([]protocol.Event, error) {
	events, err := p.ix.Events(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.Event, 0, len(events))
	for _, e := range events {
		out = append(out, *e)
	}
	return out, nil
}

// HaveArtifacts implements ArtifactPeer.
func (p *StorePeer) HaveArtifacts() []string {
	hashes, err := p.ix.HaveArtifacts(context.Background())
	if err != nil {
		p.err = err
	}
	return hashes
}

// GetArtifact implements ArtifactPeer. The bytes are re-hashed by the CAS on
// read, so a tampered local artifact is reported instead of served.
func (p *StorePeer) GetArtifact(hash string) ([]byte, error) {
	data, err := p.ix.ArtifactBytes(context.Background(), hash)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Err returns the failure recorded by the lossy Peer methods, if any.
func (p *StorePeer) Err() error { return p.err }

// remoteHave asks the peer which ids it serves.
func remoteHave(ctx context.Context, remote Peer) ([]string, error) {
	if strict, ok := remote.(StrictPeer); ok {
		return strict.HaveContext(ctx)
	}
	return remote.Have(), nil
}

func remoteGet(ctx context.Context, remote Peer, ids []string) ([]protocol.Event, error) {
	if strict, ok := remote.(StrictPeer); ok {
		return strict.GetContext(ctx, ids)
	}
	return remote.Get(ids), nil
}

func isDuplicate(err error) bool {
	return errors.Is(err, protocol.ErrReplayedEvent)
}

func newIDSet(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func keysOf(m map[string]protocol.Event) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func fetchedSet(m map[string]protocol.Event) map[string]struct{} {
	out := make(map[string]struct{}, len(m))
	for k := range m {
		out[k] = struct{}{}
	}
	return out
}

// subtractSets returns the ids of a that are in none of the sets, by lookup.
func subtractSets(a []string, sets ...map[string]struct{}) []string {
	out := make([]string, 0, len(a))
next:
	for _, id := range a {
		for _, s := range sets {
			if _, ok := s[id]; ok {
				continue next
			}
		}
		out = append(out, id)
	}
	return out
}

func sortedKeys(m map[string]protocol.Event) []string {
	out := keysOf(m)
	sort.Strings(out)
	return out
}

func subtract(a, b []string) []string {
	bSet := newIDSet(b)
	out := make([]string, 0, len(a))
	for _, id := range a {
		if _, ok := bSet[id]; !ok {
			out = append(out, id)
		}
	}
	return out
}

func dedupIDs(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, id := range in {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func countIn(a, b []string) int {
	bSet := newIDSet(b)
	n := 0
	for _, id := range a {
		if _, ok := bSet[id]; ok {
			n++
		}
	}
	return n
}

func pageIDs(ids []string, size int) [][]string {
	ordered := make([]string, len(ids))
	copy(ordered, ids)
	sort.Strings(ordered)
	out := make([][]string, 0, (len(ordered)+size-1)/size)
	for i := 0; i < len(ordered); i += size {
		end := i + size
		if end > len(ordered) {
			end = len(ordered)
		}
		out = append(out, ordered[i:end])
	}
	return out
}

func sortRejections(res *Result) {
	sort.Slice(res.Rejected, func(i, j int) bool { return res.Rejected[i].ID < res.Rejected[j].ID })
	sort.Slice(res.ArtifactsRejected, func(i, j int) bool { return res.ArtifactsRejected[i].ID < res.ArtifactsRejected[j].ID })
	sort.Strings(res.NotServed)
	sort.Strings(res.MissingParents)
	sort.Strings(res.ArtifactsMissing)
	res.NotServed = dedupIDs(res.NotServed)
	res.MissingParents = dedupIDs(res.MissingParents)
	res.ArtifactsMissing = dedupIDs(res.ArtifactsMissing)
}
