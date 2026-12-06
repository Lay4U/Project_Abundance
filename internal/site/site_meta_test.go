// SPDX-License-Identifier: Apache-2.0

package site

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/export"
	"github.com/project-abundance/abundance/protocol"
)

// unsignManifest rewrites the bundle's manifest as an unsigned one carrying the
// given artifact_meta, with its digest recomputed the way export does. The test
// bundles are signed, so the signature and author key are dropped first.
func unsignManifest(t *testing.T, bundle string, meta map[string]any) {
	t.Helper()
	path := filepath.Join(bundle, export.ManifestFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		t.Fatal(err)
	}
	delete(obj, "signature")
	delete(obj, "author_key")
	delete(obj, "digest")
	if meta != nil {
		obj["artifact_meta"] = meta
	}
	body, err := protocol.Canonical(obj)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	obj["digest"] = hex.EncodeToString(sum[:])
	out, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fileRecordByHash(t *testing.T, doc ArtifactsDoc, hash string) FileRecord {
	t.Helper()
	for _, f := range doc.Files {
		if f.SHA256 == hash {
			return f
		}
	}
	t.Fatalf("no artifacts.json record for %s", hash)
	return FileRecord{}
}

func TestArtifactTypeComesFromManifestWhenAllowed(t *testing.T) {
	bundle := makeBundleWith(t, "typed", testPayloads)
	h0 := hashOfPayload(0)
	h1 := hashOfPayload(1)
	unsignManifest(t, bundle, map[string]any{
		h0: map[string]any{"mime": "image/png", "license": "CC-BY-4.0"},
		h1: map[string]any{"mime": "text/plain"},
	})
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err != nil {
		t.Fatalf("Build: %v", err)
	}
	doc := readArtifactsDoc(t, out)
	r0 := fileRecordByHash(t, doc, h0)
	if r0.DeclaredMIME != "image/png" || r0.License == nil || *r0.License != "CC-BY-4.0" {
		t.Fatalf("artifact 0 record = %+v, want image/png and CC-BY-4.0", r0)
	}
	r1 := fileRecordByHash(t, doc, h1)
	if r1.DeclaredMIME != "text/plain" || r1.License != nil {
		t.Fatalf("artifact 1 record = %+v, want text/plain and null license", r1)
	}
	page, err := os.ReadFile(filepath.Join(out, IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "CC-BY-4.0") {
		t.Fatal("index.html does not show the recorded license")
	}
}

func TestArtifactTypeDefaultsWhenTheManifestRecordsNone(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	unsignManifest(t, bundle, nil)
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, f := range readArtifactsDoc(t, out).Files {
		if f.Kind != kindArtifact {
			continue
		}
		if f.DeclaredMIME != "application/octet-stream" || f.License != nil {
			t.Fatalf("record %s = %+v, want application/octet-stream and null license", f.Path, f)
		}
	}
}

func TestArtifactMetadataOutsideTheAllowlistIsRefused(t *testing.T) {
	cases := []struct {
		name string
		meta map[string]any
		want error
	}{
		{
			name: "html is not an allowed type",
			meta: map[string]any{hashOfPayload(0): map[string]any{"mime": "text/html"}},
			want: ErrMIMENotAllowed,
		},
		{
			name: "script type is not an allowed type",
			meta: map[string]any{hashOfPayload(0): map[string]any{"mime": "application/javascript"}},
			want: ErrMIMENotAllowed,
		},
		{
			name: "unvetted license",
			meta: map[string]any{hashOfPayload(1): map[string]any{"license": "Proprietary-Internal"}},
			want: ErrLicenseNotAllowed,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bundle := makeBundleWith(t, "refused", testPayloads)
			unsignManifest(t, bundle, c.meta)
			out := filepath.Join(t.TempDir(), "site")
			if err := Build(bundle, out); !errors.Is(err, c.want) {
				t.Fatalf("Build = %v, want %v", err, c.want)
			}
			assertNoOutput(t, out)
		})
	}
}

func TestArtifactMetadataNamingAnUnlistedArtifactIsRefused(t *testing.T) {
	bundle := makeBundleWith(t, "stray", testPayloads)
	unsignManifest(t, bundle, map[string]any{
		strings.Repeat("b", 64): map[string]any{"mime": "image/png"},
	})
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); !errors.Is(err, export.ErrManifest) {
		t.Fatalf("Build = %v, want export.ErrManifest", err)
	}
	assertNoOutput(t, out)
}

func TestBuildHonoursAZipLimitOption(t *testing.T) {
	bundle := makeBundle(t, "limited")
	zipPath := filepath.Join(t.TempDir(), "limited.zip")
	if err := export.ZipDir(bundle, zipPath); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	err := BuildWithOptions(zipPath, out, Options{ZipLimits: export.ZipLimits{MaxEntries: 1}})
	if !errors.Is(err, export.ErrTooManyEntries) {
		t.Fatalf("BuildWithOptions = %v, want export.ErrTooManyEntries", err)
	}
	assertNoOutput(t, out)
}

// hashOfPayload returns the sha256 of testPayloads[i], the name the bundle
// stores it under.
func hashOfPayload(i int) string {
	sum := sha256.Sum256(testPayloads[i])
	return hex.EncodeToString(sum[:])
}
