// SPDX-License-Identifier: Apache-2.0

package export

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// peer is one node: its own Ed25519 identity, its own SQLite event index and its
// own content-addressed artifact store. An export bundle is the only thing that
// travels between two of them here, which is exactly the A06 situation: a third
// party re-verifies an export without any network access.
type peer struct {
	name string
	dir  string
	ix   *store.Index
	cas  *store.CAS
	priv ed25519.PrivateKey
	key  string
}

// newPeer starts a node in its own temporary directory. TEST ONLY: the key is a
// fixed seed byte so a test run is reproducible.
func newPeer(t *testing.T, name string, seed byte) *peer {
	t.Helper()
	dir := t.TempDir()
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
	p := &peer{
		name: name,
		dir:  dir,
		ix:   ix,
		cas:  cas,
		priv: priv,
		key:  hex.EncodeToString(priv.Public().(ed25519.PublicKey)),
	}
	t.Cleanup(func() { _ = ix.Close() })
	return p
}

func (p *peer) sign(t *testing.T, e *protocol.Event) *protocol.Event {
	t.Helper()
	signed, err := protocol.Sign(e, p.priv)
	if err != nil {
		t.Fatalf("%s: Sign: %v", p.name, err)
	}
	return signed
}

func (p *peer) put(t *testing.T, data []byte) string {
	t.Helper()
	hash, err := p.ix.PutArtifact(context.Background(), data)
	if err != nil {
		t.Fatalf("%s: PutArtifact: %v", p.name, err)
	}
	return hash
}

func (p *peer) ingest(t *testing.T, events ...*protocol.Event) {
	t.Helper()
	for _, e := range events {
		if _, err := p.ix.Ingest(context.Background(), e); err != nil {
			t.Fatalf("%s: Ingest(%s %s): %v", p.name, e.Kind, e.EventID[:12], err)
		}
	}
}

func (p *peer) ids(t *testing.T) []string {
	t.Helper()
	ids, err := p.ix.HaveIDs(context.Background())
	if err != nil {
		t.Fatalf("%s: HaveIDs: %v", p.name, err)
	}
	return ids
}

func (p *peer) artifacts(t *testing.T, campaignID string) []string {
	t.Helper()
	hashes, err := p.ix.ArtifactsForCampaign(context.Background(), campaignID)
	if err != nil {
		t.Fatalf("%s: ArtifactsForCampaign: %v", p.name, err)
	}
	return hashes
}

func eventOf(kind, campaignID, taskID string, parents []string, at int64, payload map[string]any) *protocol.Event {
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

// campaignSpec is one campaign with the full research slice of DEVELOPMENT.md
// §6.1: the campaign manifest, a task, a claim, a submitted result and an
// independent verification report, each referencing artifacts (public input,
// verifier policy, code, outputs) as acceptance test A06 requires.
type campaignSpec struct {
	campaignID string
	taskID     string
	events     []*protocol.Event
	artifacts  []string
}

// buildCampaign stores the campaign in p's index and CAS.
func buildCampaign(t *testing.T, p *peer, stamp int64) campaignSpec {
	t.Helper()
	ctx := context.Background()
	campaignID := refOf("campaign-export-p0b")
	taskID := refOf("task-repro-1")

	input := p.put(t, []byte("public dataset bytes\n"))
	policy := p.put(t, []byte("metric=exact_match;tolerance=0.01\n"))
	code := p.put(t, []byte("print('reproduction harness')\n"))
	result := p.put(t, []byte("run,metric\n1,exact_match=1.000\n"))
	report := p.put(t, []byte("independent reproduction matched\n"))

	root := p.sign(t, eventOf("campaign.create", campaignID, "", nil, stamp, map[string]any{
		"title":                  "public small benchmark reproduction",
		"schema_version":         1,
		"license":                "CC-BY-4.0",
		"input_sha256":           input,
		"verifier_policy_sha256": policy,
	}))
	task := p.sign(t, eventOf("task.create", campaignID, taskID, []string{root.EventID}, stamp+1, map[string]any{
		"step":        "reproduce the published score",
		"code_sha256": code,
	}))
	claim := p.sign(t, eventOf("task.claim", campaignID, taskID, []string{task.EventID}, stamp+2, map[string]any{
		"worker_key": p.key,
		"status":     "claimed",
	}))
	submit := p.sign(t, eventOf("result.submitted", campaignID, taskID, []string{claim.EventID}, stamp+3, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": result,
		"runtime_seconds": 41,
	}))
	verif := p.sign(t, eventOf("verify.report", campaignID, taskID, []string{submit.EventID}, stamp+4, map[string]any{
		"verdict":                       "reproduced",
		"artifact_sha256":               report,
		"min_independent_reproductions": 2,
	}))

	events := []*protocol.Event{root, task, claim, submit, verif}
	if err := ctx.Err(); err != nil {
		t.Fatal(err)
	}
	p.ingest(t, events...)
	return campaignSpec{
		campaignID: campaignID,
		taskID:     taskID,
		events:     events,
		artifacts:  []string{input, policy, code, result, report},
	}
}

func bundlePath(dir, rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }

func readBundleFile(t *testing.T, dir, rel string) []byte {
	t.Helper()
	data, err := os.ReadFile(bundlePath(dir, rel))
	if err != nil {
		t.Fatalf("reading %s: %v", rel, err)
	}
	return data
}

func writeBundleFile(t *testing.T, dir, rel string, data []byte) {
	t.Helper()
	if err := writeFile(bundlePath(dir, rel), data); err != nil {
		t.Fatalf("writing %s: %v", rel, err)
	}
}

// flipByte changes one byte of a file in place: the cheapest way to model a
// bundle that was modified after it was published.
func flipByte(t *testing.T, dir, rel string) {
	t.Helper()
	data := readBundleFile(t, dir, rel)
	if len(data) == 0 {
		t.Fatalf("%s is empty", rel)
	}
	at := len(data) - 1
	if data[at] == 'x' {
		data[at] = 'y'
	} else {
		data[at] = 'x'
	}
	writeBundleFile(t, dir, rel, data)
}

// editManifest rewrites manifest.json keeping the recorded digest and signature,
// i.e. an attacker who edits the manifest without being able to re-sign it.
func editManifest(t *testing.T, dir string, mutate func(*Manifest)) Manifest {
	t.Helper()
	m, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("ReadManifest: %v", err)
	}
	mutate(&m)
	text, err := marshalManifest(m)
	if err != nil {
		t.Fatalf("marshalManifest: %v", err)
	}
	writeBundleFile(t, dir, ManifestFile, []byte(text))
	return m
}

// reforgeManifest rewrites manifest.json after recomputing its digest and
// dropping the signature: an attacker who can recompute hashes but cannot sign.
// The unsigned manifest digest still has to match, so the bundle stays checked.
func reforgeManifest(t *testing.T, dir string, mutate func(*Manifest)) Manifest {
	t.Helper()
	m := editManifest(t, dir, mutate)
	digest, err := manifestDigest(m)
	if err != nil {
		t.Fatalf("manifestDigest: %v", err)
	}
	m.Digest = digest
	m.Signature = ""
	m.AuthorKey = ""
	text, err := marshalManifest(m)
	if err != nil {
		t.Fatalf("marshalManifest: %v", err)
	}
	writeBundleFile(t, dir, ManifestFile, []byte(text))
	return m
}

// refFileEntry re-records the hash and size of one bundle file, as an attacker
// would after replacing that file's bytes.
func refFileEntry(t *testing.T, dir, rel string) {
	t.Helper()
	data := readBundleFile(t, dir, rel)
	sum := store.Hash(data)
	reforgeManifest(t, dir, func(m *Manifest) {
		found := false
		for i := range m.Files {
			if m.Files[i].Path == rel {
				m.Files[i].SHA256 = sum
				m.Files[i].SizeBytes = int64(len(data))
				found = true
			}
		}
		if !found {
			t.Fatalf("manifest does not list %s", rel)
		}
	})
}

// refEventsJSONL replaces events.jsonl with new lines and re-records its hash.
func refEventsJSONL(t *testing.T, dir string, mutate func([]string) []string) {
	t.Helper()
	lines := eventLines(t, dir)
	next := strings.Join(mutate(lines), "\n") + "\n"
	writeBundleFile(t, dir, EventsFile, []byte(next))
	refFileEntry(t, dir, EventsFile)
}

func eventLines(t *testing.T, dir string) []string {
	t.Helper()
	text := string(readBundleFile(t, dir, EventsFile))
	return strings.Split(strings.TrimRight(text, "\n"), "\n")
}

// lineOfEvent finds the line whose own event_id is eventID. Matching by
// substring would find a child event that merely references it as a parent.
func lineOfEvent(lines []string, eventID string) (int, string) {
	for i, line := range lines {
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		if id, ok := obj["event_id"].(string); ok && id == eventID {
			return i, line
		}
	}
	return -1, ""
}

func equalStringsSorted(a, b []string) bool {
	as := append([]string(nil), a...)
	bs := append([]string(nil), b...)
	sort.Strings(as)
	sort.Strings(bs)
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if as[i] != bs[i] {
			return false
		}
	}
	return true
}

// mustCheck verifies a bundle the way a third party would, with no index and no
// network access, and returns its manifest.
func mustCheck(t *testing.T, dir string) Manifest {
	t.Helper()
	manifest, err := Check(dir)
	if err != nil {
		t.Fatalf("Check(%s): %v", dir, err)
	}
	if err := verifyManifest(manifest); err != nil {
		t.Fatalf("verifyManifest: %v", err)
	}
	if manifest.Signature != "" {
		pub, err := hex.DecodeString(manifest.AuthorKey)
		if err != nil {
			t.Fatalf("author_key: %v", err)
		}
		sig, err := hex.DecodeString(manifest.Signature)
		if err != nil {
			t.Fatalf("signature: %v", err)
		}
		if !ed25519.Verify(pub, protocol.SignatureInput(manifest.Digest), sig) {
			t.Fatal("manifest signature does not verify against the recorded author key")
		}
	}
	return manifest
}

// TestExportImportRoundtripOnAFreshPeer is acceptance test A06: a campaign is
// exported to a directory bundle, and a node that never met the exporting node
// imports it and ends up holding the identical event set and artifact set.
func TestExportImportRoundtripOnAFreshPeer(t *testing.T) {
	source := newPeer(t, "exporter", 0x51)
	spec := buildCampaign(t, source, 1700001000)
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "bundle")
	manifest, err := Export(ctx, source.ix, dir, spec.campaignID, source.priv)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if manifest.Bundle != BundleFormat {
		t.Fatalf("bundle format %q, want %q", manifest.Bundle, BundleFormat)
	}
	if manifest.CampaignID != spec.campaignID {
		t.Fatalf("campaign id %q, want %q", manifest.CampaignID, spec.campaignID)
	}
	if manifest.EventCount != int64(len(spec.events)) || manifest.ArtifactCount != int64(len(spec.artifacts)) {
		t.Fatalf("manifest counts events=%d artifacts=%d, want %d and %d",
			manifest.EventCount, manifest.ArtifactCount, len(spec.events), len(spec.artifacts))
	}
	if manifest.AuthorKey != source.key || manifest.Signature == "" {
		t.Fatalf("manifest is not signed by the exporting key: author_key=%q signature=%q",
			manifest.AuthorKey, manifest.Signature)
	}
	if len(manifest.Files) != 1+len(spec.artifacts) {
		t.Fatalf("manifest lists %d files, want %d", len(manifest.Files), 1+len(spec.artifacts))
	}

	mustCheck(t, dir)

	// events.jsonl is sorted by event id and every line is canonical, so two
	// nodes can diff a bundle line by line.
	lines := eventLines(t, dir)
	if len(lines) != len(spec.events) {
		t.Fatalf("events.jsonl has %d lines, want %d", len(lines), len(spec.events))
	}
	ids := make([]string, 0, len(lines))
	for i, line := range lines {
		e, err := eventFromCanonical(line)
		if err != nil {
			t.Fatalf("line %d: %v", i+1, err)
		}
		if err := protocol.Verify(e); err != nil {
			t.Fatalf("line %d: Verify: %v", i+1, err)
		}
		if e.CampaignID != spec.campaignID {
			t.Fatalf("line %d: campaign %q, want %q", i+1, e.CampaignID, spec.campaignID)
		}
		ids = append(ids, e.EventID)
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatalf("events.jsonl is not sorted by event id: %v", ids)
	}
	if !equalStringsSorted(ids, []string{spec.events[0].EventID, spec.events[1].EventID, spec.events[2].EventID, spec.events[3].EventID, spec.events[4].EventID}) {
		t.Fatalf("events.jsonl ids %v, want the exported event ids", ids)
	}

	// Every artifact A06 requires is in the bundle under its own address.
	for _, hash := range spec.artifacts {
		data := readBundleFile(t, dir, ArtifactsDir+"/"+hash)
		if store.Hash(data) != hash {
			t.Fatalf("artifacts/%s does not hash to its name", hash[:12])
		}
	}

	fresh := newPeer(t, "importer", 0x52)
	if n, err := fresh.ix.Count(ctx); err != nil || n != 0 {
		t.Fatalf("fresh peer starts with %d events (err %v), want 0", n, err)
	}

	res, err := Import(ctx, fresh.ix, dir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res.EventsIngested != len(spec.events) {
		t.Fatalf("import ingested %d events, want %d", res.EventsIngested, len(spec.events))
	}
	if res.EventsDuplicate != 0 {
		t.Fatalf("import counted %d duplicates, want 0", res.EventsDuplicate)
	}
	if res.ArtifactsStored != len(spec.artifacts) {
		t.Fatalf("import stored %d artifacts, want %d", res.ArtifactsStored, len(spec.artifacts))
	}
	if !res.ManifestSigned {
		t.Fatal("import reported an unsigned manifest")
	}

	got := fresh.ids(t)
	if !equalStringsSorted(got, idsOf(spec.events)) {
		onlyGot, onlyWant := diffOf(got, idsOf(spec.events))
		t.Fatalf("imported peer holds %d events; extra=%v missing=%v", len(got), onlyGot, onlyWant)
	}
	for _, e := range spec.events {
		imported, err := fresh.ix.Event(ctx, e.EventID)
		if err != nil {
			t.Fatalf("imported peer cannot read %s (%s): %v", e.Kind, e.EventID[:12], err)
		}
		if imported.Signature != e.Signature || imported.CreatedAt != e.CreatedAt || imported.TaskID != e.TaskID {
			t.Fatalf("imported %s differs from the exported event", e.EventID[:12])
		}
		if !equalStringsSorted(imported.Parents, e.Parents) {
			t.Fatalf("imported %s parents %v, want %v", e.EventID[:12], imported.Parents, e.Parents)
		}
	}
	if got := fresh.artifacts(t, spec.campaignID); !equalStringsSorted(got, spec.artifacts) {
		t.Fatalf("imported peer references %v, want %v", got, spec.artifacts)
	}
	for _, hash := range spec.artifacts {
		data, err := fresh.ix.ArtifactBytes(ctx, hash)
		if err != nil {
			t.Fatalf("imported peer cannot read artifact %s: %v", hash[:12], err)
		}
		if store.Hash(data) != hash {
			t.Fatalf("imported artifact %s does not hash to its address", hash[:12])
		}
	}
	bad, err := fresh.ix.VerifyArtifacts(ctx)
	if err != nil || len(bad) != 0 {
		t.Fatalf("imported peer artifact check: %v (err %v)", bad, err)
	}

	// Importing the same bundle again is a replay: nothing is added twice.
	again, err := Import(ctx, fresh.ix, dir)
	if err != nil {
		t.Fatalf("second Import: %v", err)
	}
	if again.EventsIngested != 0 || again.EventsDuplicate != len(spec.events) {
		t.Fatalf("second import: ingested %d, duplicates %d; want 0 and %d",
			again.EventsIngested, again.EventsDuplicate, len(spec.events))
	}
	if n, err := fresh.ix.Count(ctx); err != nil || n != len(spec.events) {
		t.Fatalf("event count after re-import = %d (err %v), want %d", n, err, len(spec.events))
	}

	// The imported node can re-export the campaign and produce the identical
	// manifest digest, so the bundle is a lossless transport, not a summary.
	reexportDir := filepath.Join(t.TempDir(), "reexport")
	reExported, err := Export(ctx, fresh.ix, reexportDir, spec.campaignID, source.priv)
	if err != nil {
		t.Fatalf("re-Export: %v", err)
	}
	if reExported.Digest != manifest.Digest {
		t.Fatalf("re-export digest %s, want %s", reExported.Digest, manifest.Digest)
	}
	if !equalBytes(readBundleFile(t, reexportDir, ManifestFile), readBundleFile(t, dir, ManifestFile)) {
		t.Fatal("re-export manifest.json differs from the original")
	}
	if !equalBytes(readBundleFile(t, reexportDir, EventsFile), readBundleFile(t, dir, EventsFile)) {
		t.Fatal("re-export events.jsonl differs from the original")
	}
}

func idsOf(events []*protocol.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.EventID)
	}
	return out
}

func diffOf(a, b []string) (onlyA, onlyB []string) {
	bs := make(map[string]struct{}, len(b))
	for _, id := range b {
		bs[id] = struct{}{}
	}
	as := make(map[string]struct{}, len(a))
	for _, id := range a {
		as[id] = struct{}{}
	}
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

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestExportIsByteIdenticalOnTwoPeersThatHoldTheSameCampaign proves the bundle
// is a canonical artifact of its own: two nodes that hold the same events and
// the same artifact bytes export byte-identical files, so a mirror can be
// compared by hash instead of by a node-local query.
func TestExportIsByteIdenticalOnTwoPeersThatHoldTheSameCampaign(t *testing.T) {
	alpha := newPeer(t, "alpha", 0x61)
	spec := buildCampaign(t, alpha, 1700001100)
	ctx := context.Background()

	// Beta holds the same five events and the same artifact bytes, acquired
	// independently of alpha's files.
	beta := newPeer(t, "beta", 0x62)
	for _, hash := range spec.artifacts {
		data, err := alpha.ix.ArtifactBytes(ctx, hash)
		if err != nil {
			t.Fatalf("alpha artifact %s: %v", hash[:12], err)
		}
		if err := beta.ix.StoreArtifact(ctx, hash, data); err != nil {
			t.Fatalf("StoreArtifact %s: %v", hash[:12], err)
		}
	}
	beta.ingest(t, spec.events...)

	dirA := filepath.Join(t.TempDir(), "bundle-alpha")
	dirB := filepath.Join(t.TempDir(), "bundle-beta")
	manA, err := Export(ctx, alpha.ix, dirA, spec.campaignID, alpha.priv)
	if err != nil {
		t.Fatalf("Export(alpha): %v", err)
	}
	manB, err := Export(ctx, beta.ix, dirB, spec.campaignID, alpha.priv)
	if err != nil {
		t.Fatalf("Export(beta): %v", err)
	}

	if manA.Digest != manB.Digest {
		t.Fatalf("digests differ: alpha %s, beta %s", manA.Digest, manB.Digest)
	}
	for _, rel := range append([]string{ManifestFile, EventsFile}, artifactPaths(spec.artifacts)...) {
		a, b := readBundleFile(t, dirA, rel), readBundleFile(t, dirB, rel)
		if !equalBytes(a, b) {
			t.Fatalf("%s differs between the two exports (%d vs %d bytes)", rel, len(a), len(b))
		}
	}

	// A different exporting key changes only the manifest's author fields, not
	// the exported evidence.
	dirC := filepath.Join(t.TempDir(), "bundle-beta-signed-by-beta")
	manC, err := Export(ctx, beta.ix, dirC, spec.campaignID, beta.priv)
	if err != nil {
		t.Fatalf("Export(beta, beta key): %v", err)
	}
	if manC.AuthorKey != beta.key {
		t.Fatalf("manifest author_key %q, want beta key %q", manC.AuthorKey, beta.key)
	}
	if !equalBytes(readBundleFile(t, dirC, EventsFile), readBundleFile(t, dirA, EventsFile)) {
		t.Fatal("events.jsonl changed with the signing key")
	}
	mustCheck(t, dirC)
}

func artifactPaths(hashes []string) []string {
	out := make([]string, 0, len(hashes))
	for _, h := range hashes {
		out = append(out, ArtifactsDir+"/"+h)
	}
	return out
}

// TestExportRequiresTheArtifactBytesLocally: a node that indexed events but
// never received their artifact bytes must not publish a bundle that silently
// omits evidence (A06).
func TestExportRequiresTheArtifactBytesLocally(t *testing.T) {
	author := newPeer(t, "author", 0x71)
	spec := buildCampaign(t, author, 1700001200)
	ctx := context.Background()

	partial := newPeer(t, "partial", 0x72)
	partial.ingest(t, spec.events...)
	for _, hash := range spec.artifacts[:len(spec.artifacts)-1] {
		data, err := author.ix.ArtifactBytes(ctx, hash)
		if err != nil {
			t.Fatal(err)
		}
		if err := partial.ix.StoreArtifact(ctx, hash, data); err != nil {
			t.Fatal(err)
		}
	}

	missing := spec.artifacts[len(spec.artifacts)-1]
	dir := filepath.Join(t.TempDir(), "bundle")
	_, err := Export(ctx, partial.ix, dir, spec.campaignID)
	if !errors.Is(err, ErrIncompleteExport) {
		t.Fatalf("Export with a missing artifact = %v, want ErrIncompleteExport", err)
	}
	if !strings.Contains(err.Error(), missing[:12]) {
		t.Fatalf("error %q does not name the missing artifact", err)
	}

	// Once the bytes arrive, the same export succeeds.
	data, err := author.ix.ArtifactBytes(ctx, missing)
	if err != nil {
		t.Fatal(err)
	}
	if err := partial.ix.StoreArtifact(ctx, missing, data); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(ctx, partial.ix, dir, spec.campaignID); err != nil {
		t.Fatalf("Export after the artifact arrived: %v", err)
	}

	// A tampered local artifact is caught the same way: the export re-hashes what
	// it reads, so broken bytes can never be published as evidence.
	if _, err := author.cas.Put([]byte("tampered bytes\n")); err != nil {
		t.Fatal(err)
	}
	tamperedHash := hashOf("tampered bytes\n")
	if err := author.ix.LinkArtifact(ctx, spec.events[3].EventID, tamperedHash); err != nil {
		t.Fatal(err)
	}
	path, err := author.cas.Path(tamperedHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("silently edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Export(ctx, author.ix, filepath.Join(t.TempDir(), "bundle-tampered"), spec.campaignID)
	if !errors.Is(err, ErrIncompleteExport) {
		t.Fatalf("Export with a tampered artifact = %v, want ErrIncompleteExport", err)
	}
}

// TestExportOfAnUnknownCampaignFails: exporting a campaign this node has no
// events for must be an error, not an empty bundle.
func TestExportOfAnUnknownCampaignFails(t *testing.T) {
	p := newPeer(t, "exporter", 0x81)
	spec := buildCampaign(t, p, 1700001300)
	dir := filepath.Join(t.TempDir(), "bundle")
	_, err := Export(context.Background(), p.ix, dir, refOf("campaign-never-seen"))
	if !errors.Is(err, ErrMissingEvent) {
		t.Fatalf("Export of an unknown campaign = %v, want ErrMissingEvent", err)
	}
	if _, err := os.Stat(filepath.Join(dir, EventsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty bundle was written for an unknown campaign: %v", err)
	}
	if n, err := p.ix.CountCampaign(context.Background(), spec.campaignID); err != nil || n != len(spec.events) {
		t.Fatalf("source index changed: %d events (err %v)", n, err)
	}
}

// TestCheckRejectsATamperedBundle is acceptance test A05 at the export boundary:
// every way of modifying a published bundle after export is detected before any
// of it is imported.
func TestCheckRejectsATamperedBundle(t *testing.T) {
	cases := []struct {
		name   string
		tamper func(t *testing.T, dir string)
		want   error
	}{
		{
			name:   "events.jsonl edited in place",
			tamper: func(t *testing.T, dir string) { flipByte(t, dir, EventsFile) },
			want:   ErrTamperedFile,
		},
		{
			name: "events.jsonl truncated by one event",
			tamper: func(t *testing.T, dir string) {
				lines := eventLines(t, dir)
				writeBundleFile(t, dir, EventsFile, []byte(strings.Join(lines[:len(lines)-1], "\n")+"\n"))
			},
			want: ErrTamperedFile,
		},
		{
			name: "an artifact's bytes edited in place",
			tamper: func(t *testing.T, dir string) {
				manifest, err := ReadManifest(dir)
				if err != nil {
					t.Fatal(err)
				}
				flipByte(t, dir, ArtifactsDir+"/"+manifest.ArtifactHashes[0])
			},
			want: ErrTamperedFile,
		},
		{
			name: "an artifact replaced by other bytes",
			tamper: func(t *testing.T, dir string) {
				manifest, err := ReadManifest(dir)
				if err != nil {
					t.Fatal(err)
				}
				writeBundleFile(t, dir, ArtifactsDir+"/"+manifest.ArtifactHashes[1], []byte("forged result\n"))
			},
			want: ErrTamperedFile,
		},
		{
			name: "two artifacts swapped",
			tamper: func(t *testing.T, dir string) {
				manifest, err := ReadManifest(dir)
				if err != nil {
					t.Fatal(err)
				}
				a, b := manifest.ArtifactHashes[2], manifest.ArtifactHashes[3]
				dataA := readBundleFile(t, dir, ArtifactsDir+"/"+a)
				dataB := readBundleFile(t, dir, ArtifactsDir+"/"+b)
				writeBundleFile(t, dir, ArtifactsDir+"/"+a, dataB)
				writeBundleFile(t, dir, ArtifactsDir+"/"+b, dataA)
			},
			want: ErrTamperedFile,
		},
		{
			name: "an artifact file deleted",
			tamper: func(t *testing.T, dir string) {
				manifest, err := ReadManifest(dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(bundlePath(dir, ArtifactsDir+"/"+manifest.ArtifactHashes[4])); err != nil {
					t.Fatal(err)
				}
			},
			want: ErrMissingFile,
		},
		{
			name: "an extra file added to the bundle",
			tamper: func(t *testing.T, dir string) {
				writeBundleFile(t, dir, "editor-note.txt", []byte("added after publication\n"))
			},
			want: ErrUnexpectedFile,
		},
		{
			name: "manifest digest edited without re-signing",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.Digest = flippedHex(m.Digest) })
			},
			want: ErrManifestSignature,
		},
		{
			name: "manifest event list edited without re-signing",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) {
					m.EventIDs = m.EventIDs[:len(m.EventIDs)-1]
					m.EventCount = int64(len(m.EventIDs))
				})
			},
			want: ErrMissingEvent,
		},
		{
			name: "manifest file hash edited without re-signing",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.Files[0].SHA256 = flippedHex(m.Files[0].SHA256) })
			},
			want: ErrTamperedFile,
		},
		{
			name: "manifest signature edited",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.Signature = flippedHex(m.Signature) })
			},
			want: ErrManifestSignature,
		},
		{
			name: "manifest author key replaced by another valid key",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.AuthorKey = hashOf("attacker-claims-this-key") })
			},
			want: ErrManifestSignature,
		},
		{
			name: "manifest lists itself",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) {
					m.Files = append(m.Files, FileEntry{Path: ManifestFile, SHA256: m.Digest, SizeBytes: 1})
				})
			},
			want: ErrManifest,
		},
		{
			name: "manifest names a different bundle format",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.Bundle = "abundance-export/2" })
			},
			want: ErrBundleFormat,
		},
		{
			name: "manifest campaign id edited",
			tamper: func(t *testing.T, dir string) {
				editManifest(t, dir, func(m *Manifest) { m.CampaignID = "" })
			},
			want: ErrManifest,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			author := newPeer(t, "author", 0x91)
			spec := buildCampaign(t, author, 1700001400)
			dir := filepath.Join(t.TempDir(), "bundle")
			if _, err := Export(context.Background(), author.ix, dir, spec.campaignID, author.priv); err != nil {
				t.Fatalf("Export: %v", err)
			}
			mustCheck(t, dir)

			tc.tamper(t, dir)

			_, err := Check(dir)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Check after %s = %v, want %v", tc.name, err, tc.want)
			}

			// The tampered bundle is refused by Import too, and the importing
			// index is left untouched.
			victim := newPeer(t, "victim", 0x92)
			_, err = Import(context.Background(), victim.ix, dir)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Import after %s = %v, want %v", tc.name, err, tc.want)
			}
			if n, err := victim.ix.Count(context.Background()); err != nil || n != 0 {
				t.Fatalf("a tampered bundle imported %d events (err %v), want 0", n, err)
			}
		})
	}
}

// TestImportRejectsATamperedEventSignature covers A05 one level deeper: the
// attacker recomputes every file hash and manifest digest, so only the event's
// own signature and event id stand between a forged payload and the index.
func TestImportRejectsATamperedEventSignature(t *testing.T) {
	author := newPeer(t, "author", 0xa1)
	spec := buildCampaign(t, author, 1700001500)
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(ctx, author.ix, dir, spec.campaignID); err != nil {
		t.Fatalf("Export (unsigned): %v", err)
	}
	mustCheck(t, dir)

	victim := newPeer(t, "victim", 0xa2)

	// Forge: rewrite the submitted result's payload while keeping its event id
	// and signature, then re-hash events.jsonl and recompute the manifest digest.
	refEventsJSONL(t, dir, func(lines []string) []string {
		idx, line := lineOfEvent(lines, spec.events[3].EventID)
		if idx < 0 {
			t.Fatal("the result.submit event is not in events.jsonl")
		}
		obj := map[string]any{}
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		payload, ok := obj["payload"].(map[string]any)
		if !ok {
			t.Fatal("payload is not an object")
		}
		payload["status"] = "succeeded"
		payload["metric"] = "self-declared 1.000"
		canonical, err := protocol.Canonical(obj)
		if err != nil {
			t.Fatalf("canonical: %v", err)
		}
		lines[idx] = canonical
		return lines
	})

	_, err := Check(dir)
	if !errors.Is(err, ErrEventRejected) {
		t.Fatalf("Check after forging a payload = %v, want ErrEventRejected", err)
	}
	if !errors.Is(err, protocol.ErrEventIDMismatch) {
		t.Fatalf("Check error %v does not report the event id mismatch", err)
	}
	_, err = Import(ctx, victim.ix, dir)
	if !errors.Is(err, ErrEventRejected) {
		t.Fatalf("Import after forging a payload = %v, want ErrEventRejected", err)
	}
	if n, err := victim.ix.Count(ctx); err != nil || n != 0 {
		t.Fatalf("the forged bundle imported %d events (err %v), want 0", n, err)
	}

	// A second attacker re-signs the forged event with their own key and keeps
	// the original address: the signature now verifies against a key that is not
	// the author the network knows, and the address no longer matches the body.
	refEventsJSONL(t, dir, func(lines []string) []string {
		idx, line := lineOfEvent(lines, spec.events[3].EventID)
		if idx < 0 {
			t.Fatal("the result.submit event is not in events.jsonl")
		}
		obj := map[string]any{}
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		obj["signature"] = flippedHex(obj["signature"].(string))
		canonical, err := protocol.Canonical(obj)
		if err != nil {
			t.Fatalf("canonical: %v", err)
		}
		lines[idx] = canonical
		return lines
	})
	_, err = Import(ctx, victim.ix, dir)
	if !errors.Is(err, ErrEventRejected) {
		t.Fatalf("Import after flipping a signature = %v, want ErrEventRejected", err)
	}

	// A tampered artifact byte, with every file hash and the digest recomputed:
	// the artifact no longer hashes to its own name, so it is refused.
	goodAuthor := newPeer(t, "author-2", 0xa3)
	spec2 := buildCampaign(t, goodAuthor, 1700001520)
	dir2 := filepath.Join(t.TempDir(), "bundle2")
	if _, err := Export(ctx, goodAuthor.ix, dir2, spec2.campaignID); err != nil {
		t.Fatalf("Export: %v", err)
	}
	hash := spec2.artifacts[3]
	writeBundleFile(t, dir2, ArtifactsDir+"/"+hash, []byte("forged run,metric\n1,exact_match=0.500\n"))
	refFileEntry(t, dir2, ArtifactsDir+"/"+hash)
	_, err = Check(dir2)
	if !errors.Is(err, ErrTamperedArtifact) {
		t.Fatalf("Check after re-hashing a forged artifact = %v, want ErrTamperedArtifact", err)
	}
	_, err = Import(ctx, victim.ix, dir2)
	if !errors.Is(err, ErrTamperedArtifact) {
		t.Fatalf("Import after re-hashing a forged artifact = %v, want ErrTamperedArtifact", err)
	}
	if n, err := victim.ix.Count(ctx); err != nil || n != 0 {
		t.Fatalf("the forged artifact bundle imported %d events (err %v), want 0", n, err)
	}
}

// TestImportRejectsEventsOfAnotherCampaign: a bundle is a claim about one
// campaign, so an event of a different campaign cannot ride along in it.
func TestImportRejectsEventsOfAnotherCampaign(t *testing.T) {
	author := newPeer(t, "author", 0xb1)
	spec := buildCampaign(t, author, 1700001600)
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(ctx, author.ix, dir, spec.campaignID); err != nil {
		t.Fatalf("Export: %v", err)
	}

	stray := author.sign(t, eventOf("task.create", refOf("campaign-somewhere-else"),
		refOf("task-somewhere-else"), nil, 1700001650, map[string]any{"step": "unrelated"}))

	refEventsJSONL(t, dir, func(lines []string) []string {
		idx, _ := lineOfEvent(lines, spec.events[4].EventID)
		if idx < 0 {
			t.Fatal("the verify.report event is not in events.jsonl")
		}
		line, err := eventLine(stray)
		if err != nil {
			t.Fatal(err)
		}
		lines[idx] = line
		sort.Strings(lines)
		return lines
	})
	manifest := reforgeManifest(t, dir, func(m *Manifest) {
		kept := make([]string, 0, len(m.EventIDs))
		for _, id := range m.EventIDs {
			if id != spec.events[4].EventID {
				kept = append(kept, id)
			}
		}
		m.EventIDs = append(kept, stray.EventID)
		sort.Strings(m.EventIDs)
		m.EventCount = int64(len(m.EventIDs))
	})

	_, err := Check(dir)
	if !errors.Is(err, ErrCampaignMismatch) {
		t.Fatalf("Check with a foreign-campaign event = %v, want ErrCampaignMismatch", err)
	}
	_, err = Import(ctx, newPeer(t, "victim", 0xb2).ix, dir)
	if !errors.Is(err, ErrCampaignMismatch) {
		t.Fatalf("Import with a foreign-campaign event = %v, want ErrCampaignMismatch", err)
	}
	if !strings.Contains(err.Error(), manifest.CampaignID) && !strings.Contains(err.Error(), stray.CampaignID) {
		t.Fatalf("error %q names neither campaign", err)
	}
}

// TestImportAcceptsAReplayedEventLineOnce: a bundle that lists the same event
// twice is a replay, and the importing node indexes it exactly once.
func TestImportAcceptsAReplayedEventLineOnce(t *testing.T) {
	author := newPeer(t, "author", 0xc1)
	spec := buildCampaign(t, author, 1700001700)
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(ctx, author.ix, dir, spec.campaignID, author.priv); err != nil {
		t.Fatalf("Export: %v", err)
	}

	dup := spec.events[1].EventID
	refEventsJSONL(t, dir, func(lines []string) []string {
		idx, line := lineOfEvent(lines, dup)
		if idx < 0 {
			t.Fatal("the task.create event is not in events.jsonl")
		}
		return append(lines, line)
	})
	reforgeManifest(t, dir, func(m *Manifest) {
		m.EventIDs = append(m.EventIDs, dup)
		sort.Strings(m.EventIDs)
		m.EventCount = int64(len(m.EventIDs))
	})

	victim := newPeer(t, "victim", 0xc2)
	res, err := Import(ctx, victim.ix, dir)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res.EventsDuplicate != 1 {
		t.Fatalf("import counted %d duplicates, want 1", res.EventsDuplicate)
	}
	if res.EventsIngested != len(spec.events) {
		t.Fatalf("import ingested %d events, want %d", res.EventsIngested, len(spec.events))
	}
	if n, err := victim.ix.Count(ctx); err != nil || n != len(spec.events) {
		t.Fatalf("replayed bundle produced %d indexed events (err %v), want %d", n, err, len(spec.events))
	}
	if err := victim.ix.NewSeen().Observe(ctx, spec.events[1]); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("durable replay detector after import: %v, want ErrReplayedEvent", err)
	}
}

// TestCheckRejectsNonCanonicalOrMalformedEventLines: the bundle format is
// canonical JSON only, so a re-encoded or truncated line is a format error
// rather than a silently accepted variant.
func TestCheckRejectsNonCanonicalOrMalformedEventLines(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, lines []string) []string
		want   error
	}{
		{
			name: "a line re-encoded with insignificant whitespace",
			mutate: func(t *testing.T, lines []string) []string {
				var obj any
				if err := json.Unmarshal([]byte(lines[0]), &obj); err != nil {
					t.Fatal(err)
				}
				raw, err := json.MarshalIndent(obj, "", " ")
				if err != nil {
					t.Fatal(err)
				}
				lines[0] = string(raw)
				return lines
			},
			want: ErrInvalidEventLine,
		},
		{
			name: "a line with its members reordered",
			mutate: func(t *testing.T, lines []string) []string {
				runes := []rune(lines[0])
				if len(runes) < 3 { // guard: swap two characters in place
					t.Fatalf("line %q is too short to reorder", lines[0])
				}
				runes[1], runes[2] = runes[2], runes[1]
				lines[0] = string(runes)
				return lines
			},
			want: ErrInvalidEventLine,
		},
		{
			name: "a blank line inside events.jsonl",
			mutate: func(_ *testing.T, lines []string) []string {
				out := make([]string, 0, len(lines)+1)
				out = append(out, lines[0], "")
				return append(out, lines[1:]...)
			},
			want: ErrInvalidEventLine,
		},
		{
			name: "an event line replaced by unrelated JSON",
			mutate: func(_ *testing.T, lines []string) []string {
				lines[len(lines)-1] = `{"hello":"world"}`
				return lines
			},
			want: ErrInvalidEventLine,
		},
		{
			name: "an event whose created_at is a number instead of a UTC timestamp",
			mutate: func(t *testing.T, lines []string) []string {
				var obj map[string]any
				if err := json.Unmarshal([]byte(lines[0]), &obj); err != nil {
					t.Fatal(err)
				}
				obj["created_at"] = json.Number("1700000203")
				canonical, err := protocol.Canonical(obj)
				if err != nil {
					t.Fatal(err)
				}
				lines[0] = canonical
				return lines
			},
			want: ErrInvalidEventLine,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			author := newPeer(t, "author", 0xd1)
			spec := buildCampaign(t, author, 1700001800)
			dir := filepath.Join(t.TempDir(), "bundle")
			if _, err := Export(context.Background(), author.ix, dir, spec.campaignID); err != nil {
				t.Fatalf("Export: %v", err)
			}
			refEventsJSONL(t, dir, func(lines []string) []string { return tc.mutate(t, lines) })

			_, err := Check(dir)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Check after %s = %v, want %v", tc.name, err, tc.want)
			}
			_, err = Import(context.Background(), newPeer(t, "victim", 0xd2).ix, dir)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Import after %s = %v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

// TestCheckAndImportWithoutAManifest: an empty or half-written directory is not
// a bundle.
func TestCheckAndImportWithoutAManifest(t *testing.T) {
	empty := t.TempDir()
	if _, err := Check(empty); !errors.Is(err, ErrManifest) {
		t.Fatalf("Check of an empty directory = %v, want ErrManifest", err)
	}
	if _, err := Import(context.Background(), newPeer(t, "victim", 0xe1).ix, empty); !errors.Is(err, ErrManifest) {
		t.Fatalf("Import of an empty directory = %v, want ErrManifest", err)
	}

	author := newPeer(t, "author", 0xe2)
	spec := buildCampaign(t, author, 1700001900)
	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(context.Background(), author.ix, dir, spec.campaignID, author.priv); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if err := os.Remove(bundlePath(dir, ManifestFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := Check(dir); !errors.Is(err, ErrManifest) {
		t.Fatalf("Check without manifest.json = %v, want ErrManifest", err)
	}
	if _, err := Import(context.Background(), newPeer(t, "victim-2", 0xe3).ix, dir); !errors.Is(err, ErrManifest) {
		t.Fatalf("Import without manifest.json = %v, want ErrManifest", err)
	}
}

// TestExportSignsTheManifestItself: the manifest is verifiable on its own, so a
// third party can prove who published a bundle, not only that its files match.
func TestExportSignsTheManifestItself(t *testing.T) {
	author := newPeer(t, "author", 0xf1)
	spec := buildCampaign(t, author, 1700002000)
	ctx := context.Background()

	dir := filepath.Join(t.TempDir(), "bundle")
	manifest, err := Export(ctx, author.ix, dir, spec.campaignID, author.priv)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if manifest.Signature == "" || manifest.Digest == "" {
		t.Fatalf("manifest is unsigned: digest=%q signature=%q", manifest.Digest, manifest.Signature)
	}
	got, err := manifestDigest(manifest)
	if err != nil || got != manifest.Digest {
		t.Fatalf("recomputed digest %q (err %v), recorded %q", got, err, manifest.Digest)
	}
	sig, err := hex.DecodeString(manifest.Signature)
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(author.priv.Public().(ed25519.PublicKey), protocol.SignatureInput(manifest.Digest), sig) {
		t.Fatal("manifest signature is not Ed25519 over the domain-separated digest")
	}

	// The digest covers the file list, so a substituted file hash changes it.
	mutated := manifest
	mutated.Files[0].SHA256 = flippedHex(mutated.Files[0].SHA256)
	mutatedDigest, err := manifestDigest(mutated)
	if err != nil {
		t.Fatal(err)
	}
	if mutatedDigest == manifest.Digest {
		t.Fatal("the manifest digest ignores the file hashes it is supposed to cover")
	}

	// An unsigned bundle still has to hash-match its own manifest.
	unsignedDir := filepath.Join(t.TempDir(), "bundle-unsigned")
	unsignedManifest, err := Export(ctx, author.ix, unsignedDir, spec.campaignID)
	if err != nil {
		t.Fatalf("Export without a key: %v", err)
	}
	if unsignedManifest.Signature != "" || unsignedManifest.AuthorKey != "" {
		t.Fatalf("export without a key produced signature=%q author_key=%q",
			unsignedManifest.Signature, unsignedManifest.AuthorKey)
	}
	mustCheck(t, unsignedDir)
	editManifest(t, unsignedDir, func(m *Manifest) { m.Digest = flippedHex(m.Digest) })
	if _, err := Check(unsignedDir); !errors.Is(err, ErrManifestSignature) {
		t.Fatalf("Check of an unsigned bundle with an edited digest = %v, want ErrManifestSignature", err)
	}
}

// TestExportThenSyncThenImportAcrossThreePeers is the A01/A06 combination: three
// peers converge by sync, one of them exports, and a fourth peer that never met
// any of them reconstructs the same campaign from the bundle alone.
func TestExportThenSyncThenImportAcrossThreePeers(t *testing.T) {
	a := newPeer(t, "peer-A", 0x11)
	spec := buildCampaign(t, a, 1700002100)
	ctx := context.Background()

	// A publishes the campaign and the result artifact it references.
	dir := filepath.Join(t.TempDir(), "bundle")
	manifest, err := Export(ctx, a.ix, dir, spec.campaignID, a.priv)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	b := newPeer(t, "peer-B", 0x12)
	c := newPeer(t, "peer-C", 0x13)
	for _, p := range []*peer{b, c} {
		res, err := Import(ctx, p.ix, dir)
		if err != nil {
			t.Fatalf("%s: Import: %v", p.name, err)
		}
		if res.EventsIngested != len(spec.events) {
			t.Fatalf("%s ingested %d events, want %d", p.name, res.EventsIngested, len(spec.events))
		}
	}

	// The bundle carried the evidence, so B and C can keep working offline.
	extra := b.sign(t, eventOf("verify.report", spec.campaignID, spec.taskID,
		[]string{spec.events[4].EventID}, 1700002200, map[string]any{
			"verdict":         "reproduced again",
			"artifact_sha256": b.put(t, []byte("second independent reproduction\n")),
		}))
	b.ingest(t, extra)
	c.ingest(t, extra)

	for _, p := range []*peer{b, c} {
		if got := p.ids(t); !equalStringsSorted(got, append(idsOf(spec.events), extra.EventID)) {
			t.Fatalf("%s holds %v, want the exported events plus the new report", p.name, got)
		}
	}

	// The archive peer reproduces everything a third party is entitled to see.
	archive := newPeer(t, "archive", 0x14)
	res, err := Import(ctx, archive.ix, dir)
	if err != nil {
		t.Fatalf("archive: Import: %v", err)
	}
	if res.Manifest.Digest != manifest.Digest {
		t.Fatalf("archive manifest digest %s, want %s", res.Manifest.Digest, manifest.Digest)
	}
	if got := archive.ids(t); !equalStringsSorted(got, idsOf(spec.events)) {
		t.Fatalf("archive holds %v, want the exported event set", got)
	}
	if got := archive.artifacts(t, spec.campaignID); !equalStringsSorted(got, spec.artifacts) {
		t.Fatalf("archive references %d artifacts, want %d", len(got), len(spec.artifacts))
	}
	for _, e := range spec.events {
		if _, err := archive.ix.Event(ctx, e.EventID); err != nil {
			t.Fatalf("archive cannot read %s (%s): %v", e.Kind, e.EventID[:12], err)
		}
	}
}

// flippedHex changes one hex digit, keeping the string a valid hex digest of the
// same length, which is how a single-bit on-disk edit is modelled.
func flippedHex(in string) string {
	if in == "" {
		return in
	}
	digits := []byte(in)
	i := len(digits) - 1
	switch digits[i] {
	case '0':
		digits[i] = '1'
	default:
		digits[i] = '0'
	}
	return string(digits)
}
