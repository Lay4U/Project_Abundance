// SPDX-License-Identifier: Apache-2.0

package export

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeZip(t *testing.T, members map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range members {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnzipBundleRefusesAnythingThatIsNotABundleMember(t *testing.T) {
	hash := strings.Repeat("a", 64)
	refused := []string{
		"../escape.txt",
		"/abs.txt",
		"artifacts/../../escape",
		"artifacts/notahash",
		"artifacts/" + strings.Repeat("A", 64),
		"other.txt",
		"dir\\file.txt",
	}
	for _, name := range refused {
		dst := t.TempDir()
		zipPath := writeZip(t, map[string]string{name: "x"})
		if err := UnzipBundle(zipPath, dst); err == nil {
			t.Errorf("UnzipBundle accepted member %q", name)
		}
	}
	dst := t.TempDir()
	zipPath := writeZip(t, map[string]string{
		ManifestFile:              "{}",
		EventsFile:                "",
		ArtifactsDir + "/" + hash: "x",
	})
	if err := UnzipBundle(zipPath, dst); err != nil {
		t.Fatalf("UnzipBundle refused a valid member set: %v", err)
	}
}
