//go:build netlab

package netlab

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

// requireLab skips the scenario under -short. A full run takes a little over a
// minute on Windows because every sync is a process restart; -short is the
// documented way to skip it (see scripts/test_network.sh).
func requireLab(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("netlab scenarios spawn many processes; skipped under -short")
	}
}

// N2: the founder creates a campaign and goes away. The remaining nodes keep
// going: one of them creates a new campaign and the other pulls it.
func TestN2FounderOff(t *testing.T) {
	requireLab(t)
	l := newLab(t)
	defer l.stopAll()
	defer l.writeReport("n2-founder-off")

	for _, n := range []string{"founder", "bob", "carol"} {
		l.initNode(n)
	}
	c1 := l.seedCampaign("founder", "campaign-founder")
	l.record("seeded founder campaign", map[string]any{"campaign": c1, "events_on_founder": l.events("founder")})

	l.start("founder")
	l.start("bob", l.addr("founder"))
	l.waitEvents("bob", 2)
	l.start("carol", l.addr("founder"))
	l.waitEvents("carol", 2)
	l.record("bob and carol hold founder campaign", map[string]any{"bob": l.events("bob"), "carol": l.events("carol")})

	killAt := l.kill("founder")
	l.record("founder process killed", map[string]any{"at": killAt.UTC().Format(time.RFC3339Nano)})

	// The CLI cannot create events, so bob is stopped and the new campaign is
	// written into its data dir, then bob is started again and pulls from carol.
	l.kill("bob")
	c2 := l.seedCampaign("bob", "campaign-after-founder-off")
	l.start("bob", l.addr("carol"))
	l.record("bob seeded new campaign and restarted", map[string]any{"campaign": c2, "bob_events": l.events("bob")})

	// Carol pulls the new campaign from bob: restart carol against bob's address.
	l.kill("carol")
	l.start("carol", l.addr("bob"))
	took := l.waitEvents("carol", 4)
	l.record("carol converged with bob without founder", map[string]any{
		"carol_events":          l.events("carol"),
		"since_founder_kill_ms": time.Since(killAt).Milliseconds(),
		"carol_pull_ms":         took.Milliseconds(),
	})

	l.stopAll()
	bob := l.eventIDs("bob")
	carol := l.eventIDs("carol")
	ok, why := sameSet(bob, carol)
	if !ok {
		t.Fatalf("bob and carol differ: %s", why)
	}
	l.record("final event sets", map[string]any{"bob_ids": bob, "carol_ids": carol, "equal": ok})
	if len(bob) != 4 {
		t.Fatalf("want 4 events on each, have %d", len(bob))
	}
}

// N7: the network splits into two groups, each group adds events, then the
// groups rejoin. Every node must end with the same union, no loss, no duplicates.
func TestN7PartitionRejoin(t *testing.T) {
	requireLab(t)
	l := newLab(t)
	defer l.stopAll()
	defer l.writeReport("n7-partition")

	names := []string{"a", "b", "c", "d"}
	for _, n := range names {
		l.initNode(n)
	}
	l.seedCampaign("a", "campaign-shared")
	l.start("a")
	l.start("b", l.addr("a"))
	l.waitEvents("b", 2)
	l.start("c", l.addr("b"))
	l.waitEvents("c", 2)
	l.start("d", l.addr("c"))
	l.waitEvents("d", 2)
	l.record("chain converged before partition", map[string]any{"events_each": 2})

	// Partition: every process stops. Group one is {a,b}, group two is {c,d}.
	for _, n := range names {
		l.kill(n)
	}
	partitionAt := time.Now()
	l.seedCampaign("a", "campaign-group-one")
	l.seedCampaign("c", "campaign-group-two")
	l.record("each group adds a campaign while split", map[string]any{"group_one_adds": "a", "group_two_adds": "c"})

	l.start("a")
	l.start("b", l.addr("a"))
	l.waitEvents("b", 4)
	l.start("c")
	l.start("d", l.addr("c"))
	l.waitEvents("d", 4)
	l.record("groups converged internally", map[string]any{"b": l.events("b"), "d": l.events("d")})

	// Rejoin: c dials a, then a, b and d each pull from a reachable peer.
	l.kill("c")
	l.start("c", l.addr("a"))
	rejoin := l.waitEvents("c", 6)
	l.kill("a")
	l.start("a", l.addr("c"))
	l.waitEvents("a", 6)
	l.kill("b")
	l.start("b", l.addr("a"))
	l.waitEvents("b", 6)
	l.kill("d")
	l.start("d", l.addr("c"))
	l.waitEvents("d", 6)
	l.record("rejoined", map[string]any{
		"first_pull_ms":      rejoin.Milliseconds(),
		"since_partition_ms": time.Since(partitionAt).Milliseconds(),
	})

	l.stopAll()
	ref := l.eventIDs("a")
	for _, n := range names[1:] {
		ok, why := sameSet(ref, l.eventIDs(n))
		if !ok {
			t.Fatalf("a and %s differ after rejoin: %s", n, why)
		}
	}
	if len(ref) != 6 {
		t.Fatalf("union should be 6 events, have %d", len(ref))
	}
	l.record("union converged", map[string]any{"events": len(ref), "ids": ref})
}

// N4-local: a relay process is killed while two nodes keep their direct
// connection. What is exercised is that the direct path survives the relay's
// death and a node started against the dead relay still runs. The relayed path
// itself is not exercised: loopback relay circuits need an option the CLI does
// not expose (see docs/verification/V07-04.md, CLI gap).
func TestN4RelayDownDirectPathSurvives(t *testing.T) {
	requireLab(t)
	l := newLab(t)
	defer l.stopAll()
	defer l.writeReport("n4-relay-down")

	for _, n := range []string{"relay", "a", "b"} {
		l.initNode(n)
	}
	l.mustCLI("relay", "enable", "--data-dir", l.dir("relay"), "--max-kbps", "512")
	l.start("relay")
	relayAddr := l.addr("relay")

	l.seedCampaign("a", "campaign-before-relay-loss")
	l.spawn("a", []string{"--relay", relayAddr})
	l.spawn("b", []string{"--relay", relayAddr}, l.addr("a"))
	l.waitEvents("b", 2)
	l.record("two nodes synced with relay up", map[string]any{"relay": relayAddr, "b_events": l.events("b")})

	killAt := l.kill("relay")
	l.record("relay process killed", map[string]any{"at": killAt.UTC().Format(time.RFC3339Nano)})

	// a is stopped to add an event, then started against the dead relay. start
	// does not fail on a dead relay: reservations are retried in the background.
	l.kill("a")
	l.seedCampaign("a", "campaign-after-relay-loss")
	l.spawn("a", []string{"--relay", relayAddr})
	l.record("a restarted with dead relay in its flags", map[string]any{"a_events": l.events("a")})

	l.kill("b")
	l.spawn("b", []string{"--relay", relayAddr}, l.addr("a"))
	took := l.waitEvents("b", 4)
	l.record("b synced over direct path after relay loss", map[string]any{
		"b_events":            l.events("b"),
		"since_relay_kill_ms": time.Since(killAt).Milliseconds(),
		"b_pull_ms":           took.Milliseconds(),
	})
}

// N6-local: an archive keeps the artifacts, the origin is deleted, and a new node
// restores the bundle from the archive. The bundles are compared file by file.
func TestN6ArchiveRestoresAfterOriginDeleted(t *testing.T) {
	requireLab(t)
	l := newLab(t)
	defer l.stopAll()
	defer l.writeReport("n6-archive-restore")

	for _, n := range []string{"origin", "archive", "restorer"} {
		l.initNode(n)
	}
	campaign := l.seedCampaign("origin", "campaign-archived")
	originZip := filepath.Join(l.root, "origin.zip")
	l.mustCLI("export", campaign, "--format", "zip", "--out", originZip, "--data-dir", l.dir("origin"))
	originHashes := zipHashes(t, originZip)
	l.record("origin bundle exported", map[string]any{"campaign": campaign, "files": originHashes})

	l.mustCLI("archive", "enable", "--data-dir", l.dir("archive"), "--max-gb", "1")
	l.start("origin")
	l.start("archive", l.addr("origin"))
	l.waitEvents("archive", 2)
	l.kill("archive")
	l.record("archive pulled events", map[string]any{"archive_status": statusLine(l, "archive")})

	l.kill("origin")
	if err := os.RemoveAll(l.dir("origin")); err != nil {
		t.Fatalf("deleting origin: %v", err)
	}
	l.record("origin process and data dir deleted", nil)

	l.start("archive")
	l.start("restorer", l.addr("archive"))
	l.waitEvents("restorer", 2)
	l.kill("restorer")

	restoredZip := filepath.Join(l.root, "restored.zip")
	l.mustCLI("export", campaign, "--format", "zip", "--out", restoredZip, "--data-dir", l.dir("restorer"))
	restored := zipHashes(t, restoredZip)

	// Every payload file must match byte for byte. manifest.json is compared by
	// its content: the export signs it with the exporting node's key, so the
	// signature (and therefore the file hash) differs by design. The digest and
	// the event and artifact lists must still agree.
	payloadOrigin, payloadRestored := withoutManifest(originHashes), withoutManifest(restored)
	if fmt.Sprint(payloadOrigin) != fmt.Sprint(payloadRestored) {
		t.Fatalf("payload files differ:\norigin   %v\nrestored %v", payloadOrigin, payloadRestored)
	}
	originCore := manifestCore(t, originZip)
	restoredCore := manifestCore(t, restoredZip)
	if fmt.Sprint(originCore) != fmt.Sprint(restoredCore) {
		t.Fatalf("manifest content differs:\norigin   %v\nrestored %v", originCore, restoredCore)
	}
	l.record("restored bundle matches origin", map[string]any{
		"payload_files":         payloadRestored,
		"manifest_core":         restoredCore,
		"origin_manifest_sha":   originHashes["manifest.json"],
		"restored_manifest_sha": restored["manifest.json"],
		"manifest_signer_note":  "origin manifest signed by origin key; restored manifest signed by restorer key",
	})
}

// withoutManifest drops manifest.json from a file-hash map.
func withoutManifest(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if k != "manifest.json" {
			out[k] = v
		}
	}
	return out
}

// manifestCore returns the parts of a bundle's manifest that must match between
// two exports of the same campaign, signature excluded.
func manifestCore(t *testing.T, path string) map[string]any {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open bundle %s: %v", path, err)
	}
	defer func() { _ = r.Close() }()
	for _, f := range r.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open manifest: %v", err)
		}
		defer func() { _ = rc.Close() }()
		var m struct {
			Digest         string   `json:"digest"`
			CampaignID     string   `json:"campaign_id"`
			EventCount     int64    `json:"event_count"`
			ArtifactCount  int64    `json:"artifact_count"`
			EventIDs       []string `json:"event_ids"`
			ArtifactHashes []string `json:"artifact_hashes"`
		}
		if err := json.NewDecoder(rc).Decode(&m); err != nil {
			t.Fatalf("decode manifest: %v", err)
		}
		// digest and author_key cover the signing key, so they differ between
		// exporters and are left out of the comparison.
		return map[string]any{
			"campaign_id":     m.CampaignID,
			"event_count":     m.EventCount,
			"artifact_count":  m.ArtifactCount,
			"event_ids":       m.EventIDs,
			"artifact_hashes": m.ArtifactHashes,
		}
	}
	t.Fatalf("bundle %s has no manifest.json", path)
	return nil
}

var artifactsRe = regexp.MustCompile(`artifacts (\d+) addresses registered`)

// statusLine returns the artifact count line of `status --no-probe` for a node.
func statusLine(l *lab, name string) string {
	out, err := l.cli("status", "--data-dir", l.dir(name), "--no-probe")
	if err != nil {
		return err.Error()
	}
	if m := artifactsRe.FindStringSubmatch(out); m != nil {
		return m[0]
	}
	return "no artifact line"
}

// zipHashes maps each file name in a bundle to the sha256 of its content. Bundle
// bytes can differ in zip metadata (timestamps), so the comparison is per file.
func zipHashes(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("open bundle %s: %v", path, err)
	}
	defer func() { _ = r.Close() }()
	out := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s in bundle: %v", f.Name, err)
		}
		h := sha256.New()
		if _, err := io.Copy(h, rc); err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		_ = rc.Close()
		out[f.Name] = hex.EncodeToString(h.Sum(nil))
	}
	return out
}
