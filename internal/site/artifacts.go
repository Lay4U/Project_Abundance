// SPDX-License-Identifier: Apache-2.0

package site

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/project-abundance/abundance/internal/export"
)

// Output layout for artifact bytes. Each artifact is addressed by its sha256,
// so a link or a cache entry can be checked against its own name.
const (
	ArtifactsIndexFile = "artifacts.json"
	BundleZipFile      = "bundle.zip"
	ArtifactsOutDir    = "artifacts/sha256"

	// DefaultMaxFileBytes caps every file the site copies: each artifact and the
	// bundle zip. Larger files are refused before anything is written.
	DefaultMaxFileBytes int64 = 64 << 20

	// declaredMIME is the type every artifact is served as. A bundle does not
	// record a type per artifact, and the bytes are not trusted to be any other
	// type, so they are served as opaque bytes.
	declaredMIME = "application/octet-stream"
)

// Record kinds in artifacts.json.
const (
	kindArtifact  = "artifact"
	kindBundleZip = "bundle_zip"
	kindEvents    = "events"
	kindManifest  = "manifest"
)

// allowedMIME lists the content types a site may declare. Text and HTML that a
// browser would render as a page are deliberately absent.
var allowedMIME = map[string]bool{
	"application/octet-stream": true,
	"application/json":         true,
	"application/zip":          true,
	"application/pdf":          true,
	"text/plain":               true,
	"text/csv":                 true,
	"image/png":                true,
	"image/jpeg":               true,
	"image/gif":                true,
	"image/webp":               true,
}

// allowedLicenses lists the license identifiers a bundle may record for an
// artifact. Anything else is refused, so the page never shows an unvetted claim.
var allowedLicenses = map[string]bool{
	"CC0-1.0":      true,
	"CC-BY-4.0":    true,
	"CC-BY-SA-4.0": true,
	"MIT":          true,
	"Apache-2.0":   true,
	"ODbL-1.0":     true,
}

// Errors for artifact metadata the bundle records but the site refuses.
var (
	// ErrMIMENotAllowed means a manifest artifact_meta names a content type outside allowedMIME.
	ErrMIMENotAllowed = errors.New("site: artifact content type is not on the allowlist")
	// ErrLicenseNotAllowed means a manifest artifact_meta names a license outside allowedLicenses.
	ErrLicenseNotAllowed = errors.New("site: artifact license is not on the allowlist")
)

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// artifactType returns the declared MIME and license for one artifact. Without
// a manifest entry, or with empty fields, it returns application/octet-stream
// and a nil license. A recorded value outside the allowlist is an error.
func artifactType(m export.Manifest, hash string) (string, *string, error) {
	meta, ok := m.ArtifactMeta[hash]
	if !ok {
		return declaredMIME, nil, nil
	}
	mime := declaredMIME
	if meta.MIME != "" {
		if !mimeAllowed(meta.MIME) {
			return "", nil, fmt.Errorf("%w: %q for %s", ErrMIMENotAllowed, meta.MIME, hash)
		}
		mime = meta.MIME
	}
	if meta.License == "" {
		return mime, nil, nil
	}
	if !allowedLicenses[meta.License] {
		return "", nil, fmt.Errorf("%w: %q for %s", ErrLicenseNotAllowed, meta.License, hash)
	}
	license := meta.License
	return mime, &license, nil
}

// FileRecord is one entry in artifacts.json. License is nil when the bundle
// does not record one for the file, and renders as "not recorded".
type FileRecord struct {
	Kind         string  `json:"kind"`
	Path         string  `json:"path"`
	SHA256       string  `json:"sha256"`
	SizeBytes    int64   `json:"size_bytes"`
	DeclaredMIME string  `json:"declared_mime"`
	License      *string `json:"license"`
}

// ArtifactsDoc is the content of artifacts.json.
type ArtifactsDoc struct {
	CampaignID string       `json:"campaign_id"`
	Files      []FileRecord `json:"files"`
}

// validHash reports whether s is a lowercase hex sha256, the only shape that
// may appear in an output path.
func validHash(s string) bool {
	return hashPattern.MatchString(s)
}

// mimeAllowed reports whether a declared content type may be served.
func mimeAllowed(mime string) bool {
	return allowedMIME[mime]
}

// checkSource refuses anything that is not a plain regular file of at most max
// bytes. Lstat is used, so a symlink is refused rather than followed.
func checkSource(path string, max int64) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, fmt.Errorf("site: %w", err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("site: %s is not a regular file (symlinks and directories are refused)", filepath.Base(path))
	}
	if info.Size() > max {
		return 0, fmt.Errorf("site: %s is %d bytes, larger than the %d byte cap", filepath.Base(path), info.Size(), max)
	}
	return info.Size(), nil
}

// copyHashed copies src to dst and computes its sha256 in the same pass. The
// copy stops at max bytes, so a file that grows after checkSource is still
// refused. The caller compares the returned digest with the expected one.
func copyHashed(src, dst string, max int64) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, fmt.Errorf("site: opening %s: %w", filepath.Base(src), err)
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return "", 0, fmt.Errorf("site: creating temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(in, max+1))
	closeErr := tmp.Close()
	if err != nil {
		return "", 0, fmt.Errorf("site: copying %s: %w", filepath.Base(src), err)
	}
	if closeErr != nil {
		return "", 0, fmt.Errorf("site: closing temporary file: %w", closeErr)
	}
	if n > max {
		return "", 0, fmt.Errorf("site: %s grew past the %d byte cap while copying", filepath.Base(src), max)
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return "", 0, fmt.Errorf("site: placing %s: %w", filepath.Base(dst), err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// artifactTypeInfo is the validated display type of one artifact.
type artifactTypeInfo struct {
	mime    string
	license *string
}

// artifactRecords validates every artifact the manifest lists, then copies it
// to its hash-addressed path. All checks run before the first write, so a
// refused artifact leaves the output directory untouched.
func artifactRecords(bundle, outDir string, m export.Manifest, max int64) ([]FileRecord, error) {
	for _, hash := range m.ArtifactHashes {
		if !validHash(hash) {
			return nil, fmt.Errorf("site: artifact name %q is not a sha256 address", hash)
		}
		if _, err := checkSource(filepath.Join(bundle, export.ArtifactsDir, hash), max); err != nil {
			return nil, err
		}
	}
	types := make(map[string]artifactTypeInfo, len(m.ArtifactHashes))
	for _, hash := range m.ArtifactHashes {
		mime, license, err := artifactType(m, hash)
		if err != nil {
			return nil, err
		}
		types[hash] = artifactTypeInfo{mime: mime, license: license}
	}
	dstDir := filepath.Join(outDir, filepath.FromSlash(ArtifactsOutDir))
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return nil, fmt.Errorf("site: creating %s: %w", dstDir, err)
	}
	out := make([]FileRecord, 0, len(m.ArtifactHashes))
	for _, hash := range m.ArtifactHashes {
		src := filepath.Join(bundle, export.ArtifactsDir, hash)
		dst := filepath.Join(dstDir, hash)
		sum, size, err := copyHashed(src, dst, max)
		if err != nil {
			return nil, err
		}
		if sum != hash {
			_ = os.Remove(dst)
			return nil, fmt.Errorf("site: artifact %s does not hash to its name after copy", hash)
		}
		out = append(out, FileRecord{
			Kind:         kindArtifact,
			Path:         ArtifactsOutDir + "/" + hash,
			SHA256:       sum,
			SizeBytes:    size,
			DeclaredMIME: types[hash].mime,
			License:      types[hash].license,
		})
	}
	return out, nil
}

// bundleZipRecord copies the bundle zip the site was built from into the output
// as bundle.zip, after the size check and a re-hash of the copied bytes.
func bundleZipRecord(zipPath, outDir string, max int64) (FileRecord, error) {
	if _, err := checkSource(zipPath, max); err != nil {
		return FileRecord{}, err
	}
	sum, size, err := copyHashed(zipPath, filepath.Join(outDir, BundleZipFile), max)
	if err != nil {
		return FileRecord{}, err
	}
	return FileRecord{
		Kind:         kindBundleZip,
		Path:         BundleZipFile,
		SHA256:       sum,
		SizeBytes:    size,
		DeclaredMIME: "application/zip",
	}, nil
}

// writeArtifactsDoc writes artifacts.json. It lists the data files and does not
// list itself. It is written after them, so a reader that finds it can rely on
// every path it names.
func writeArtifactsDoc(outDir, campaignID string, files []FileRecord) error {
	doc := ArtifactsDoc{CampaignID: campaignID, Files: files}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("site: encoding %s: %w", ArtifactsIndexFile, err)
	}
	if err := os.WriteFile(filepath.Join(outDir, ArtifactsIndexFile), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("site: writing %s: %w", ArtifactsIndexFile, err)
	}
	return nil
}

// jsonRecord describes a JSON data file the site wrote from memory.
func jsonRecord(kind, path string, data []byte) FileRecord {
	sum := sha256.Sum256(data)
	return FileRecord{
		Kind:         kind,
		Path:         path,
		SHA256:       hex.EncodeToString(sum[:]),
		SizeBytes:    int64(len(data)),
		DeclaredMIME: "application/json",
	}
}
