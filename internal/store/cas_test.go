// SPDX-License-Identifier: Apache-2.0

package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestCAS(t *testing.T) *CAS {
	t.Helper()
	c, err := NewCAS(t.TempDir())
	if err != nil {
		t.Fatalf("NewCAS: %v", err)
	}
	return c
}

func wantHashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestCASPutGetRoundtrip(t *testing.T) {
	c := newTestCAS(t)

	cases := [][]byte{
		[]byte(`{"a":1}`),
		[]byte(""),
		[]byte("hello world"),
		[]byte{0x00, 0x01, 0xfe, 0xff},
		[]byte(strings.Repeat("abundance", 10_000)),
	}

	for _, data := range cases {
		hash, err := c.Put(data)
		if err != nil {
			t.Fatalf("Put(%q): %v", trunc(data), err)
		}
		if hash != wantHashOf(data) {
			t.Fatalf("Put returned %s, want the sha256 of the bytes %s", hash, wantHashOf(data))
		}
		got, err := c.Get(hash)
		if err != nil {
			t.Fatalf("Get(%s): %v", hash, err)
		}
		if string(got) != string(data) {
			t.Fatalf("Get returned %q, want %q", trunc(got), trunc(data))
		}
		if !c.Has(hash) {
			t.Fatalf("Has(%s) = false after Put", hash)
		}
		if err := c.Verify(hash); err != nil {
			t.Fatalf("Verify(%s): %v", hash, err)
		}
		size, err := c.Size(hash)
		if err != nil {
			t.Fatalf("Size(%s): %v", hash, err)
		}
		if size != int64(len(data)) {
			t.Fatalf("Size(%s) = %d, want %d", hash, size, len(data))
		}
	}
}

// The address layout is <root>/sha256/<aa>/<hash> and nothing else is left in the
// shard directory after a Put.
func TestCASPathLayout(t *testing.T) {
	c := newTestCAS(t)
	data := []byte("layout probe")
	hash, err := c.Put(data)
	if err != nil {
		t.Fatal(err)
	}

	want := filepath.Join(c.Root(), "sha256", hash[:2], hash)
	got, err := c.Path(hash)
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if got != want {
		t.Fatalf("Path = %s, want %s", got, want)
	}
	info, err := os.Stat(want)
	if err != nil {
		t.Fatalf("artifact missing at %s: %v", want, err)
	}
	if info.Size() != int64(len(data)) {
		t.Fatalf("artifact size = %d, want %d", info.Size(), len(data))
	}

	entries, err := os.ReadDir(filepath.Dir(want))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != hash {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("shard directory contains %v, want only the artifact", names)
	}
}

// Put is idempotent: the same bytes return the same address without rewriting the
// artifact, and distinct bytes can never collide onto one address.
func TestCASPutIsIdempotent(t *testing.T) {
	c := newTestCAS(t)
	data := []byte("attempt log body")

	h1, err := c.Put(data)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := c.Put(data)
	if err != nil {
		t.Fatalf("second Put: %v", err)
	}
	if h1 != h2 {
		t.Fatalf("Put is not idempotent: %s then %s", h1, h2)
	}

	path, err := c.Path(h1)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put(data); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("re-Put rewrote the artifact")
	}

	other, err := c.Put([]byte("attempt log body "))
	if err != nil {
		t.Fatal(err)
	}
	if other == h1 {
		t.Fatal("different bytes produced the same address")
	}
	if !c.Has(h1) || !c.Has(other) {
		t.Fatal("both artifacts must be present")
	}
}

// Tamper detection: bytes changed on disk under an address must make Get, Verify
// and Put of the true content fail.
func TestCASDetectsTamperedArtifact(t *testing.T) {
	c := newTestCAS(t)
	original := []byte(`{"status":"passed","score":9000}`)
	hash, err := c.Put(original)
	if err != nil {
		t.Fatal(err)
	}
	path, err := c.Path(hash)
	if err != nil {
		t.Fatal(err)
	}

	tampered := []byte(`{"status":"passed","score":9999}`)
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := c.Get(hash); !errors.Is(err, ErrTampered) {
		t.Fatalf("Get after tamper: got %v, want ErrTampered", err)
	}
	if err := c.Verify(hash); !errors.Is(err, ErrTampered) {
		t.Fatalf("Verify after tamper: got %v, want ErrTampered", err)
	}
	// Has only reports presence, so it stays true: the store does not pretend a
	// tampered file is missing.
	if !c.Has(hash) {
		t.Fatal("Has should still report the tampered artifact as present")
	}
	// Re-Putting the honest content must not silently overwrite the tampered file.
	if _, err := c.Put(original); !errors.Is(err, ErrTampered) {
		t.Fatalf("Put of the true content over a tampered artifact: got %v, want ErrTampered", err)
	}

	// Appending a byte is a tamper too.
	if err := os.WriteFile(path, append(tampered, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(hash); !errors.Is(err, ErrTampered) {
		t.Fatalf("Get after append: got %v, want ErrTampered", err)
	}

	// Truncating to zero bytes is a tamper, not a miss.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(hash); !errors.Is(err, ErrTampered) {
		t.Fatalf("Get after truncation: got %v, want ErrTampered", err)
	}

	// The store keeps a corrupt artifact until a caller decides what to do with it,
	// and the corrupt bytes are what Get would have returned.
	if err := os.WriteFile(path, tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(hash); errors.Is(err, ErrNotFound) {
		t.Fatal("a corrupt artifact must not be reported as missing")
	}
}

func TestCASMissingArtifact(t *testing.T) {
	c := newTestCAS(t)
	missing := wantHashOf([]byte("never stored"))

	if _, err := c.Get(missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get of an absent artifact: got %v, want ErrNotFound", err)
	}
	if err := c.Verify(missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Verify of an absent artifact: got %v, want ErrNotFound", err)
	}
	if c.Has(missing) {
		t.Fatal("Has of an absent artifact = true")
	}
	if _, err := c.Size(missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Size of an absent artifact: got %v, want ErrNotFound", err)
	}
}

// A hostile address must never escape the store directory.
func TestCASRejectsInvalidAddresses(t *testing.T) {
	c := newTestCAS(t)
	bad := []string{
		"",
		"../../etc/passwd",
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
		strings.Repeat("A", 64),
		strings.Repeat("g", 64),
		"deadbeef",
		"ab/cdef",
		"ab" + strings.Repeat("0", 62) + "\x00",
	}
	for _, h := range bad {
		if _, err := c.Path(h); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("Path(%q): got %v, want ErrInvalidHash", trunc([]byte(h)), err)
		}
		if _, err := c.Get(h); !errors.Is(err, ErrInvalidHash) {
			t.Errorf("Get(%q): got %v, want ErrInvalidHash", trunc([]byte(h)), err)
		}
		if c.Has(h) {
			t.Errorf("Has(%q) = true for an invalid address", trunc([]byte(h)))
		}
	}

	if _, err := NewCAS(""); err == nil {
		t.Fatal("NewCAS(\"\") must fail")
	}
}

// Content stays addressable across a reopened store: the address is a property of
// the bytes, not of the process that stored them.
func TestCASSurvivesReopen(t *testing.T) {
	root := t.TempDir()
	c1, err := NewCAS(root)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("artifact written by the first process")
	hash, err := c1.Put(data)
	if err != nil {
		t.Fatal(err)
	}

	c2, err := NewCAS(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c2.Get(hash)
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if string(got) != string(data) {
		t.Fatalf("reopened store returned %q, want %q", trunc(got), trunc(data))
	}
	if h2, err := c2.Put(data); err != nil || h2 != hash {
		t.Fatalf("Put in the reopened store: %s %v, want %s nil", h2, err, hash)
	}
}

func TestHashMatchesCryptoSha256(t *testing.T) {
	for _, s := range []string{"", "a", "abundance"} {
		if got, want := Hash([]byte(s)), wantHashOf([]byte(s)); got != want {
			t.Errorf("Hash(%q) = %s, want %s", s, got, want)
		}
	}
}

func trunc(b []byte) string {
	if len(b) > 48 {
		return string(b[:48]) + "..."
	}
	return string(b)
}
