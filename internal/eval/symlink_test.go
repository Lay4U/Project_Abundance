// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// symlinkOrSkip creates a symlink or skips the test when the OS refuses it
// (Windows without Developer Mode or the symlink privilege).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink on this host (no privilege): %v", err)
	}
}

func TestLoadSubmissionsRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "origin.json"), []byte(`{"schema":"`+OriginSchema+`","origin":"fixture","note":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, outside, filepath.Join(dir, "leak.txt"))
	_, err := LoadSubmissions(dir)
	if !errors.Is(err, ErrSchema) {
		t.Fatalf("err = %v, want ErrSchema for a symlink entry", err)
	}
}

func TestWriteBundleIndexRefusesSymlink(t *testing.T) {
	out := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(out, "submissions"), 0o750); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, outside, filepath.Join(out, "submissions", "leak.txt"))
	if err := writeBundleIndex(out); err == nil {
		t.Fatal("writeBundleIndex indexed a symlink")
	}
}

func TestWriteBundleIndexRegularFiles(t *testing.T) {
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "report.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(out, "submissions"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "submissions", "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeBundleIndex(out); err != nil {
		t.Fatal(err)
	}
}
