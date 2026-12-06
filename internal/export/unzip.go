// SPDX-License-Identifier: Apache-2.0

package export

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Sentinel errors for a refused bundle zip or bundle directory. Callers test
// them with errors.Is. A refusal happens before the offending entry is written;
// entries extracted before it are removed.
var (
	// ErrTooManyEntries means the zip holds more entries than ZipLimits.MaxEntries.
	ErrTooManyEntries = errors.New("export: bundle has too many entries")
	// ErrEntryTooLarge means one entry is larger than ZipLimits.MaxEntryBytes,
	// by its header or by the bytes it actually expands to.
	ErrEntryTooLarge = errors.New("export: bundle entry is larger than the per-entry limit")
	// ErrTotalTooLarge means the entries together expand past ZipLimits.MaxTotalBytes.
	ErrTotalTooLarge = errors.New("export: bundle is larger than the total size limit")
	// ErrCompressionRatio means an entry expands past ZipLimits.MaxRatio times its
	// compressed size (a zip bomb).
	ErrCompressionRatio = errors.New("export: bundle entry compresses too well (zip bomb)")
	// ErrNestingTooDeep means an entry path has more segments than
	// ZipLimits.MaxNestingDepth.
	ErrNestingTooDeep = errors.New("export: bundle entry path is nested too deeply")
	// ErrUnsafePath means an entry name is absolute, has a drive letter, contains a
	// backslash, NUL, empty, "." or ".." segment, or is not a bundle member name.
	ErrUnsafePath = errors.New("export: bundle entry name is not a safe bundle member")
	// ErrDuplicateEntry means two entries have the same name, compared
	// case-insensitively so Windows and case-folding systems cannot be confused.
	ErrDuplicateEntry = errors.New("export: bundle has duplicate entry names")
	// ErrSymlinkEntry means an entry (zip or directory) is a symbolic link.
	ErrSymlinkEntry = errors.New("export: bundle contains a symbolic link")
	// ErrNonRegularEntry means an entry is a directory, device, pipe or other
	// non-regular file.
	ErrNonRegularEntry = errors.New("export: bundle contains a non-regular file or directory")
	// ErrSizeMismatch means an entry's data does not match the size its zip header
	// declares.
	ErrSizeMismatch = errors.New("export: bundle entry size does not match its header")
)

// Default zip import limits. They are generous for real bundles (artifacts are
// stored as-is) and small enough that a hostile archive cannot fill the disk.
const (
	DefaultMaxZipEntries   = 10_000
	DefaultMaxNestingDepth = 2         // artifacts/<sha256> is two segments
	DefaultMaxEntryBytes   = 256 << 20 // 256 MiB uncompressed per entry
	DefaultMaxTotalBytes   = 1 << 30   // 1 GiB uncompressed in total
	DefaultMaxRatio        = 100       // uncompressed bytes per compressed byte
	DefaultRatioMinBytes   = 1 << 20   // ratio is enforced only above 1 MiB
)

// ZipLimits bounds an import from a bundle zip. A zero field takes its default
// from the Default* constants above, so ZipLimits{} is the default policy.
type ZipLimits struct {
	MaxEntries      int   // entries allowed in the zip
	MaxNestingDepth int   // path segments allowed in an entry name
	MaxEntryBytes   int64 // uncompressed bytes allowed for one entry
	MaxTotalBytes   int64 // uncompressed bytes allowed across all entries
	MaxRatio        int64 // uncompressed/compressed ratio allowed per entry
	RatioMinBytes   int64 // ratio is checked only once an entry exceeds this size
}

// resolve fills zero fields with defaults and rejects negative values.
func (l ZipLimits) resolve() (ZipLimits, error) {
	if l.MaxEntries < 0 || l.MaxNestingDepth < 0 || l.MaxEntryBytes < 0 ||
		l.MaxTotalBytes < 0 || l.MaxRatio < 0 || l.RatioMinBytes < 0 {
		return ZipLimits{}, errors.New("export: zip limits must not be negative")
	}
	if l.MaxEntries == 0 {
		l.MaxEntries = DefaultMaxZipEntries
	}
	if l.MaxNestingDepth == 0 {
		l.MaxNestingDepth = DefaultMaxNestingDepth
	}
	if l.MaxEntryBytes == 0 {
		l.MaxEntryBytes = DefaultMaxEntryBytes
	}
	if l.MaxTotalBytes == 0 {
		l.MaxTotalBytes = DefaultMaxTotalBytes
	}
	if l.MaxRatio == 0 {
		l.MaxRatio = DefaultMaxRatio
	}
	if l.RatioMinBytes == 0 {
		l.RatioMinBytes = DefaultRatioMinBytes
	}
	return l, nil
}

// nonNeg converts a size or limit to uint64, mapping a negative value to 0
// (the strictest cap) so it can never wrap into a huge allowance. resolve
// already rejects negative limits; this keeps the conversion safe on its own.
func nonNeg(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

// artifactName matches the only file names a bundle's artifacts directory may hold.
var artifactName = regexp.MustCompile(`^artifacts/[0-9a-f]{64}$`)

// driveLetter matches a Windows drive prefix such as "C:".
var driveLetter = regexp.MustCompile(`^[A-Za-z]:`)

// UnzipBundle extracts a bundle zip into dst with ZipLimits{} (the defaults).
// See UnzipBundleWithLimits.
func UnzipBundle(zipPath, dst string) error {
	return UnzipBundleWithLimits(zipPath, dst, ZipLimits{})
}

// UnzipBundleWithLimits extracts a bundle zip into dst. Only the bundle member
// shapes are accepted (manifest.json, events.jsonl, artifacts/<sha256>). Every
// entry is checked (count, name, duplicates, type, declared size, declared
// ratio) before anything is written. Extraction then streams each entry through
// a bounded reader, so a header that understates the size is still caught by
// the bytes actually produced. The contents must still pass Check, which is
// the integrity test.
func UnzipBundleWithLimits(zipPath, dst string, limits ZipLimits) error {
	lim, err := limits.resolve()
	if err != nil {
		return err
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("export: opening zip: %w", err)
	}
	defer zr.Close()
	if err := checkEntries(zr.File, lim); err != nil {
		return err
	}
	remaining := lim.MaxTotalBytes
	for _, f := range zr.File {
		if err := extractEntry(f, dst, lim, &remaining); err != nil {
			return err
		}
	}
	return nil
}

// checkEntries validates the whole archive from its headers, so a refusal writes
// nothing.
func checkEntries(files []*zip.File, lim ZipLimits) error {
	if len(files) > lim.MaxEntries {
		return fmt.Errorf("%w: %d entries, limit %d", ErrTooManyEntries, len(files), lim.MaxEntries)
	}
	seen := make(map[string]bool, len(files))
	var declared uint64
	for _, f := range files {
		folded := strings.ToLower(f.Name)
		if seen[folded] {
			return fmt.Errorf("%w: %q", ErrDuplicateEntry, f.Name)
		}
		seen[folded] = true
		if err := checkType(f); err != nil {
			return err
		}
		if err := checkName(f.Name, lim); err != nil {
			return err
		}
		if f.UncompressedSize64 > nonNeg(lim.MaxEntryBytes) {
			return fmt.Errorf("%w: %s declares %d bytes", ErrEntryTooLarge, f.Name, f.UncompressedSize64)
		}
		if f.UncompressedSize64 > nonNeg(lim.MaxTotalBytes)-declared {
			return fmt.Errorf("%w: declared sizes exceed %d bytes", ErrTotalTooLarge, lim.MaxTotalBytes)
		}
		declared += f.UncompressedSize64
		if ratioExceeded(f.UncompressedSize64, f.CompressedSize64, lim) {
			return fmt.Errorf("%w: %s declares %d bytes from %d", ErrCompressionRatio, f.Name, f.UncompressedSize64, f.CompressedSize64)
		}
	}
	return nil
}

// checkType refuses symlinks, directories and every other non-regular entry.
func checkType(f *zip.File) error {
	mode := f.Mode()
	if mode&fs.ModeSymlink != 0 {
		return fmt.Errorf("%w: %q", ErrSymlinkEntry, f.Name)
	}
	if !mode.IsRegular() {
		return fmt.Errorf("%w: %q", ErrNonRegularEntry, f.Name)
	}
	return nil
}

// checkName refuses names that are unsafe as paths or are not bundle members.
func checkName(name string, lim ZipLimits) error {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") || driveLetter.MatchString(name) {
		return fmt.Errorf("%w: %q", ErrUnsafePath, name)
	}
	segments := strings.Split(name, "/")
	for _, s := range segments {
		if s == "" || s == "." || s == ".." {
			return fmt.Errorf("%w: %q", ErrUnsafePath, name)
		}
	}
	if len(segments) > lim.MaxNestingDepth {
		return fmt.Errorf("%w: %q", ErrNestingTooDeep, name)
	}
	if !allowedMember(name) {
		return fmt.Errorf("%w: %q is not part of a bundle", ErrUnsafePath, name)
	}
	return nil
}

func allowedMember(name string) bool {
	return name == ManifestFile || name == EventsFile || artifactName.MatchString(name)
}

// ratioExceeded reports whether an entry's declared sizes break the ratio limit.
// Entries at or below RatioMinBytes are exempt: small files compress well
// without being a bomb.
func ratioExceeded(uncompressed, compressed uint64, lim ZipLimits) bool {
	if uncompressed <= nonNeg(lim.RatioMinBytes) {
		return false
	}
	return uncompressed/max(compressed, 1) > nonNeg(lim.MaxRatio)
}

// extractEntry streams one entry to dst/name with O_EXCL, so it can never
// overwrite an existing file. remaining is the total budget left and is reduced
// by the bytes written.
func extractEntry(f *zip.File, dst string, lim ZipLimits, remaining *int64) error {
	target := filepath.Join(dst, filepath.FromSlash(f.Name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("export: creating directory for %s: %w", f.Name, err)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("export: opening zip member %s: %w", f.Name, err)
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("export: creating %s: %w", f.Name, err)
	}
	guard := &entryGuard{
		r:          rc,
		name:       f.Name,
		entryMax:   lim.MaxEntryBytes,
		budget:     *remaining,
		compressed: f.CompressedSize64,
		ratioMax:   lim.MaxRatio,
		ratioMin:   lim.RatioMinBytes,
	}
	n, copyErr := io.Copy(out, io.LimitReader(guard, lim.MaxEntryBytes+1))
	closeErr := out.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(target)
		return copyErr
	}
	*remaining -= n
	return nil
}

// entryGuard counts the bytes an entry actually produces and stops the copy as
// soon as a limit is crossed. The zip header's sizes are not trusted for this.
type entryGuard struct {
	r          io.Reader
	name       string
	n          int64
	entryMax   int64
	budget     int64
	compressed uint64
	ratioMax   int64
	ratioMin   int64
}

func (g *entryGuard) Read(p []byte) (int, error) {
	n, err := g.r.Read(p)
	g.n += int64(n)
	switch {
	case g.n > g.entryMax:
		return n, fmt.Errorf("%w: %s", ErrEntryTooLarge, g.name)
	case g.n > g.budget:
		return n, fmt.Errorf("%w: at %s", ErrTotalTooLarge, g.name)
	case g.n > g.ratioMin && nonNeg(g.n)/max(g.compressed, 1) > nonNeg(g.ratioMax):
		return n, fmt.Errorf("%w: %s expands past %dx", ErrCompressionRatio, g.name, g.ratioMax)
	}
	if errors.Is(err, zip.ErrFormat) || errors.Is(err, io.ErrUnexpectedEOF) {
		return n, fmt.Errorf("%w: %s: %w", ErrSizeMismatch, g.name, err)
	}
	return n, err
}
