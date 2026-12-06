// SPDX-License-Identifier: Apache-2.0

package site

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/export"
	"github.com/project-abundance/abundance/internal/store"
)

var testPayloads = [][]byte{
	[]byte("public input row\n"),
	[]byte("independent report\n"),
}

// readArtifactsDoc decodes artifacts.json from the output directory.
func readArtifactsDoc(t *testing.T, out string) ArtifactsDoc {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(out, ArtifactsIndexFile))
	if err != nil {
		t.Fatalf("reading %s: %v", ArtifactsIndexFile, err)
	}
	var doc ArtifactsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("decoding %s: %v", ArtifactsIndexFile, err)
	}
	return doc
}

func assertNoOutput(t *testing.T, out string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(out, IndexFile)); err == nil {
		t.Fatal("refused build still wrote index.html")
	}
	if _, err := os.Stat(filepath.Join(out, ArtifactsOutDir)); err == nil {
		entries, _ := os.ReadDir(filepath.Join(out, ArtifactsOutDir))
		if len(entries) > 0 {
			t.Fatalf("refused build still copied %d artifacts", len(entries))
		}
	}
}

func TestBuildCopiesEveryArtifactAtItsHashPath(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err != nil {
		t.Fatalf("Build: %v", err)
	}
	doc := readArtifactsDoc(t, out)
	var artifactsSeen int
	for _, f := range doc.Files {
		if f.Kind != kindArtifact {
			continue
		}
		artifactsSeen++
		if !strings.HasPrefix(f.Path, ArtifactsOutDir+"/") {
			t.Fatalf("artifact path %q is not under %s", f.Path, ArtifactsOutDir)
		}
		data, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(f.Path)))
		if err != nil {
			t.Fatalf("artifact %s not copied: %v", f.Path, err)
		}
		if got := store.Hash(data); got != f.SHA256 || f.SHA256 != strings.TrimPrefix(f.Path, ArtifactsOutDir+"/") {
			t.Fatalf("artifact %s: hash %s, recorded %s", f.Path, got, f.SHA256)
		}
		if int64(len(data)) != f.SizeBytes {
			t.Fatalf("artifact %s: %d bytes, recorded %d", f.Path, len(data), f.SizeBytes)
		}
		if f.License != nil {
			t.Fatalf("artifact %s has a license, but the bundle records none", f.Path)
		}
	}
	if artifactsSeen != len(testPayloads) {
		t.Fatalf("artifacts.json lists %d artifacts, want %d", artifactsSeen, len(testPayloads))
	}
	page, err := os.ReadFile(filepath.Join(out, IndexFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range doc.Files {
		if !strings.Contains(string(page), `href="`+f.Path+`"`) {
			t.Fatalf("index.html does not link %s", f.Path)
		}
	}
}

func TestBuildRefusesTamperedArtifactAndWritesNothing(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	victim := filepath.Join(bundle, export.ArtifactsDir, store.Hash(testPayloads[0]))
	if err := os.WriteFile(victim, []byte("swapped bytes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err == nil {
		t.Fatal("Build accepted a tampered artifact")
	}
	assertNoOutput(t, out)
	if _, err := os.Stat(filepath.Join(out, ArtifactsIndexFile)); err == nil {
		t.Fatal("tampered build wrote artifacts.json")
	}
}

func TestBuildRefusesForeignFileInBundle(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	if err := os.WriteFile(filepath.Join(bundle, "api-token"), []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err == nil {
		t.Fatal("Build accepted a bundle with a file the manifest does not list")
	}
	assertNoOutput(t, out)
}

func TestBuildRefusesOversizeArtifactAndWritesNothing(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 100)
	bundle := makeBundleWith(t, "plain", [][]byte{[]byte("small\n"), big})
	out := filepath.Join(t.TempDir(), "site")
	if err := BuildWithOptions(bundle, out, Options{MaxFileBytes: 50}); err == nil {
		t.Fatal("Build accepted an artifact above the size cap")
	}
	assertNoOutput(t, out)
}

func TestBuildAcceptsArtifactAtExactlyTheCap(t *testing.T) {
	data := bytes.Repeat([]byte("y"), 64)
	bundle := makeBundleWith(t, "plain", [][]byte{data})
	out := filepath.Join(t.TempDir(), "site")
	if err := BuildWithOptions(bundle, out, Options{MaxFileBytes: 64}); err != nil {
		t.Fatalf("artifact at the cap was refused: %v", err)
	}
}

func TestBuildRefusesSymlinkedArtifact(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	hash := store.Hash(testPayloads[1])
	artifact := filepath.Join(bundle, export.ArtifactsDir, hash)
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, testPayloads[1], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, artifact); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks need privilege on this Windows host: %v", err)
		}
		t.Fatalf("creating symlink on %s: %v", runtime.GOOS, err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(bundle, out); err == nil {
		t.Fatal("Build followed a symlinked artifact")
	}
	assertNoOutput(t, out)
}

func TestHashAndMIMEValidation(t *testing.T) {
	valid := store.Hash([]byte("x"))
	cases := []struct {
		name string
		in   string
		ok   bool
	}{
		{"valid lowercase sha256", valid, true},
		{"traversal", "../" + valid, false},
		{"absolute", "/etc/passwd", false},
		{"backslash traversal", "..\\" + valid, false},
		{"uppercase hex", strings.ToUpper(valid), false},
		{"too short", valid[:63], false},
		{"extra suffix", valid + "/x", false},
		{"empty", "", false},
	}
	for _, c := range cases {
		if got := validHash(c.in); got != c.ok {
			t.Errorf("%s: validHash(%q) = %t, want %t", c.name, c.in, got, c.ok)
		}
	}
	if !mimeAllowed("image/png") || mimeAllowed("text/html") || mimeAllowed("image/svg+xml") {
		t.Fatal("MIME allowlist admits a browser-rendered type or rejects an allowed one")
	}
}

func TestBundleZipIsCopiedAndHashed(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := export.ZipDir(bundle, zipPath); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(zipPath, out); err != nil {
		t.Fatalf("Build(zip): %v", err)
	}
	raw, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := os.ReadFile(filepath.Join(out, BundleZipFile))
	if err != nil {
		t.Fatalf("bundle zip not copied: %v", err)
	}
	if !bytes.Equal(raw, copied) {
		t.Fatal("copied bundle zip differs from the input")
	}
	found := false
	for _, f := range readArtifactsDoc(t, out).Files {
		if f.Kind == kindBundleZip {
			found = f.SHA256 == store.Hash(raw) && f.Path == BundleZipFile
		}
	}
	if !found {
		t.Fatal("artifacts.json does not list the bundle zip with its hash")
	}
}

func TestOutputContainsOnlyAllowedFiles(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := export.ZipDir(bundle, zipPath); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(zipPath, out); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		IndexFile: true, EventsFile: true, ManifestFile: true,
		ArtifactsIndexFile: true, BundleZipFile: true,
	}
	for _, p := range testPayloads {
		allowed[ArtifactsOutDir+"/"+store.Hash(p)] = true
	}
	err := filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(out, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !allowed[rel] {
			t.Errorf("unexpected file in site output: %s", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRejectsNegativeCap(t *testing.T) {
	bundle := makeBundleWith(t, "plain", nil)
	if err := BuildWithOptions(bundle, filepath.Join(t.TempDir(), "site"), Options{MaxFileBytes: -1}); err == nil {
		t.Fatal("negative cap accepted")
	}
}

// TestServedArtifactsMatchTheirHashOverLoopback serves the generated directory
// with no credentials and checks every listed artifact by its sha256 name.
func TestServedArtifactsMatchTheirHashOverLoopback(t *testing.T) {
	bundle := makeBundleWith(t, "plain", testPayloads)
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := export.ZipDir(bundle, zipPath); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site")
	if err := Build(zipPath, out); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.FileServer(http.Dir(out)))
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	defer srv.Close()

	for _, f := range readArtifactsDoc(t, out).Files {
		resp, err := http.Get(srv.URL + "/" + f.Path)
		if err != nil {
			t.Fatalf("GET %s: %v", f.Path, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", f.Path, resp.StatusCode)
		}
		if got := store.Hash(body); got != f.SHA256 {
			t.Fatalf("GET %s: sha256 %s, want %s", f.Path, got, f.SHA256)
		}
	}
}
