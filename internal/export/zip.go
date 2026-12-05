// SPDX-License-Identifier: Apache-2.0

package export

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// zipEpoch is the fixed timestamp of every zip entry, so the same bundle always
// zips to the same bytes.
var zipEpoch = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

// artifactName matches the only file names a bundle's artifacts directory may hold.
var artifactName = regexp.MustCompile(`^artifacts/[0-9a-f]{64}$`)

// ZipDir writes the bundle directory src to a zip file at dst. Entries use
// forward slashes, a fixed timestamp and no extra attributes.
func ZipDir(src, dst string) error {
	var files []string
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return fmt.Errorf("export: walking bundle: %w", err)
	}
	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("export: creating zip: %w", err)
	}
	zw := zip.NewWriter(out)
	sort.Strings(files)
	for _, name := range files {
		if err := addZipFile(zw, src, name); err != nil {
			_ = zw.Close()
			_ = out.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return fmt.Errorf("export: finishing zip: %w", err)
	}
	return out.Close()
}

func addZipFile(zw *zip.Writer, src, name string) error {
	in, err := os.Open(filepath.Join(src, filepath.FromSlash(name)))
	if err != nil {
		return fmt.Errorf("export: reading %s: %w", name, err)
	}
	defer in.Close()
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: zipEpoch}
	w, err := zw.CreateHeader(h)
	if err != nil {
		return fmt.Errorf("export: adding %s: %w", name, err)
	}
	if _, err := io.Copy(w, in); err != nil {
		return fmt.Errorf("export: writing %s: %w", name, err)
	}
	return nil
}

// UnzipBundle extracts a bundle zip into dst. Only the three bundle member
// shapes are accepted (manifest.json, events.jsonl, artifacts/<sha256>); any
// other name, absolute path or ".." segment is refused before anything is written.
// The contents still have to pass Check, which is the actual integrity test.
func UnzipBundle(zipPath, dst string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("export: opening zip: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !allowedMember(f.Name) {
			return fmt.Errorf("export: zip member %q is not part of a bundle", f.Name)
		}
	}
	for _, f := range zr.File {
		if err := extractMember(f, dst); err != nil {
			return err
		}
	}
	return nil
}

func allowedMember(name string) bool {
	if name != path.Clean(name) || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	return name == ManifestFile || name == EventsFile || artifactName.MatchString(name)
}

func extractMember(f *zip.File, dst string) error {
	if f.FileInfo().IsDir() {
		return fmt.Errorf("export: zip member %q is a directory", f.Name)
	}
	target := filepath.Join(dst, filepath.FromSlash(f.Name))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("export: creating directory for %s: %w", f.Name, err)
	}
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("export: opening zip member %s: %w", f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxMemberBytes+1))
	if err != nil {
		return fmt.Errorf("export: reading zip member %s: %w", f.Name, err)
	}
	if int64(len(data)) > maxMemberBytes {
		return fmt.Errorf("export: zip member %s is larger than %d bytes", f.Name, maxMemberBytes)
	}
	return os.WriteFile(target, data, 0o644)
}

// maxMemberBytes bounds one extracted member so a zip bomb cannot fill the disk.
const maxMemberBytes = 256 << 20
