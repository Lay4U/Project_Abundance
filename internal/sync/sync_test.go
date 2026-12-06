// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// node is one participant: its own Ed25519 identity, its own SQLite event index
// and its own content-addressed artifact store. Nothing is shared between nodes
// except what a sync moves between them, which is what makes these tests the
// "three in-process peers, no central server" acceptance slice of TASK_P0-b.
type node struct {
	name string
	dir  string
	ix   *store.Index
	cas  *store.CAS
	priv ed25519.PrivateKey
	key  string
}

// newNode starts a peer. TEST ONLY: each peer key is a fixed seed byte.
func newNode(t *testing.T, name string, seed byte) *node {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatalf("%s: NewCAS: %v", name, err)
	}
	ix, err := store.OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("%s: OpenIndex: %v", name, err)
	}
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = seed
	}
	priv := ed25519.NewKeyFromSeed(raw)
	n := &node{
		name: name,
		dir:  dir,
		ix:   ix,
		cas:  cas,
		priv: priv,
		key:  hex.EncodeToString(priv.Public().(ed25519.PublicKey)),
	}
	t.Cleanup(func() { _ = ix.Close() })
	return n
}

// peer returns the view of this node that another node syncs from.
func (n *node) peer() *StorePeer { return NewStorePeer(n.ix) }

// sign signs e with this node's key and fills in its author key.
func (n *node) sign(t *testing.T, e *protocol.Event) *protocol.Event {
	t.Helper()
	signed, err := protocol.Sign(e, n.priv)
	if err != nil {
		t.Fatalf("%s: Sign: %v", n.name, err)
	}
	return signed
}

// put stores artifact bytes and returns the address.
func (n *node) put(t *testing.T, data []byte) string {
	t.Helper()
	hash, err := n.ix.PutArtifact(context.Background(), data)
	if err != nil {
		t.Fatalf("%s: PutArtifact: %v", n.name, err)
	}
	return hash
}

// ids returns this node's event id set.
func (n *node) ids(t *testing.T) []string {
	t.Helper()
	ids, err := n.ix.HaveIDs(context.Background())
	if err != nil {
		t.Fatalf("%s: HaveIDs: %v", n.name, err)
	}
	return ids
}

// shutdown stops the node for good: the database handle is closed and its files
// are removed, which is how A01 "the creator node is gone" is modelled.
func (n *node) shutdown(t *testing.T) {
	t.Helper()
	if err := n.ix.Close(); err != nil {
		t.Fatalf("%s: Close: %v", n.name, err)
	}
	if err := os.RemoveAll(n.dir); err != nil {
		t.Fatalf("%s: removing the node directory: %v", n.name, err)
	}
}

func event(kind, campaignID, taskID string, parents []string, at int64, payload map[string]any) *protocol.Event {
	return &protocol.Event{
		Kind:       kind,
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: campaignID,
		TaskID:     taskID,
		Parents:    parents,
		CreatedAt:  ts(at),
		Payload:    payload,
	}
}

// ts renders a Unix second as the protocol's UTC RFC 3339 created_at.
func ts(unix int64) string { return protocol.Timestamp(time.Unix(unix, 0).UTC()) }

func hashOf(s string) string { return store.Hash([]byte(s)) }

// refOf spells a campaign/task/event id the way DEVELOPMENT.md §5.2 does: a
// content address with its algorithm prefix.
func refOf(s string) string { return protocol.Ref(hashOf(s)) }

// idOf returns the address a body actually hashes to, as opposed to the address
// its EventID field claims. A tampered body has the first without the second.
func idOf(t *testing.T, e *protocol.Event) string {
	t.Helper()
	id, err := protocol.EventID(e)
	if err != nil {
		t.Fatalf("EventID: %v", err)
	}
	return id
}

func syncPair(t *testing.T, from, to *node) Result {
	t.Helper()
	res, err := SyncFrom(context.Background(), to.ix, from.peer())
	if err != nil {
		t.Fatalf("sync %s -> %s: %v (rejected: %v)", from.name, to.name, err, formatRejections(res))
	}
	return res
}

func formatRejections(res Result) string {
	out := make([]string, 0, len(res.Rejected))
	for _, r := range res.Rejected {
		out = append(out, r.ID+": "+r.Reason.Error())
	}
	return strings.Join(out, "; ")
}

func idSet(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func diffIDs(a, b []string) (onlyA, onlyB []string) {
	as, bs := idSet(a), idSet(b)
	for _, id := range a {
		if _, ok := bs[id]; !ok {
			onlyA = append(onlyA, id)
		}
	}
	for _, id := range b {
		if _, ok := as[id]; !ok {
			onlyB = append(onlyB, id)
		}
	}
	return
}

func sameIDs(a, b []string) bool {
	onlyA, onlyB := diffIDs(a, b)
	return len(onlyA) == 0 && len(onlyB) == 0
}

func mustIntact(t *testing.T, n *node) {
	t.Helper()
	bad, err := n.ix.VerifyArtifacts(context.Background())
	if err != nil {
		t.Fatalf("%s: VerifyArtifacts: %v", n.name, err)
	}
	if len(bad) != 0 {
		t.Fatalf("%s: %d artifact(s) referenced but unreadable: %v", n.name, len(bad), bad)
	}
}

// TestThreePeersConvergeAfterPairwiseSync is the A01/A02 slice of TASK_P0-b:
// A creates the campaign and a task, B claims the task and submits a result,
// C reports the independent verification. After pairwise sync all three hold
// the same event ids. Then A is stopped for good and B and C keep syncing and
// adding a new campaign on their own.
func TestThreePeersConvergeAfterPairwiseSync(t *testing.T) {
	a := newNode(t, "peer-A", 0x21)
	b := newNode(t, "peer-B", 0x22)
	c := newNode(t, "peer-C", 0x23)
	ctx := context.Background()

	campaignID := refOf("campaign-public-benchmark-p0b")

	// Peer A: the campaign manifest and one task of the DAG.
	root := a.sign(t, event("campaign.create", campaignID, "", nil, 1700000300, map[string]any{
		"title":                  "public small benchmark reproduction",
		"schema_version":         1,
		"license":                "CC-BY-4.0",
		"input_sha256":           a.put(t, []byte("public dataset bytes\n")),
		"verifier_policy_sha256": a.put(t, []byte("metric=exact_match;tolerance=0.01\n")),
	}))
	task := a.sign(t, event("task.create", campaignID, refOf("task-repro-1"), []string{root.EventID}, 1700000301, map[string]any{
		"step":        "reproduce the published score",
		"code_sha256": a.put(t, []byte("print('reproduction harness')\n")),
	}))
	for _, e := range []*protocol.Event{root, task} {
		if _, err := a.ix.Ingest(ctx, e); err != nil {
			t.Fatalf("peer A ingest: %v", err)
		}
	}

	// Peer B: claims the task and submits a result with an artifact.
	claim := b.sign(t, event("task.claim", campaignID, refOf("task-repro-1"), []string{task.EventID}, 1700000302, map[string]any{
		"worker_key": b.key,
		"status":     "claimed",
	}))
	resultHash := b.put(t, []byte("run,metric\n1,exact_match=1.000\n"))
	submit := b.sign(t, event("result.submitted", campaignID, refOf("task-repro-1"), []string{claim.EventID}, 1700000303, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": resultHash,
		"runtime_seconds": 41,
	}))
	for _, e := range []*protocol.Event{claim, submit} {
		if _, err := b.ix.Ingest(ctx, e); err != nil {
			t.Fatalf("peer B ingest: %v", err)
		}
	}

	// Peer C: an independent verification of the same task.
	reportHash := c.put(t, []byte("independent reproduction matched\n"))
	report := c.sign(t, event("verify.report", campaignID, refOf("task-repro-1"), []string{submit.EventID}, 1700000304, map[string]any{
		"verdict":                       "reproduced",
		"artifact_sha256":               reportHash,
		"min_independent_reproductions": 2,
	}))
	if _, err := c.ix.Ingest(ctx, report); err != nil {
		t.Fatalf("peer C ingest: %v", err)
	}

	// Pairwise anti-entropy in every direction.
	pairs := [][2]*node{{a, b}, {a, c}, {b, c}, {b, a}, {c, a}, {c, b}}
	for _, p := range pairs {
		syncPair(t, p[0], p[1])
	}

	want := []string{root.EventID, task.EventID, claim.EventID, submit.EventID, report.EventID}
	for _, n := range []*node{a, b, c} {
		got := n.ids(t)
		if !sameIDs(got, want) {
			onlyGot, onlyWant := diffIDs(got, want)
			t.Fatalf("%s holds %d events, want %d; extra=%v missing=%v", n.name, len(got), len(want), onlyGot, onlyWant)
		}
		if _, err := n.ix.Event(ctx, report.EventID); err != nil {
			t.Fatalf("%s: Event(verify.report): %v", n.name, err)
		}
		mustIntact(t, n)
	}

	// The result and the report artifacts must have travelled with the events
	// that reference them, on every node.
	for _, n := range []*node{a, b, c} {
		for _, hash := range []string{resultHash, reportHash} {
			data, err := n.ix.ArtifactBytes(ctx, hash)
			if err != nil {
				t.Fatalf("%s: ArtifactBytes(%s): %v", n.name, hash[:12], err)
			}
			if store.Hash(data) != hash {
				t.Fatalf("%s: artifact %s does not hash to its address", n.name, hash[:12])
			}
		}
		scoped, err := n.ix.ArtifactsForCampaign(ctx, campaignID)
		if err != nil {
			t.Fatal(err)
		}
		if len(scoped) != 5 {
			t.Fatalf("%s: campaign references %d artifacts, want 5", n.name, len(scoped))
		}
	}

	// Re-syncing must not add anything: replayed events are counted, not stored.
	res := syncPair(t, b, c)
	if res.Ingested != 0 {
		t.Fatalf("re-sync B -> C ingested %d events, want 0", res.Ingested)
	}
	if res.MissingRequested != 0 {
		t.Fatalf("re-sync B -> C requested %d ids, want 0", res.MissingRequested)
	}

	// A01: the creator node A is stopped for good. B and C keep working.
	a.shutdown(t)

	newCampaign := b.sign(t, event("campaign.create", refOf("campaign-after-A-is-gone"), "", nil, 1700000310, map[string]any{
		"title": "second campaign created without the founder node",
	}))
	if _, err := b.ix.Ingest(ctx, newCampaign); err != nil {
		t.Fatalf("peer B ingest after A is gone: %v", err)
	}
	syncPair(t, b, c)
	syncPair(t, c, b)

	for _, n := range []*node{b, c} {
		got := n.ids(t)
		if !sameIDs(got, append(want, newCampaign.EventID)) {
			t.Fatalf("%s holds %d events after A is gone, want %d", n.name, len(got), len(want)+1)
		}
		mustIntact(t, n)
	}
	if _, err := b.ix.Event(ctx, newCampaign.EventID); err != nil {
		t.Fatalf("Event(new campaign): %v", err)
	}
	// A's own files are gone, and no node needed them.
	if _, err := os.Stat(a.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("peer A directory still present: %v", err)
	}
}

// TestPartitionConvergesWithoutLoss is acceptance test A04: two peers claim the
// same task while disconnected, both submit, and after the partition heals both
// results are kept. Neither claim nor result is silently preferred.
func TestPartitionConvergesWithoutLoss(t *testing.T) {
	a := newNode(t, "peer-A", 0x31)
	b := newNode(t, "peer-B", 0x32)
	c := newNode(t, "peer-C", 0x33)
	ctx := context.Background()

	campaignID := refOf("campaign-partition-p0b")
	root := a.sign(t, event("campaign.create", campaignID, "", nil, 1700000400, map[string]any{"title": "partition test"}))
	task := a.sign(t, event("task.create", campaignID, refOf("task-contended"), []string{root.EventID}, 1700000401, map[string]any{"step": "same task, two workers"}))
	for _, e := range []*protocol.Event{root, task} {
		if _, err := a.ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	syncPair(t, a, b)
	syncPair(t, a, c)

	// The partition: B and C add events with no connectivity at all.
	claimB := b.sign(t, event("task.claim", campaignID, refOf("task-contended"), []string{task.EventID}, 1700000402, map[string]any{"worker_key": b.key}))
	submitB := b.sign(t, event("result.submitted", campaignID, refOf("task-contended"), []string{claimB.EventID}, 1700000403, map[string]any{
		"status": "succeeded", "artifact_sha256": b.put(t, []byte("B result\n")),
	}))
	claimC := c.sign(t, event("task.claim", campaignID, refOf("task-contended"), []string{task.EventID}, 1700000404, map[string]any{"worker_key": c.key}))
	submitC := c.sign(t, event("result.submitted", campaignID, refOf("task-contended"), []string{claimC.EventID}, 1700000405, map[string]any{
		"status": "failed", "artifact_sha256": c.put(t, []byte("C result\n")),
	}))
	for _, e := range []*protocol.Event{claimB, submitB} {
		if _, err := b.ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []*protocol.Event{claimC, submitC} {
		if _, err := c.ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	// Both sides see only their own branch so far.
	if n, err := b.ix.CountCampaign(ctx, campaignID); err != nil || n != 4 {
		t.Fatalf("peer B holds %d campaign events before the merge, want 4 (err %v)", n, err)
	}
	if n, err := c.ix.CountCampaign(ctx, campaignID); err != nil || n != 4 {
		t.Fatalf("peer C holds %d campaign events before the merge, want 4 (err %v)", n, err)
	}

	// Heal the partition in both directions.
	syncPair(t, b, c)
	syncPair(t, c, b)

	want := []string{root.EventID, task.EventID, claimB.EventID, submitB.EventID, claimC.EventID, submitC.EventID}
	for _, n := range []*node{b, c} {
		got := n.ids(t)
		onlyGot, onlyWant := diffIDs(got, want)
		if !sameIDs(got, want) {
			t.Fatalf("%s converged to %d events, want 6; extra=%v missing=%v", n.name, len(got), onlyGot, onlyWant)
		}
		count, err := n.ix.CountCampaign(ctx, campaignID)
		if err != nil || count != 6 {
			t.Fatalf("%s: CountCampaign = %d (err %v), want 6", n.name, count, err)
		}
		mustIntact(t, n)
	}

	// Both competing claims survive, and both results stay linked to their claim.
	for _, n := range []*node{b, c} {
		children, err := n.ix.ChildrenOf(ctx, task.EventID)
		if err != nil {
			t.Fatal(err)
		}
		if len(children) != 2 {
			t.Fatalf("%s: task has %d children after the merge, want the two competing claims", n.name, len(children))
		}
		if _, err := n.ix.Event(ctx, submitB.EventID); err != nil {
			t.Fatalf("%s: lost B's result: %v", n.name, err)
		}
		if _, err := n.ix.Event(ctx, submitC.EventID); err != nil {
			t.Fatalf("%s: lost C's result: %v", n.name, err)
		}
	}

	// A third node that was offline the whole time converges from either side.
	gotFromB := syncPair(t, b, a)
	if gotFromB.MissingParents != nil && len(gotFromB.MissingParents) != 0 {
		t.Fatalf("sync B -> A reported missing parents: %v", gotFromB.MissingParents)
	}
	if !sameIDs(a.ids(t), want) {
		onlyGot, onlyWant := diffIDs(a.ids(t), want)
		t.Fatalf("peer A converged to extra=%v missing=%v", onlyGot, onlyWant)
	}
	mustIntact(t, a)
}

// TestSyncRejectsTamperedEventsWithoutStoppingTheRest is acceptance test A05 for
// signatures: a hostile peer mixes valid and tampered events in one batch, the
// tampered ones are refused with a reason, and every valid event still lands.
func TestSyncRejectsTamperedEventsWithoutStoppingTheRest(t *testing.T) {
	local := newNode(t, "local", 0x41)
	author := newNode(t, "author", 0x42)
	ctx := context.Background()

	campaignID := refOf("campaign-tamper-p0b")
	root := author.sign(t, event("campaign.create", campaignID, "", nil, 1700000500, map[string]any{"title": "tamper test"}))
	good := make([]*protocol.Event, 0, 4)
	good = append(good, root)
	prev := root
	for i := 1; i <= 4; i++ {
		e := author.sign(t, event("task.create", campaignID, refOf(fmt.Sprintf("task-%d", i)), []string{prev.EventID}, 1700000500+int64(i), map[string]any{"step": i}))
		good = append(good, e)
		prev = e
	}

	// A payload edit under the untouched id and signature, and a flipped
	// signature: both keep the original address, so the peer serves two bodies for
	// one id, which is what tampering on the wire looks like.
	tampered := *good[1]
	tampered.Payload = map[string]any{"step": 99, "injected": true}
	tamperedID := idOf(t, &tampered)
	fakeSig := *good[2]
	fakeSig.Signature = flippedHex(fakeSig.Signature)

	// A forged event with its own address: a body whose author key is not the key
	// that signed it.
	forged := event("task.create", campaignID, refOf("task-forged"), []string{root.EventID}, 1700000599, map[string]any{
		"step": 77, "claim": "invented",
	})
	signedWithWrongKey, err := protocol.Sign(forged, local.priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	signedWithWrongKey.AuthorKey = author.key
	signedWithWrongKey.EventID = idOf(t, signedWithWrongKey)
	forgedID := signedWithWrongKey.EventID

	peer := &memPeer{}
	for _, e := range good {
		peer.advertise(e)
	}
	peer.advertise(signedWithWrongKey)
	// Advertising the tampered bodies as well leaves the peer serving two
	// candidate bodies for one address: the intact event and the edited one.
	peer.advertise(&tampered)
	peer.advertise(&fakeSig)

	res, err := SyncFrom(ctx, local.ix, peer)
	if err == nil {
		t.Fatal("SyncFrom reported no error although three events were rejected")
	}
	if len(res.Rejected) != 3 {
		t.Fatalf("Rejected = %d events (%s), want 3", len(res.Rejected), formatRejections(res))
	}
	wantReasons := map[string]error{
		good[1].EventID: protocol.ErrEventIDMismatch,
		good[2].EventID: protocol.ErrBadSignature,
		forgedID:        protocol.ErrBadSignature,
	}
	for _, r := range res.Rejected {
		want, ok := wantReasons[r.ID]
		if !ok {
			t.Fatalf("unexpected rejection of %s: %v", r.ID, r.Reason)
		}
		if !errors.Is(r.Reason, want) {
			t.Fatalf("rejection of %s: %v, want %v", r.ID, r.Reason, want)
		}
		delete(wantReasons, r.ID)
	}
	if len(wantReasons) != 0 {
		t.Fatalf("tampered events were not rejected: %v", wantReasons)
	}
	if res.Ingested != len(good) {
		t.Fatalf("Ingested = %d, want all %d valid events", res.Ingested, len(good))
	}
	for _, e := range good {
		if _, err := local.ix.Event(ctx, e.EventID); err != nil {
			t.Fatalf("valid event %s did not survive the hostile batch: %v", e.EventID[:12], err)
		}
	}
	// The tampered bodies are not indexed under any address.
	for _, id := range []string{tamperedID, forgedID} {
		if _, err := local.ix.Event(ctx, id); !errors.Is(err, store.ErrEventNotFound) {
			t.Fatalf("tampered event %s was indexed: %v", id[:12], err)
		}
	}
	if n, err := local.ix.Count(ctx); err != nil || n != len(good) {
		t.Fatalf("Count = %d (err %v), want %d", n, err, len(good))
	}

	// Replaying the same batch is detected as a replay, not stored twice. The
	// peer now behaves like a push transport: it re-offers every body it holds,
	// whether or not it was asked for it.
	peer.pushExtras = true
	res2, err := SyncFrom(ctx, local.ix, peer)
	if err == nil {
		t.Fatal("replaying the batch reported no error, want the same rejections again")
	}
	if len(res2.Rejected) != len(res.Rejected) {
		t.Fatalf("replay rejected %d events (%s), want %d (%s)",
			len(res2.Rejected), formatRejections(res2), len(res.Rejected), formatRejections(res))
	}
	if res2.Ingested != 0 {
		t.Fatalf("replay ingested %d events, want 0", res2.Ingested)
	}
	if res2.Duplicates != len(good) {
		t.Fatalf("replay counted %d duplicates, want %d", res2.Duplicates, len(good))
	}
	if n, err := local.ix.Count(ctx); err != nil || n != len(good) {
		t.Fatalf("Count after replay = %d (err %v), want %d", n, err, len(good))
	}

	// The durable replay detector reports the same thing the protocol one does.
	if err := local.ix.NewSeen().Observe(ctx, good[0]); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("durable Seen.Observe = %v, want ErrReplayedEvent", err)
	}
}

// TestTamperedAndWrongArtifactBytesAreRejected is acceptance test A05 for
// artifacts: bytes that no longer match their address, and bytes offered for an
// address they do not hash to, are both refused without losing the events.
func TestTamperedAndWrongArtifactBytesAreRejected(t *testing.T) {
	ctx := context.Background()
	campaignID := refOf("campaign-artifact-tamper-p0b")

	// Remote peer holds an event that references one artifact.
	remote := newNode(t, "remote", 0x51)
	root := remote.sign(t, event("campaign.create", campaignID, "", nil, 1700000600, map[string]any{"title": "artifact tamper"}))
	hash := remote.put(t, []byte("measurement payload\n"))
	submit := remote.sign(t, event("result.submitted", campaignID, refOf("task-artifact"), []string{root.EventID}, 1700000601, map[string]any{
		"status": "succeeded", "artifact_sha256": hash,
	}))
	for _, e := range []*protocol.Event{root, submit} {
		if _, err := remote.ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	local := newNode(t, "local", 0x52)

	// Tamper with the remote's artifact bytes on disk.
	path, err := remote.cas.Path(hash)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte(" injected")...), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := SyncFrom(ctx, local.ix, remote.peer())
	if err == nil {
		t.Fatal("SyncFrom with a tampered artifact reported no error, want the refusal reported")
	}
	if len(res.Rejected) != 0 {
		t.Fatalf("a tampered artifact must not reject the events: %s", formatRejections(res))
	}
	if res.Ingested != 2 {
		t.Fatalf("Ingested = %d, want 2 events", res.Ingested)
	}
	if res.ArtifactsPulled != 0 {
		t.Fatalf("ArtifactsPulled = %d, want 0", res.ArtifactsPulled)
	}
	if len(res.ArtifactsRejected) != 1 || res.ArtifactsRejected[0].ID != hash {
		t.Fatalf("ArtifactsRejected = %v, want the tampered artifact %s", res.ArtifactsRejected, hash[:12])
	}
	if !errors.Is(res.ArtifactsRejected[0].Reason, store.ErrTampered) {
		t.Fatalf("artifact rejection reason = %v, want ErrTampered", res.ArtifactsRejected[0].Reason)
	}
	if len(res.ArtifactsMissing) != 1 || res.ArtifactsMissing[0] != hash {
		t.Fatalf("ArtifactsMissing = %v, want the artifact no peer could serve", res.ArtifactsMissing)
	}

	// The events are still usable, and the missing artifact stays visible.
	if n, err := local.ix.Count(ctx); err != nil || n != 2 {
		t.Fatalf("Count = %d (err %v), want 2", n, err)
	}
	bad, err := local.ix.VerifyArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || bad[0] != hash {
		t.Fatalf("local VerifyArtifacts = %v, want the tampered address reported", bad)
	}

	// A peer that offers bytes hashing to a different address is refused too.
	wrong := &memPeer{artifacts: map[string][]byte{hash: []byte("different bytes entirely")}}
	for _, e := range []*protocol.Event{root, submit} {
		wrong.advertise(e)
	}
	fresh := newNode(t, "fresh", 0x53)
	res, err = SyncFrom(ctx, fresh.ix, wrong)
	if err == nil {
		t.Fatal("SyncFrom with wrong artifact bytes reported no error, want the refusal reported")
	}
	if len(res.Rejected) != 0 {
		t.Fatalf("bytes that hash elsewhere must not reject the events: %s", formatRejections(res))
	}
	if len(res.ArtifactsRejected) != 1 || !errors.Is(res.ArtifactsRejected[0].Reason, store.ErrArtifactHashMismatch) {
		t.Fatalf("ArtifactsRejected = %v, want ErrArtifactHashMismatch", formatRejections(res))
	}
	if _, err := fresh.cas.Get(hash); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bytes that hash elsewhere were stored: %v", err)
	}

	// Once the remote artifact is repaired, the next sync pulls it.
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = SyncFrom(ctx, local.ix, remote.peer())
	if err != nil {
		t.Fatalf("SyncFrom after the repair: %v", err)
	}
	if res.ArtifactsPulled != 1 {
		t.Fatalf("ArtifactsPulled = %d, want 1", res.ArtifactsPulled)
	}
	mustIntact(t, local)
}

// TestParentsAreFetchedBeforeChildrenAndMissingParentsAreReported: the sync
// chases parents it was not told about, and an unreachable parent is reported
// instead of making the child event disappear.
func TestParentsAreFetchedBeforeChildrenAndMissingParentsAreReported(t *testing.T) {
	ctx := context.Background()
	author := newNode(t, "author", 0x61)
	campaignID := refOf("campaign-parents-p0b")

	root := author.sign(t, event("campaign.create", campaignID, "", nil, 1700000700, map[string]any{"title": "parent chase"}))
	middle := author.sign(t, event("task.create", campaignID, refOf("task-parent"), []string{root.EventID}, 1700000701, map[string]any{"step": 1}))
	child := author.sign(t, event("result.submitted", campaignID, refOf("task-parent"), []string{middle.EventID}, 1700000702, map[string]any{"status": "succeeded"}))
	// A second child whose parent nobody can serve.
	orphan := author.sign(t, event("verify.report", campaignID, refOf("task-parent"),
		[]string{refOf("parent-nobody-has")}, 1700000703, map[string]any{"verdict": "unverified"}))

	// The peer advertises the child and the orphan only. It can serve the two
	// ancestors, but never says it has them, so the sync has to chase them by
	// following the parent references it is given.
	peer := &memPeer{}
	peer.advertise(child)
	peer.advertise(orphan)
	peer.serveIfAsked(middle)
	peer.serveIfAsked(root)

	// The author node itself indexes all four events, which is what the
	// StorePeer view at the end of the test serves from.
	for _, e := range []*protocol.Event{root, middle, child, orphan} {
		if _, err := author.ix.Ingest(ctx, e); err != nil {
			t.Fatalf("author ingest %s: %v", e.Kind, err)
		}
	}

	local := newNode(t, "local", 0x62)
	res, err := SyncFrom(ctx, local.ix, peer)
	if err != nil {
		t.Fatalf("SyncFrom: %v (rejected: %s)", err, formatRejections(res))
	}
	if res.Ingested != 4 {
		t.Fatalf("Ingested = %d, want 4", res.Ingested)
	}
	parents, err := local.ix.ParentsOf(ctx, child.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) != 1 || parents[0] != middle.EventID {
		t.Fatalf("ParentsOf(child) = %v, want the fetched parent", parents)
	}
	if _, err := local.ix.Event(ctx, root.EventID); err != nil {
		t.Fatalf("grandparent was not chased: %v", err)
	}
	if len(res.MissingParents) != 1 || res.MissingParents[0] != refOf("parent-nobody-has") {
		t.Fatalf("MissingParents = %v, want the unobtainable parent", res.MissingParents)
	}
	// The orphaned child is kept, not dropped.
	if _, err := local.ix.Event(ctx, orphan.EventID); err != nil {
		t.Fatalf("orphaned child was lost: %v", err)
	}

	// A node that only syncs from a StorePeer converges the same way, and reports
	// the same single gap instead of hiding it.
	storeLocal := newNode(t, "store-local", 0x63)
	res2, err := SyncFrom(ctx, storeLocal.ix, author.peer())
	if err != nil {
		t.Fatalf("SyncFrom from a StorePeer: %v", err)
	}
	if len(res2.MissingParents) != 1 || res2.MissingParents[0] != refOf("parent-nobody-has") {
		t.Fatalf("StorePeer sync reported MissingParents %v, want the one parent nobody has", res2.MissingParents)
	}
	if !sameIDs(storeLocal.ids(t), []string{root.EventID, middle.EventID, child.EventID, orphan.EventID}) {
		t.Fatalf("StorePeer sync converged to %v", storeLocal.ids(t))
	}

	// A peer that holds the complete ancestry reports no gap at all.
	partial := newNode(t, "partial-author", 0x64)
	for _, e := range []*protocol.Event{root, middle, child} {
		if _, err := partial.ix.Ingest(ctx, e); err != nil {
			t.Fatalf("partial author ingest: %v", err)
		}
	}
	complete := newNode(t, "complete-local", 0x65)
	res3, err := SyncFrom(ctx, complete.ix, partial.peer())
	if err != nil {
		t.Fatalf("SyncFrom with a complete ancestry: %v (rejected: %s)", err, formatRejections(res3))
	}
	if len(res3.MissingParents) != 0 {
		t.Fatalf("MissingParents = %v, want none for a complete ancestry", res3.MissingParents)
	}
	if res3.Ingested != 3 {
		t.Fatalf("Ingested = %d, want 3", res3.Ingested)
	}
	if got, err := complete.ix.MissingParentsOf(ctx, child.EventID); err != nil || len(got) != 0 {
		t.Fatalf("MissingParentsOf(child) = %v (err %v), want none", got, err)
	}
}

// TestSyncUsesPagingAndHonoursOptions exercises the id-list paging and the
// option knobs a real transport will need.
func TestSyncUsesPagingAndHonoursOptions(t *testing.T) {
	ctx := context.Background()
	author := newNode(t, "author", 0x71)
	local := newNode(t, "local", 0x72)
	campaignID := refOf("campaign-paging-p0b")

	root := author.sign(t, event("campaign.create", campaignID, "", nil, 1700000800, map[string]any{"title": "paging"}))
	if _, err := author.ix.Ingest(ctx, root); err != nil {
		t.Fatal(err)
	}
	prev := root
	for i := 0; i < 300; i++ {
		e := author.sign(t, event("task.create", campaignID, refOf(fmt.Sprintf("task-page-%d", i)), []string{prev.EventID}, 1700000801+int64(i), map[string]any{"step": i}))
		if _, err := author.ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
		prev = e
	}

	res, err := SyncFrom(ctx, local.ix, author.peer(), Options{PageSize: 37})
	if err != nil {
		t.Fatalf("SyncFrom: %v (rejected: %s)", err, formatRejections(res))
	}
	if res.RemoteIDs != 301 {
		t.Fatalf("RemoteIDs = %d, want 301", res.RemoteIDs)
	}
	if res.Ingested != 301 {
		t.Fatalf("Ingested = %d, want 301", res.Ingested)
	}
	if res.Rounds < 1 {
		t.Fatalf("Rounds = %d, want at least 1", res.Rounds)
	}
	if n, err := local.ix.Count(ctx); err != nil || n != 301 {
		t.Fatalf("Count = %d (err %v), want 301", n, err)
	}
	if !sameIDs(local.ids(t), author.ids(t)) {
		onlyGot, onlyWant := diffIDs(local.ids(t), author.ids(t))
		t.Fatalf("paged sync diverged: extra=%v missing=%v", onlyGot, onlyWant)
	}

	// NoArtifacts keeps artifact bytes at the peer.
	remote := newNode(t, "remote", 0x73)
	hash := remote.put(t, []byte("artifact bytes\n"))
	remoteEvent := remote.sign(t, event("result.submitted", campaignID, refOf("task-page-0"), []string{root.EventID}, 1700001200, map[string]any{"artifact_sha256": hash}))
	if _, err := remote.ix.Ingest(ctx, remoteEvent); err != nil {
		t.Fatal(err)
	}
	sink := newNode(t, "sink", 0x74)
	res, err = SyncFrom(ctx, sink.ix, remote.peer(), Options{NoArtifacts: true})
	if err != nil {
		t.Fatalf("SyncFrom with NoArtifacts: %v", err)
	}
	if res.ArtifactsPulled != 0 {
		t.Fatalf("ArtifactsPulled = %d with NoArtifacts, want 0", res.ArtifactsPulled)
	}
	bad, err := sink.ix.VerifyArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || bad[0] != hash {
		t.Fatalf("VerifyArtifacts = %v, want the artifact left at the peer", bad)
	}
	res, err = SyncFrom(ctx, sink.ix, remote.peer())
	if err != nil {
		t.Fatalf("SyncFrom without NoArtifacts: %v", err)
	}
	if res.ArtifactsPulled != 1 {
		t.Fatalf("ArtifactsPulled = %d, want 1", res.ArtifactsPulled)
	}
	mustIntact(t, sink)
}

// TestTransportFailureIsReported: a failing transport is an error, not an empty
// peer, so a node never mistakes an outage for "nothing to sync".
func TestTransportFailureIsReported(t *testing.T) {
	ctx := context.Background()
	local := newNode(t, "local", 0x81)
	want := errors.New("connection reset by peer")

	res, err := SyncFrom(ctx, local.ix, &strictPeer{haveErr: want})
	if !errors.Is(err, want) {
		t.Fatalf("SyncFrom error = %v, want %v", err, want)
	}
	if res.RemoteIDs != 0 {
		t.Fatalf("RemoteIDs = %d after a failed Have, want 0", res.RemoteIDs)
	}

	author := newNode(t, "author", 0x82)
	e := author.sign(t, event("campaign.create", refOf("campaign-transport"), "", nil, 1700000900, map[string]any{"title": "transport failure"}))
	if _, err := author.ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	res, err = SyncFrom(ctx, local.ix, &strictPeer{ids: []string{e.EventID}, getErr: want})
	if !errors.Is(err, want) {
		t.Fatalf("SyncFrom error = %v, want %v", err, want)
	}
	if res.MissingRequested != 1 {
		t.Fatalf("MissingRequested = %d, want 1", res.MissingRequested)
	}
	if n, err := local.ix.Count(ctx); err != nil || n != 0 {
		t.Fatalf("Count = %d (err %v), want 0: a failed Get must not half-sync", n, err)
	}
}

// memPeer is a hand-written transport: it implements only the Peer contract,
// which is the point of keeping sync transport-agnostic. An address maps to a
// list of bodies because a hostile transport can offer several candidate bodies
// for one id; the contract says nothing about which of them is the real event.
type memPeer struct {
	// bodies holds, per advertised address, every body served for that address.
	bodies map[string][]protocol.Event
	order  []string
	// held holds bodies for addresses the peer never advertises. They only reach
	// a node that asks for the id, which is how an unadvertised parent is chased.
	held map[string][]protocol.Event
	// pushExtras makes Get return every body the peer holds in addition to the
	// ids it was asked for, the way a push-style transport re-offers its whole
	// set. A node must count those as replays instead of storing them twice.
	pushExtras bool
	artifacts  map[string][]byte
}

// advertise makes the peer advertise the address e claims (its EventID) and
// serve this body for it. Advertising twice for one address gives that address a
// second candidate body.
func (p *memPeer) advertise(e *protocol.Event) {
	id := addressOf(e)
	if p.bodies == nil {
		p.bodies = map[string][]protocol.Event{}
	}
	if _, seen := p.bodies[id]; !seen {
		p.order = append(p.order, id)
	}
	p.bodies[id] = append(p.bodies[id], *e)
}

// serveIfAsked lets the peer serve this body for the address it claims without
// ever advertising that address.
func (p *memPeer) serveIfAsked(e *protocol.Event) {
	id := addressOf(e)
	if p.held == nil {
		p.held = map[string][]protocol.Event{}
	}
	p.held[id] = append(p.held[id], *e)
}

// addressOf is the address the event claims, i.e. its own EventID field.
func addressOf(e *protocol.Event) string {
	if e.EventID != "" {
		return e.EventID
	}
	id, err := protocol.EventID(e)
	if err != nil {
		return ""
	}
	return id
}

func (p *memPeer) Have() []string { return append([]string(nil), p.order...) }

func (p *memPeer) Get(ids []string) []protocol.Event {
	out := make([]protocol.Event, 0, len(ids))
	seen := make(map[string]struct{})
	add := func(e protocol.Event) {
		key := bodyKey(e)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	for _, id := range ids {
		for _, e := range p.bodies[id] {
			add(e)
		}
		for _, e := range p.held[id] {
			add(e)
		}
	}
	if p.pushExtras {
		for _, id := range p.order {
			for _, e := range p.bodies[id] {
				add(e)
			}
		}
		held := make([]string, 0, len(p.held))
		for id := range p.held {
			held = append(held, id)
		}
		sort.Strings(held)
		for _, id := range held {
			for _, e := range p.held[id] {
				add(e)
			}
		}
	}
	return out
}

// bodyKey distinguishes two bodies that share one claimed address.
func bodyKey(e protocol.Event) string {
	computed, err := protocol.EventID(&e)
	if err != nil {
		computed = "<invalid>"
	}
	return e.EventID + "|" + computed + "|" + e.Signature
}

func (p *memPeer) HaveArtifacts() []string {
	out := make([]string, 0, len(p.artifacts))
	for h := range p.artifacts {
		out = append(out, h)
	}
	return out
}

func (p *memPeer) GetArtifact(hash string) ([]byte, error) {
	data, ok := p.artifacts[hash]
	if !ok {
		return nil, store.ErrNotFound
	}
	return data, nil
}

// strictPeer implements StrictPeer so a transport failure is surfaced.
type strictPeer struct {
	ids     []string
	events  []protocol.Event
	haveErr error
	getErr  error
}

func (p *strictPeer) Have() []string { return p.ids }

func (p *strictPeer) HaveContext(context.Context) ([]string, error) {
	if p.haveErr != nil {
		return nil, p.haveErr
	}
	return p.ids, nil
}

func (p *strictPeer) Get(ids []string) []protocol.Event { return p.events }

func (p *strictPeer) GetContext(context.Context, []string) ([]protocol.Event, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.events, nil
}

func flippedHex(in string) string {
	if len(in) == 0 {
		return in
	}
	out := []byte(in)
	if out[0] == '0' {
		out[0] = '1'
	} else {
		out[0] = '0'
	}
	return string(out)
}

// TestArtifactPullIsCappedPerSync covers a peer-chosen needed-artifact list: an
// event may reference far more addresses than one pull is willing to fetch.
func TestArtifactPullIsCappedPerSync(t *testing.T) {
	ctx := context.Background()
	local := newNode(t, "local-cap", 0x61)
	campaignID := refOf("campaign-artifact-cap")

	artifacts := map[string][]byte{}
	var refs []any
	for i := 0; i < 10; i++ {
		data := []byte(fmt.Sprintf("artifact-%d", i))
		artifacts[hashOf(string(data))] = data
		refs = append(refs, hashOf(string(data)))
	}
	e := local.sign(t, event("result.submitted", campaignID, refOf("task-cap"), nil, 1700000700, map[string]any{
		"status": "succeeded", "artifact_sha256": refs,
	}))
	if _, err := local.ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}

	peer := &memPeer{artifacts: artifacts}
	res, err := SyncFrom(ctx, local.ix, peer, Options{MaxArtifacts: 3})
	if err != nil {
		t.Fatalf("SyncFrom: %v", err)
	}
	if res.ArtifactsPulled != 3 || res.ArtifactsDeferred != 7 {
		t.Fatalf("pulled=%d deferred=%d, want 3 and 7", res.ArtifactsPulled, res.ArtifactsDeferred)
	}

	res, err = SyncFrom(ctx, local.ix, peer, Options{MaxArtifactBytes: 1})
	if err != nil {
		t.Fatalf("SyncFrom (byte cap): %v", err)
	}
	if res.ArtifactsPulled != 1 || res.ArtifactsDeferred != 6 {
		t.Fatalf("byte cap: pulled=%d deferred=%d, want 1 and 6", res.ArtifactsPulled, res.ArtifactsDeferred)
	}
}

func TestSubtractSetsMatchesSubtract(t *testing.T) {
	a := []string{"a", "b", "c", "d"}
	got := subtractSets(a, map[string]struct{}{"a": {}}, map[string]struct{}{"c": {}})
	if len(got) != 2 || got[0] != "b" || got[1] != "d" {
		t.Fatalf("subtractSets = %v, want [b d]", got)
	}
}
