// SPDX-License-Identifier: Apache-2.0

package site

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/export"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

// campaignID must be a sha256 reference, as the protocol requires.
var campaignID = protocol.Ref(store.Hash([]byte("camp-1")))

// makeBundle exports one signed campaign whose title contains markup, so the
// rendering test can check escaping. It returns the bundle directory.
func makeBundle(t *testing.T, title string) string {
	t.Helper()
	return makeBundleWith(t, title, nil)
}

// makeBundleWith is makeBundle plus artifacts: each payload is stored in the
// local CAS and referenced by the campaign event, so the export carries it.
func makeBundleWith(t *testing.T, title string, payloads [][]byte) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenIndex(ctx, filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	_, priv, _ := testkeys.Deterministic(7)
	hashes := make([]string, 0, len(payloads))
	for _, data := range payloads {
		h, err := cas.Put(data)
		if err != nil {
			t.Fatal(err)
		}
		hashes = append(hashes, h)
	}
	payload := map[string]any{"title": title}
	if len(hashes) > 0 {
		payload["artifact_hashes"] = hashes
	}
	e := &protocol.Event{
		Kind:       protocol.KindCampaignCreate,
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: campaignID,
		CreatedAt:  protocol.Timestamp(time.Unix(1_700_000_000, 0).UTC()),
		Payload:    payload,
	}
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ix.Ingest(ctx, signed); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(dir, "bundle")
	if _, err := export.Export(ctx, ix, bundle, campaignID, priv); err != nil {
		t.Fatal(err)
	}
	return bundle
}

func TestBuildRendersVerifiedBundleWithEscapedValues(t *testing.T) {
	bundle := makeBundle(t, "<script>alert(1)</script>")
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err != nil {
		t.Fatalf("Build: %v", err)
	}
	page, err := os.ReadFile(filepath.Join(out, IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(page), "<script>") {
		t.Fatal("index.html contains a raw script tag from the bundle")
	}
	if !strings.Contains(string(page), "Content-Security-Policy") {
		t.Fatal("index.html has no CSP meta tag")
	}
	for _, name := range []string{EventsFile, ManifestFile} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
}

func TestBuildWritesNothingForATamperedBundle(t *testing.T) {
	bundle := makeBundle(t, "plain")
	path := filepath.Join(bundle, export.EventsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0x01
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err == nil {
		t.Fatal("Build accepted a tampered bundle")
	}
	if _, err := os.Stat(filepath.Join(out, IndexFile)); err == nil {
		t.Fatal("a tampered bundle still produced index.html")
	}
}

func TestBuildAcceptsZipAndRefusesZipWithForeignMember(t *testing.T) {
	bundle := makeBundle(t, "plain")
	good := filepath.Join(t.TempDir(), "good.zip")
	if err := export.ZipDir(bundle, good); err != nil {
		t.Fatal(err)
	}
	if err := Build(good, filepath.Join(t.TempDir(), "site")); err != nil {
		t.Fatalf("Build(zip): %v", err)
	}

	bad := filepath.Join(t.TempDir(), "bad.zip")
	f, err := os.Create(bad)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("x"))
	_ = zw.Close()
	_ = f.Close()
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bad, out); err == nil {
		t.Fatal("Build accepted a zip with a path-traversal member")
	}
	if _, err := os.Stat(filepath.Join(out, IndexFile)); err == nil {
		t.Fatal("refused zip still produced a site")
	}
}
