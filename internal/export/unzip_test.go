// SPDX-License-Identifier: Apache-2.0

package export

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// zipEntry describes one member for buildZipEntries. mode, when non-zero, is
// the unix file mode recorded in the header (symlink, pipe, directory, ...).
// declared, when non-negative, overrides the uncompressed size in the header.
type zipEntry struct {
	name     string
	body     []byte
	mode     fs.FileMode
	declared int64 // -1 means the true length
	stored   bool  // write the body uncompressed (Store) instead of Deflate
}

func entry(name string, body string) zipEntry {
	return zipEntry{name: name, body: []byte(body), declared: -1}
}

// buildZipEntries writes entries in order. Entries with a lying declared size are
// written raw, so the header is exactly what the test states.
func buildZipEntries(t *testing.T, entries []zipEntry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		if e.declared >= 0 {
			hdr := &zip.FileHeader{
				Name:               e.name,
				Method:             zip.Store,
				CRC32:              crc32.ChecksumIEEE(e.body),
				CompressedSize64:   uint64(len(e.body)),
				UncompressedSize64: uint64(e.declared),
			}
			w, err := zw.CreateRaw(hdr)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(e.body); err != nil {
				t.Fatal(err)
			}
			continue
		}
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.stored {
			hdr.Method = zip.Store
		}
		if e.mode != 0 {
			hdr.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e.body); err != nil {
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

var testHash = strings.Repeat("a", 64)

func TestUnzipRefusesWithNamedErrors(t *testing.T) {
	big := bytes.Repeat([]byte{0}, 2<<20) // 2 MiB of zeros: ratio ~ 1000:1 when deflated
	tight := ZipLimits{MaxEntryBytes: 1024, MaxTotalBytes: 1500, MaxEntries: 2}
	cases := []struct {
		name   string
		limits ZipLimits
		make   func(t *testing.T) string
		want   error
	}{
		{
			name:   "entry count over the limit",
			limits: ZipLimits{MaxEntries: 2},
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{
					entry(ManifestFile, "{}"), entry(EventsFile, ""), entry(ArtifactsDir+"/"+testHash, "x"),
				})
			},
			want: ErrTooManyEntries,
		},
		{
			name:   "entry declares more than the per-entry limit",
			limits: tight,
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{entry(ManifestFile, strings.Repeat("m", 2048))})
			},
			want: ErrEntryTooLarge,
		},
		{
			name:   "header understates the size; the bytes are larger than the entry limit",
			limits: tight,
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{{
					name: ManifestFile, body: bytes.Repeat([]byte("m"), 4096), declared: 10,
				}})
			},
			want: ErrSizeMismatch,
		},
		{
			name:   "header understates the size; the bytes are within limits",
			limits: tight,
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{{
					name: ManifestFile, body: []byte("0123456789abcdef"), declared: 4,
				}})
			},
			want: ErrSizeMismatch,
		},
		{
			name:   "header overstates the size; the bytes are shorter (size mismatch)",
			limits: tight,
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{{
					name: ManifestFile, body: []byte("short"), declared: 900,
				}})
			},
			want: ErrSizeMismatch,
		},
		{
			name:   "total declared size over the total limit",
			limits: tight,
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{
					{name: ManifestFile, body: bytes.Repeat([]byte("m"), 1000), stored: true, declared: -1},
					{name: EventsFile, body: bytes.Repeat([]byte("e"), 1000), stored: true, declared: -1},
				})
			},
			want: ErrTotalTooLarge,
		},
		{
			name:   "zip bomb: 2 MiB of zeros in a few kilobytes",
			limits: ZipLimits{},
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{{name: ArtifactsDir + "/" + testHash, body: big, declared: -1}})
			},
			want: ErrCompressionRatio,
		},
		{
			name:   "zip bomb: ratio limit lowered, still refused",
			limits: ZipLimits{MaxRatio: 10, RatioMinBytes: 1},
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{entry(ManifestFile, strings.Repeat("ab", 4096))})
			},
			want: ErrCompressionRatio,
		},
		{
			name:   "entry nested deeper than the limit",
			limits: ZipLimits{},
			make: func(t *testing.T) string {
				return buildZipEntries(t, []zipEntry{entry("artifacts/x/y/"+testHash, "x")})
			},
			want: ErrNestingTooDeep,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			zipPath := c.make(t)
			dst := t.TempDir()
			err := UnzipBundleWithLimits(zipPath, dst, c.limits)
			if !errors.Is(err, c.want) {
				t.Fatalf("UnzipBundleWithLimits = %v, want %v", err, c.want)
			}
			assertNothingExtracted(t, dst)
		})
	}
}

// assertNothingExtracted checks the refusal left no entries behind (for the
// streaming path an entry may have been created and must be removed).
func assertNothingExtracted(t *testing.T, dst string) {
	t.Helper()
	var names []string
	_ = filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, p)
		}
		return nil
	})
	if len(names) != 0 {
		t.Fatalf("refused import left files behind: %v", names)
	}
}

func TestUnzipRefusesUnsafeNames(t *testing.T) {
	names := []string{
		"../escape.txt",
		"artifacts/../../escape",
		"a/../../escape",
		"/abs.txt",
		"C:/windows/x",
		"C:x",
		"d:\\temp\\x",
		"artifacts\\" + testHash,
		"..\\escape.txt",
		"manifest.json\\..\\x",
		"artifacts//" + testHash,
		"artifacts/./" + testHash,
		"./manifest.json",
		"other.txt",
		"artifacts/" + strings.Repeat("A", 64),
		"artifacts/" + testHash[:63],
		"nul\x00.txt",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			zipPath := buildZipEntries(t, []zipEntry{entry(name, "x")})
			dst := t.TempDir()
			err := UnzipBundle(zipPath, dst)
			if !errors.Is(err, ErrUnsafePath) {
				t.Fatalf("UnzipBundle(%q) = %v, want ErrUnsafePath", name, err)
			}
			assertNothingExtracted(t, dst)
		})
	}
}

func TestUnzipRefusesDuplicateEntriesIncludingCaseFolded(t *testing.T) {
	cases := map[string][]zipEntry{
		"exact duplicate": {
			entry(ManifestFile, "{}"), entry(ManifestFile, "{}"),
		},
		"case-folded duplicate of an artifact": {
			entry(ArtifactsDir+"/"+testHash, "x"),
			entry(ArtifactsDir+"/"+strings.ToUpper(testHash), "y"),
		},
		"case-folded duplicate of the manifest": {
			entry(ManifestFile, "{}"), entry("MANIFEST.json", "{}"),
		},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			zipPath := buildZipEntries(t, entries)
			dst := t.TempDir()
			if err := UnzipBundle(zipPath, dst); !errors.Is(err, ErrDuplicateEntry) {
				t.Fatalf("UnzipBundle = %v, want ErrDuplicateEntry", err)
			}
			assertNothingExtracted(t, dst)
		})
	}
}

func TestUnzipRefusesSymlinkAndNonRegularEntries(t *testing.T) {
	cases := []struct {
		name  string
		entry zipEntry
		want  error
	}{
		{
			name:  "symlink to a file outside the bundle",
			entry: zipEntry{name: ManifestFile, body: []byte("/etc/passwd"), mode: fs.ModeSymlink | 0o777, declared: -1},
			want:  ErrSymlinkEntry,
		},
		{
			name:  "symlink in the artifacts directory",
			entry: zipEntry{name: ArtifactsDir + "/" + testHash, body: []byte("/etc/passwd"), mode: fs.ModeSymlink | 0o777, declared: -1},
			want:  ErrSymlinkEntry,
		},
		{
			name:  "named pipe where events.jsonl should be",
			entry: zipEntry{name: EventsFile, mode: fs.ModeNamedPipe | 0o644, declared: -1},
			want:  ErrNonRegularEntry,
		},
		{
			name:  "directory entry",
			entry: zipEntry{name: ArtifactsDir + "/", mode: fs.ModeDir | 0o755, declared: -1},
			want:  ErrNonRegularEntry,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			zipPath := buildZipEntries(t, []zipEntry{c.entry})
			dst := t.TempDir()
			if err := UnzipBundle(zipPath, dst); !errors.Is(err, c.want) {
				t.Fatalf("UnzipBundle = %v, want %v", err, c.want)
			}
			assertNothingExtracted(t, dst)
		})
	}
}

func TestUnzipAcceptsLargeIncompressibleArtifactWithinLimits(t *testing.T) {
	// Random bytes do not compress, so the ratio check must not trip on them.
	data := make([]byte, 3<<20)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	zipPath := buildZipEntries(t, []zipEntry{{name: ArtifactsDir + "/" + testHash, body: data, declared: -1}})
	dst := t.TempDir()
	if err := UnzipBundle(zipPath, dst); err != nil {
		t.Fatalf("UnzipBundle refused a legitimate large artifact: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, ArtifactsDir, testHash))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("extracted artifact differs from the original (err=%v)", err)
	}
}

func TestZipLimitsRejectNegativeValues(t *testing.T) {
	zipPath := buildZipEntries(t, []zipEntry{entry(ManifestFile, "{}")})
	if err := UnzipBundleWithLimits(zipPath, t.TempDir(), ZipLimits{MaxEntries: -1}); err == nil {
		t.Fatal("negative limit accepted")
	}
}

// TestRoundtripOfAGeneratedBundleZipStillChecks exports a real bundle, zips it
// with ZipDir, unzips it with the hardened importer and verifies it with Check.
func TestRoundtripOfAGeneratedBundleZipStillChecks(t *testing.T) {
	ctx := context.Background()
	alpha := newPeer(t, "alpha", 0x71)
	spec := buildCampaign(t, alpha, 1700002100)
	bundle := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(ctx, alpha.ix, bundle, spec.campaignID, alpha.priv); err != nil {
		t.Fatalf("Export: %v", err)
	}
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if err := ZipDir(bundle, zipPath); err != nil {
		t.Fatalf("ZipDir: %v", err)
	}
	dst := t.TempDir()
	if err := UnzipBundle(zipPath, dst); err != nil {
		t.Fatalf("UnzipBundle(legitimate bundle): %v", err)
	}
	if _, err := Check(dst); err != nil {
		t.Fatalf("Check after unzip: %v", err)
	}
}

// TestCheckRefusesSymlinkInBundleDirectory runs on Linux and macOS CI. Windows
// hosts without symlink privilege skip it, with the reason given.
func TestCheckRefusesSymlinkInBundleDirectory(t *testing.T) {
	ctx := context.Background()
	alpha := newPeer(t, "alpha", 0x72)
	spec := buildCampaign(t, alpha, 1700002200)
	bundle := filepath.Join(t.TempDir(), "bundle")
	manifest, err := Export(ctx, alpha.ix, bundle, spec.campaignID, alpha.priv)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if len(manifest.ArtifactHashes) == 0 {
		t.Fatal("campaign has no artifact to replace")
	}
	artifact := filepath.Join(bundle, ArtifactsDir, manifest.ArtifactHashes[0])
	outside := filepath.Join(t.TempDir(), "outside")
	data, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(artifact); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, artifact); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks need privilege on this Windows host: %v", err)
		}
		t.Fatalf("creating symlink: %v", err)
	}
	if _, err := Check(bundle); !errors.Is(err, ErrSymlinkEntry) {
		t.Fatalf("Check = %v, want ErrSymlinkEntry", err)
	}
}

func TestZipLimitsRejectEachNegativeField(t *testing.T) {
	zipPath := buildZipEntries(t, []zipEntry{entry(ManifestFile, "{}")})
	for name, lim := range map[string]ZipLimits{
		"MaxNestingDepth": {MaxNestingDepth: -1},
		"MaxEntryBytes":   {MaxEntryBytes: -1},
		"MaxTotalBytes":   {MaxTotalBytes: -1},
		"MaxRatio":        {MaxRatio: -1},
		"RatioMinBytes":   {RatioMinBytes: -1},
	} {
		if err := UnzipBundleWithLimits(zipPath, t.TempDir(), lim); err == nil {
			t.Errorf("negative %s accepted", name)
		}
	}
}

func TestZipLimitsCapsStillApplyAfterValidation(t *testing.T) {
	zipPath := buildZipEntries(t, []zipEntry{entry(ManifestFile, "0123456789")})
	err := UnzipBundleWithLimits(zipPath, t.TempDir(), ZipLimits{MaxEntryBytes: 4})
	if !errors.Is(err, ErrEntryTooLarge) {
		t.Fatalf("err = %v, want ErrEntryTooLarge", err)
	}
	err = UnzipBundleWithLimits(zipPath, t.TempDir(), ZipLimits{MaxTotalBytes: 4})
	if !errors.Is(err, ErrTotalTooLarge) {
		t.Fatalf("err = %v, want ErrTotalTooLarge", err)
	}
}

func TestNonNegNeverWrapsToHugeAllowance(t *testing.T) {
	if got := nonNeg(-1); got != 0 {
		t.Fatalf("nonNeg(-1) = %d, want 0", got)
	}
	if got := nonNeg(7); got != 7 {
		t.Fatalf("nonNeg(7) = %d, want 7", got)
	}
}
