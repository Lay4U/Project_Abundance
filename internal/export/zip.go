// SPDX-License-Identifier: Apache-2.0

package export

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// zipEpoch is the fixed timestamp of every zip entry, so the same bundle always
// zips to the same bytes.
var zipEpoch = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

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
