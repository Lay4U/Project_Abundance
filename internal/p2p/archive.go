// SPDX-License-Identifier: Apache-2.0

package p2p

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"sync"

	"github.com/project-abundance/abundance/internal/store"
)

// ErrArchiveFull reports an artifact the archive refused because storing it
// would take the local store past its budget.
var ErrArchiveFull = errors.New("p2p: archive storage budget is full")

// archiveLocal is the sync side of an archive node. It behaves as the index
// (events and artifacts are pulled and verified exactly as before) but refuses
// new artifact bytes past a byte budget. Stored artifacts are never removed:
// the CAS has no eviction, so every artifact the archive stored stays pinned.
type archiveLocal struct {
	*store.Index
	mu   sync.Mutex
	max  int64
	used int64
}

// newArchiveLocal wraps an index with a budget. The bytes already in the CAS
// count against the budget from the start.
func newArchiveLocal(ix *store.Index, maxBytes int64) (*archiveLocal, error) {
	used, err := dirBytes(ix.CAS().Root())
	if err != nil {
		return nil, fmt.Errorf("p2p: measuring archive store: %w", err)
	}
	return &archiveLocal{Index: ix, max: maxBytes, used: used}, nil
}

// StoreArtifact stores verified artifact bytes unless that would exceed the
// budget. An artifact already present is not counted twice.
func (a *archiveLocal) StoreArtifact(ctx context.Context, hash string, data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.Index.CAS().Has(hash) {
		return a.Index.StoreArtifact(ctx, hash, data)
	}
	if a.used+int64(len(data)) > a.max {
		return fmt.Errorf("%w: artifact %s needs %d bytes, %d of %d used", ErrArchiveFull, hash, len(data), a.used, a.max)
	}
	if err := a.Index.StoreArtifact(ctx, hash, data); err != nil {
		return err
	}
	a.used += int64(len(data))
	return nil
}

// dirBytes sums the regular files under root.
func dirBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// ReplicaReport says how many copies of this node's artifacts are reachable.
// A remote holder is a connected peer whose artifact list names the hash. The
// local copy is reported separately, because it disappears with this node.
type ReplicaReport struct {
	// Peers is how many connected peers answered the artifact query.
	Peers int
	// Artifacts is how many artifacts the index references.
	Artifacts int
	// LocalCopies is how many of those this node holds bytes for.
	LocalCopies int
	// Holders maps each artifact hash to its reachable remote holders.
	Holders map[string]int
	// Unavailable lists artifacts with no reachable remote holder. A non-empty
	// list is the "availability insufficient" state of DEVELOPMENT.md §15 A07.
	Unavailable []string
}

// Sufficient reports whether every referenced artifact has at least one
// reachable remote holder.
func (r ReplicaReport) Sufficient() bool { return len(r.Unavailable) == 0 }

// ReplicaStatus asks every connected peer which artifacts it holds and reports
// the count per artifact. A peer that fails to answer counts as holding nothing.
func (n *Node) ReplicaStatus(ctx context.Context) (ReplicaReport, error) {
	hashes, err := n.index.HaveArtifacts(ctx)
	if err != nil {
		return ReplicaReport{}, fmt.Errorf("p2p: listing artifacts: %w", err)
	}
	rep := ReplicaReport{Artifacts: len(hashes), Holders: map[string]int{}}
	referenced := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		referenced[h] = struct{}{}
		if n.index.CAS().Has(h) {
			rep.LocalCopies++
		}
	}
	for _, id := range n.ConnectedPeers() {
		r, err := n.Remote(id)
		if err != nil {
			continue
		}
		have, err := r.HaveArtifactsContext(ctx)
		if err != nil {
			continue
		}
		rep.Peers++
		for _, h := range have {
			if _, ok := referenced[h]; ok {
				rep.Holders[h]++
			}
		}
	}
	for _, h := range hashes {
		if rep.Holders[h] == 0 {
			rep.Unavailable = append(rep.Unavailable, h)
		}
	}
	sort.Strings(rep.Unavailable)
	return rep, nil
}

// MinHolders is the smallest number of reachable remote holders across the
// referenced artifacts: the figure that says how far the least-replicated
// artifact is from being lost. It is zero when there are no artifacts.
func (r ReplicaReport) MinHolders() int {
	min := -1
	for _, c := range r.Holders {
		if min < 0 || c < min {
			min = c
		}
	}
	if min < 0 {
		return 0
	}
	return min
}
