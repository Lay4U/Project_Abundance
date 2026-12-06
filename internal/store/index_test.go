// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

// testKey returns a deterministic Ed25519 key pair for tests, delegated to the
// shared test-only key package. TEST ONLY: the seed is a single repeated byte.
func testKey(t *testing.T, seed byte) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	return testkeys.Deterministic(seed)
}

func mustSign(t *testing.T, e *protocol.Event, priv ed25519.PrivateKey) *protocol.Event {
	t.Helper()
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	return signed
}

// handSign signs an event without protocol.Sign's validation, so a test can hand
// the index an event whose body breaks a rule Sign itself now refuses. The id and
// signature are still the real ones of that body.
func handSign(t *testing.T, e *protocol.Event, priv ed25519.PrivateKey) *protocol.Event {
	t.Helper()
	out := *e
	out.AuthorKey = hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	id, err := protocol.EventID(&out)
	if err != nil {
		t.Fatalf("EventID: %v", err)
	}
	out.EventID = id
	out.Signature = hex.EncodeToString(ed25519.Sign(priv, protocol.SignatureInput(id)))
	return &out
}

func openIndex(t *testing.T, dir string) (*Index, *CAS) {
	t.Helper()
	cas, err := NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatalf("NewCAS: %v", err)
	}
	ix, err := OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return ix, cas
}

// campaign builds the campaign.create event that roots every test DAG.
func campaignEvent(t *testing.T, priv ed25519.PrivateKey, campaignID string, createdAt int64) *protocol.Event {
	t.Helper()
	return mustSign(t, &protocol.Event{
		Kind:       "campaign.create",
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: campaignID,
		CreatedAt:  ts(createdAt),
		Payload:    map[string]any{"title": "public benchmark", "schema_version": 1},
	}, priv)
}

func TestOpenIndexUsesWALMode(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)

	var mode string
	if err := ix.DB().QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	if _, err := os.Stat(dir + "/index.db"); err != nil {
		t.Fatalf("index file missing: %v", err)
	}

	var version string
	if err := ix.DB().QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&version); err != nil {
		t.Fatalf("meta read: %v", err)
	}
	if version != SchemaVersion {
		t.Fatalf("schema_version = %q, want %q", version, SchemaVersion)
	}
}

func TestOpenIndexRejectsUnsupportedSchema(t *testing.T) {
	dir := t.TempDir()
	ix, cas := openIndex(t, dir)
	if _, err := ix.DB().Exec(`UPDATE meta SET value='999' WHERE key='schema_version'`); err != nil {
		t.Fatal(err)
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenIndex(context.Background(), filepath.Join(dir, "index.db"), cas)
	if reopened != nil {
		_ = reopened.Close()
	}
	if !errors.Is(err, ErrSchemaVersion) {
		t.Fatalf("OpenIndex error = %v, want ErrSchemaVersion", err)
	}
}

func TestIngestAndRetrieveEvent(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, author := testKey(t, 0x11)

	e := campaignEvent(t, priv, refOf("campaign-manifest-1"), 1700000001)
	inserted, err := ix.Ingest(context.Background(), e)
	if err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	if !inserted {
		t.Fatal("first Ingest reported inserted == false")
	}

	got, err := ix.Event(context.Background(), e.EventID)
	if err != nil {
		t.Fatalf("Event: %v", err)
	}
	gotBody, _ := got.CanonicalBodyBytes()
	wantBody, _ := e.CanonicalBodyBytes()
	if string(gotBody) != string(wantBody) {
		t.Fatalf("round-trip changed the event body:\n got %s\nwant %s", gotBody, wantBody)
	}
	if got.EventID != e.EventID || got.Signature != e.Signature {
		t.Fatalf("round-trip changed id or signature")
	}
	if got.AuthorKey != author {
		t.Fatalf("author_key = %q, want %q", got.AuthorKey, author)
	}

	n, err := ix.Count(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("Count = %d, %v; want 1, nil", n, err)
	}
}

func TestIngestIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x12)

	e := campaignEvent(t, priv, refOf("campaign-idempotent"), 1700000002)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		inserted, err := ix.Ingest(ctx, e)
		if err != nil {
			t.Fatalf("Ingest #%d: %v", i, err)
		}
		if inserted != (i == 0) {
			t.Fatalf("Ingest #%d inserted = %v, want %v", i, inserted, i == 0)
		}
	}
	n, err := ix.Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("Count = %d after three ingests, want 1", n)
	}
}

func TestIngestRejectsTamperedOrInvalidEvents(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x13)
	ctx := context.Background()

	tamperedPayload := campaignEvent(t, priv, refOf("campaign-tamper"), 1700000003)
	tamperedPayload.Payload["title"] = "silently edited"
	// The id and signature are the ones of the untampered event.
	fixed := mustSign(t, &protocol.Event{
		NetworkID:  protocol.DefaultNetworkID,
		Kind:       "campaign.create",
		CampaignID: refOf("campaign-tamper"),
		CreatedAt:  ts(1700000003),
		Payload:    map[string]any{"title": "public benchmark", "schema_version": 1},
	}, priv)
	tamperedPayload.EventID = fixed.EventID
	tamperedPayload.Signature = fixed.Signature

	tamperedSig := campaignEvent(t, priv, refOf("campaign-sig"), 1700000004)
	tamperedSig.Signature = flippedHex(tamperedSig.Signature)

	cases := []struct {
		name  string
		event *protocol.Event
		want  error
	}{
		{"tampered payload", tamperedPayload, protocol.ErrEventIDMismatch},
		{"tampered signature", tamperedSig, protocol.ErrBadSignature},
		{"unknown kind", handSign(t, &protocol.Event{
			NetworkID: protocol.DefaultNetworkID,
			Kind:      "something.else", CampaignID: refOf("c"), CreatedAt: ts(1), Payload: map[string]any{},
		}, priv), protocol.ErrKindNotAllowed},
		{"missing campaign id", handSign(t, &protocol.Event{
			NetworkID: protocol.DefaultNetworkID,
			Kind:      "campaign.create", CreatedAt: ts(1), Payload: map[string]any{},
		}, priv), protocol.ErrMissingField},
	}

	for _, tc := range cases {
		inserted, err := ix.Ingest(ctx, tc.event)
		if inserted {
			t.Errorf("%s: Ingest reported inserted == true", tc.name)
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Ingest error = %v, want %v", tc.name, err, tc.want)
		}
	}

	n, err := ix.Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("Count = %d, want 0: a rejected event must not be indexed", n)
	}
}

func TestDurableReplayDetectionSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	ix, cas := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x14)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-replay"), 1700000005)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	seen := ix.NewSeen()
	if err := seen.Observe(ctx, e); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("Observe after ingest = %v, want ErrReplayedEvent", err)
	}
	other := campaignEvent(t, priv, refOf("campaign-not-yet"), 1700000006)
	if err := seen.Observe(ctx, other); err != nil {
		t.Fatalf("Observe of an unseen event = %v, want nil", err)
	}

	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenIndex(ctx, filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	if err := reopened.NewSeen().Observe(ctx, e); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("replay detection lost across restart: %v", err)
	}
}

func TestRebuildRecreatesTheIndex(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x15)
	ctx := context.Background()

	keep := campaignEvent(t, priv, refOf("campaign-keep"), 1700000007)
	drop := campaignEvent(t, priv, refOf("campaign-drop"), 1700000008)
	for _, e := range []*protocol.Event{keep, drop} {
		if _, err := ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	if err := ix.Rebuild(ctx, []*protocol.Event{keep, keep}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if _, err := ix.Event(ctx, drop.EventID); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("Event(dropped) = %v, want ErrEventNotFound", err)
	}
	n, err := ix.Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("Count after Rebuild = %d, want 1", n)
	}

	bad := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "campaign.create", CampaignID: refOf("c"), CreatedAt: ts(1), Payload: map[string]any{"a": 1},
	}, priv)
	bad.EventID = protocol.IDPrefix + flippedHex(strings.TrimPrefix(bad.EventID, protocol.IDPrefix))
	if err := ix.Rebuild(ctx, []*protocol.Event{keep, bad}); !errors.Is(err, protocol.ErrEventIDMismatch) {
		t.Fatalf("Rebuild with a tampered event = %v, want ErrEventIDMismatch", err)
	}
	// The failed rebuild must have left the previous contents intact.
	if _, err := ix.Event(ctx, keep.EventID); err != nil {
		t.Fatalf("Event after failed Rebuild: %v", err)
	}
}

func TestParentsKeepTheirAuthoredOrder(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x16)
	ctx := context.Background()

	root := campaignEvent(t, priv, refOf("campaign-order"), 1700000009)
	first := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "task.create", CampaignID: root.CampaignID, TaskID: refOf("task-1"),
		Parents: []string{root.EventID}, CreatedAt: ts(1700000010), Payload: map[string]any{"step": 1},
	}, priv)
	second := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "task.create", CampaignID: root.CampaignID, TaskID: refOf("task-2"),
		// Two parents on purpose, so the stored order is observable.
		Parents:   []string{root.EventID, first.EventID},
		CreatedAt: ts(1700000011), Payload: map[string]any{"step": 2},
	}, priv)

	for _, e := range []*protocol.Event{root, first, second} {
		if _, err := ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	parents, err := ix.ParentsOf(ctx, second.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) != 2 || parents[0] != root.EventID || parents[1] != first.EventID {
		t.Fatalf("ParentsOf = %v, want [%s %s]", parents, root.EventID, first.EventID)
	}

	got, err := ix.Event(ctx, second.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Parents) != 2 || got.Parents[0] != root.EventID {
		t.Fatalf("Event round-trip reordered parents: %v", got.Parents)
	}
	if got.EventID != second.EventID {
		t.Fatal("Event round-trip changed the event id")
	}

	children, err := ix.ChildrenOf(ctx, root.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 {
		t.Fatalf("ChildrenOf = %v, want two children", children)
	}
}

func TestMissingIDsAndHaveIDs(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x17)
	ctx := context.Background()

	events := []*protocol.Event{}
	for i := 0; i < 5; i++ {
		events = append(events, campaignEvent(t, priv, refOf(fmt.Sprintf("campaign-missing-%d", i)), int64(1700000100+i)))
	}
	// Ingest more than MaxPlaceholderChunk ids to exercise the chunked lookup.
	ids := make([]string, 0, 450)
	for i, e := range events {
		if _, err := ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.EventID)
		for j := 0; j < 88; j++ {
			ids = append(ids, fmt.Sprintf("%064x", i*1000+j))
		}
	}
	have, err := ix.HaveIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(have) != 5 {
		t.Fatalf("HaveIDs = %d ids, want 5", len(have))
	}
	for i := 1; i < len(have); i++ {
		if have[i-1] > have[i] {
			t.Fatalf("HaveIDs is not sorted at index %d", i)
		}
	}
	missing, err := ix.MissingIDs(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != len(ids)-5 {
		t.Fatalf("MissingIDs returned %d ids, want %d", len(missing), len(ids)-5)
	}
}

func TestIndexDetectsAModifiedRow(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x18)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-row-edit"), 1700000200)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}

	if _, err := ix.DB().Exec(`UPDATE events SET canonical_payload = '{"title":"edited"}' WHERE event_id = ?`, e.EventID); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Event(ctx, e.EventID); !errors.Is(err, ErrStoredEventInvalid) {
		t.Fatalf("Event after a row edit = %v, want ErrStoredEventInvalid", err)
	}

	// Re-ingesting the same id with different content is a conflict, not a silent no-op.
	if _, err := ix.Ingest(ctx, e); !errors.Is(err, ErrEventRowConflict) {
		t.Fatalf("Ingest over a modified row = %v, want ErrEventRowConflict", err)
	}
}

func TestEventOmitsUnknownIDs(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x19)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-events"), 1700000201)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, err := ix.Events(ctx, []string{e.EventID, strings.Repeat("ab", 32), e.EventID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("Events returned %d events, want 2 (unknown id skipped)", len(got))
	}
}

func TestArtifactRegistrationAndCampaignScope(t *testing.T) {
	dir := t.TempDir()
	ix, cas := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x1a)
	ctx := context.Background()

	result := []byte("raw measurements\n")
	hash, err := ix.PutArtifact(ctx, result)
	if err != nil {
		t.Fatalf("PutArtifact: %v", err)
	}
	if !cas.Has(hash) {
		t.Fatal("CAS does not hold the artifact")
	}

	root := campaignEvent(t, priv, refOf("campaign-artifacts"), 1700000202)
	submit := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "result.submitted", CampaignID: root.CampaignID, TaskID: refOf("task-a"),
		Parents: []string{root.EventID}, CreatedAt: ts(1700000203),
		Payload: map[string]any{"status": "succeeded", "artifact_sha256": hash},
	}, priv)
	otherCampaign := campaignEvent(t, priv, refOf("campaign-other"), 1700000204)
	otherSubmit := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "result.submitted", CampaignID: otherCampaign.CampaignID, TaskID: refOf("task-b"),
		Parents: []string{otherCampaign.EventID}, CreatedAt: ts(1700000205),
		Payload: map[string]any{"status": "failed", "artifact_hashes": []any{hashOf("absent-artifact")}},
	}, priv)
	for _, e := range []*protocol.Event{root, submit, otherCampaign, otherSubmit} {
		if _, err := ix.Ingest(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	scoped, err := ix.ArtifactsForCampaign(ctx, root.CampaignID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 1 || scoped[0] != hash {
		t.Fatalf("ArtifactsForCampaign = %v, want [%s]", scoped, hash)
	}

	meta, err := ix.Artifact(ctx, hash)
	if err != nil {
		t.Fatalf("Artifact: %v", err)
	}
	if meta.SizeBytes != int64(len(result)) {
		t.Fatalf("artifact size = %d, want %d", meta.SizeBytes, len(result))
	}
	if meta.Path != casRelativePath(hash) {
		t.Fatalf("artifact path = %q, want %q", meta.Path, casRelativePath(hash))
	}

	bad, err := ix.VerifyArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || bad[0] != hashOf("absent-artifact") {
		t.Fatalf("VerifyArtifacts = %v, want the one artifact with no bytes", bad)
	}

	// Tamper with the stored bytes and confirm both the CAS and the sweep notice.
	path, err := cas.Path(hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(result, 'x'), 0o644); err != nil {
		t.Fatal(err)
	}
	bad, err = ix.VerifyArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 2 {
		t.Fatalf("VerifyArtifacts after tamper = %v, want two failing hashes", bad)
	}
	if _, err := ix.ArtifactBytes(ctx, hash); !errors.Is(err, ErrTampered) {
		t.Fatalf("ArtifactBytes after tamper = %v, want ErrTampered", err)
	}
}

func TestStoreArtifactRejectsWrongBytes(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	ctx := context.Background()

	want := Hash([]byte("declared"))
	if err := ix.StoreArtifact(ctx, want, []byte("different")); !errors.Is(err, ErrArtifactHashMismatch) {
		t.Fatalf("StoreArtifact = %v, want ErrArtifactHashMismatch", err)
	}
	if err := ix.StoreArtifact(ctx, want, []byte("declared")); err != nil {
		t.Fatalf("StoreArtifact with matching bytes: %v", err)
	}
	missing, err := ix.MissingArtifacts(ctx, []string{want, strings.Repeat("0", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 1 || missing[0] != strings.Repeat("0", 64) {
		t.Fatalf("MissingArtifacts = %v, want only the absent hash", missing)
	}
}

func TestIndexWithoutCASReportsErrNoCAS(t *testing.T) {
	dir := t.TempDir()
	ix, err := OpenIndex(context.Background(), filepath.Join(dir, "index.db"), nil)
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	defer ix.Close()

	if _, err := ix.PutArtifact(context.Background(), []byte("bytes")); !errors.Is(err, ErrNoCAS) {
		t.Fatalf("PutArtifact = %v, want ErrNoCAS", err)
	}
}

func TestRebuildAlsoRebuildsArtifactLinks(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x1b)
	ctx := context.Background()

	hash, err := ix.PutArtifact(ctx, []byte("artifact bytes"))
	if err != nil {
		t.Fatal(err)
	}
	root := campaignEvent(t, priv, refOf("campaign-rebuild-artifacts"), 1700000206)
	submit := mustSign(t, &protocol.Event{
		NetworkID: protocol.DefaultNetworkID,
		Kind:      "result.submitted", CampaignID: root.CampaignID, TaskID: refOf("task-r"),
		Parents: []string{root.EventID}, CreatedAt: ts(1700000207),
		Payload: map[string]any{"artifact_sha256": hash},
	}, priv)
	if err := ix.Rebuild(ctx, []*protocol.Event{root, submit}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	scoped, err := ix.ArtifactsForCampaign(ctx, root.CampaignID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 1 || scoped[0] != hash {
		t.Fatalf("ArtifactsForCampaign after Rebuild = %v, want [%s]", scoped, hash)
	}
	// The artifact file itself must survive an index rebuild.
	bad, err := ix.VerifyArtifacts(ctx)
	if err != nil {
		t.Fatalf("VerifyArtifacts: %v", err)
	}
	if len(bad) != 0 {
		t.Fatalf("VerifyArtifacts after Rebuild = %v, want no failures", bad)
	}
}

func TestLinkArtifactRequiresAnIndexedEvent(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x1c)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-link"), 1700000208)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	hash := Hash([]byte("referenced"))
	if err := ix.LinkArtifact(ctx, strings.Repeat("f", 64), hash); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("LinkArtifact for an unknown event = %v, want ErrEventNotFound", err)
	}
	if err := ix.LinkArtifact(ctx, e.EventID, hash); err != nil {
		t.Fatalf("LinkArtifact: %v", err)
	}
	scoped, err := ix.ArtifactsForCampaign(ctx, e.CampaignID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 1 || scoped[0] != hash {
		t.Fatalf("ArtifactsForCampaign = %v, want [%s]", scoped, hash)
	}
}

func TestIndexSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	ix, cas := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x1d)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-reopen"), 1700000209)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenIndex(ctx, filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	got, err := reopened.Event(ctx, e.EventID)
	if err != nil {
		t.Fatalf("Event after reopen: %v", err)
	}
	if got.EventID != e.EventID {
		t.Fatal("event id changed across reopen")
	}
	byCampaign, err := reopened.EventsByCampaign(ctx, e.CampaignID)
	if err != nil {
		t.Fatalf("EventsByCampaign: %v", err)
	}
	if len(byCampaign) != 1 {
		t.Fatalf("EventsByCampaign = %d events, want 1", len(byCampaign))
	}
}

func TestEventsByCampaignRejectsAModifiedRow(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x1e)
	ctx := context.Background()

	e := campaignEvent(t, priv, refOf("campaign-scan"), 1700000210)
	if _, err := ix.Ingest(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.DB().Exec(`UPDATE events SET kind = 'retract' WHERE event_id = ?`, e.EventID); err != nil {
		t.Fatal(err)
	}
	if _, err := ix.EventsByCampaign(ctx, e.CampaignID); !errors.Is(err, ErrStoredEventInvalid) {
		t.Fatalf("EventsByCampaign = %v, want ErrStoredEventInvalid", err)
	}
}

func TestIndexQueriesAgainstTheSchemaDraft(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)

	want := map[string][]string{
		"events":          {"event_id", "kind", "author_key", "network_id", "campaign_id", "task_id", "canonical_payload", "signature", "received_at", "created_at"},
		"event_parents":   {"event_id", "parent_id", "idx"},
		"artifacts":       {"hash", "size_bytes", "mime", "license", "path", "verified_at"},
		"event_artifacts": {"event_id", "hash"},
	}
	for table, columns := range want {
		rows, err := ix.DB().Query("PRAGMA table_info(" + table + ")")
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		got := map[string]bool{}
		for rows.Next() {
			var name string
			if err := rows.Scan(new(int), &name, new(string), new(int), new(any), new(int)); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			got[name] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		rows.Close()
		for _, column := range columns {
			if !got[column] {
				t.Errorf("table %s has no column %q", table, column)
			}
		}
	}

	var count int
	if err := ix.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name LIKE 'events_%'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Error("no campaign/task/kind indexes were created on events")
	}
	var journal string
	if err := ix.DB().QueryRow(`SELECT value FROM pragma_journal_mode`).Scan(&journal); err != nil {
		var err2 error
		if journal, err2 = journalModeViaExec(ix.DB()); err2 != nil {
			t.Fatalf("journal mode check: %v", err2)
		}
	}
	if strings.ToLower(journal) != "wal" {
		t.Errorf("journal mode = %q, want wal", journal)
	}
}

func journalModeViaExec(db *sql.DB) (string, error) {
	var mode string
	err := db.QueryRow("PRAGMA journal_mode").Scan(&mode)
	return mode, err
}

func TestCASPutRejectsTamperedPreexistingFile(t *testing.T) {
	dir := t.TempDir()
	cas, err := NewCAS(dir)
	if err != nil {
		t.Fatal(err)
	}
	hash := Hash([]byte("payload"))
	path, err := cas.Path(hash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := cas.Put([]byte("payload")); !errors.Is(err, ErrTampered) {
		t.Fatalf("Put over a corrupted file = %v, want ErrTampered", err)
	}
}

// TestSha256SpelledArtifactReferencesAreIndexed covers the §5.2 spelling of a
// reference. §5.2 writes "sha256:<hex>" while a CAS address is bare hex, so a
// payload may spell the same artifact either way and the index must link the
// same bytes either way instead of silently ignoring the prefixed form.
func TestSha256SpelledArtifactReferencesAreIndexed(t *testing.T) {
	dir := t.TempDir()
	ix, _ := openIndex(t, dir)
	_, priv, _ := testKey(t, 0x2b)
	ctx := context.Background()

	held, err := ix.PutArtifact(ctx, []byte("prefixed reference artifact\n"))
	if err != nil {
		t.Fatalf("PutArtifact: %v", err)
	}
	second := hashOf("second-artifact")
	third := hashOf("third-artifact")

	root := campaignEvent(t, priv, refOf("campaign-refspell"), 1700000210)
	submit := mustSign(t, &protocol.Event{
		NetworkID:  protocol.DefaultNetworkID,
		Kind:       "result.submitted",
		CampaignID: root.CampaignID,
		TaskID:     refOf("task-refspell"),
		Parents:    []string{root.EventID},
		CreatedAt:  ts(1700000211),
		Payload: map[string]any{
			"status":          "succeeded",
			"artifact_sha256": protocol.Ref(held),
			"artifact_hashes": []any{protocol.Ref(second), third},
			"code_sha256":     "not-a-reference",
		},
	}, priv)
	for _, e := range []*protocol.Event{root, submit} {
		if _, err := ix.Ingest(ctx, e); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
	}

	want := []string{held, second, third}
	sort.Strings(want)
	scoped, err := ix.ArtifactsForCampaign(ctx, root.CampaignID)
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != len(want) {
		t.Fatalf("ArtifactsForCampaign = %v, want %v", scoped, want)
	}
	for i := range want {
		if scoped[i] != want[i] {
			t.Fatalf("ArtifactsForCampaign = %v, want %v", scoped, want)
		}
	}

	// Only the bytes this node actually holds count as stored; the other two are
	// reported as missing, which is what artifact anti-entropy then fetches.
	missing, err := ix.MissingArtifacts(ctx, scoped)
	if err != nil {
		t.Fatal(err)
	}
	if len(missing) != 2 {
		t.Fatalf("MissingArtifacts = %v, want the two artifacts nobody stored", missing)
	}
}

func hashOf(s string) string { return Hash([]byte(s)) }

// refOf spells a campaign/task/event id the way DEVELOPMENT.md §5.2 does: a
// content address with its algorithm prefix.
func refOf(s string) string { return protocol.Ref(hashOf(s)) }

// ts renders a Unix second as the protocol's UTC RFC 3339 created_at.
func ts(unix int64) string { return protocol.Timestamp(time.Unix(unix, 0).UTC()) }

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

func TestIngestRejectsForeignNetwork(t *testing.T) {
	ix, _ := openIndex(t, t.TempDir())
	_, priv, _ := testKey(t, 0x31)
	ctx := context.Background()

	foreign := mustSign(t, &protocol.Event{
		Kind:       "campaign.create",
		NetworkID:  "other-network",
		CampaignID: refOf("campaign-manifest-foreign"),
		CreatedAt:  ts(1700000001),
		Payload:    map[string]any{"title": "elsewhere", "schema_version": 1},
	}, priv)
	if _, err := ix.Ingest(ctx, foreign); !errors.Is(err, ErrForeignNetwork) {
		t.Fatalf("Ingest foreign network = %v, want ErrForeignNetwork", err)
	}
	if has, err := ix.Has(ctx, foreign.EventID); err != nil || has {
		t.Fatalf("foreign event stored: has=%v err=%v", has, err)
	}

	ix.SetNetworkID("other-network")
	if _, err := ix.Ingest(ctx, foreign); err != nil {
		t.Fatalf("Ingest after SetNetworkID: %v", err)
	}
}

func TestStoreArtifactMismatchLeavesCASUnchanged(t *testing.T) {
	ix, cas := openIndex(t, t.TempDir())
	ctx := context.Background()
	want := Hash([]byte("declared"))
	junk := []byte("junk bytes")

	if err := ix.StoreArtifact(ctx, want, junk); !errors.Is(err, ErrArtifactHashMismatch) {
		t.Fatalf("StoreArtifact = %v, want ErrArtifactHashMismatch", err)
	}
	if cas.Has(Hash(junk)) || cas.Has(want) {
		t.Fatal("mismatching bytes left a file in the CAS")
	}
	var n int
	if err := ix.DB().QueryRow(`SELECT COUNT(*) FROM artifacts`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("artifact rows = %d err=%v, want 0", n, err)
	}
}

func TestStoreArtifactSizeCapBeforeHashing(t *testing.T) {
	ix, cas := openIndex(t, t.TempDir())
	big := make([]byte, MaxStoreArtifactBytes+1)
	err := ix.StoreArtifact(context.Background(), Hash(big), big)
	if !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("StoreArtifact oversized = %v, want ErrArtifactTooLarge", err)
	}
	if cas.Has(Hash(big)) {
		t.Fatal("oversized artifact was written")
	}
}

func TestNeededArtifactsChecksPresenceOnly(t *testing.T) {
	ix, cas := openIndex(t, t.TempDir())
	ctx := context.Background()
	have, _ := ix.PutArtifact(ctx, []byte("present"))
	gone := Hash([]byte("absent"))
	if err := ix.RegisterArtifact(ctx, gone, ArtifactMeta{Hash: gone}); err != nil {
		t.Fatal(err)
	}
	// A tampered file is still "present": the full scan is VerifyArtifacts.
	path, _ := cas.Path(have)
	if err := os.WriteFile(path, []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	needed, err := ix.NeededArtifacts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(needed) != 1 || needed[0] != gone {
		t.Fatalf("NeededArtifacts = %v, want only the absent hash", needed)
	}
}
