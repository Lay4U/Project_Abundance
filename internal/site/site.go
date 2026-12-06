// SPDX-License-Identifier: Apache-2.0

// Package site renders one export bundle as a static, read-only mirror: plain
// HTML and JSON, no script, no server, no network access. The output can be
// copied to any static host (DEVELOPMENT.md section 10, public mirror).
//
// Build verifies the bundle with export.Check before it writes anything, so a
// tampered bundle produces no site. Every value from the bundle is HTML-escaped.
package site

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/export"
	"github.com/project-abundance/abundance/protocol"
)

// Output file names, relative to the output directory.
const (
	IndexFile    = "index.html"
	EventsFile   = "events.json"
	ManifestFile = "manifest.json"
)

// Options tunes Build. The zero value uses the defaults.
type Options struct {
	// MaxFileBytes caps every file copied into the site (each artifact and the
	// bundle zip). Zero means DefaultMaxFileBytes.
	MaxFileBytes int64

	// ZipLimits bounds the extraction of a bundle zip. The zero value uses the
	// export package defaults.
	ZipLimits export.ZipLimits
}

// Build renders the bundle at input (a directory, or a .zip made by
// `abundance export`) into outDir with default options.
func Build(input, outDir string) error {
	return BuildWithOptions(input, outDir, Options{})
}

// BuildWithOptions renders the bundle at input into outDir. outDir is created if
// missing. Every check runs before the first write, so a refused bundle or
// artifact leaves outDir without a new index.html.
func BuildWithOptions(input, outDir string, opts Options) error {
	max := opts.MaxFileBytes
	if max == 0 {
		max = DefaultMaxFileBytes
	}
	if max < 0 {
		return fmt.Errorf("site: MaxFileBytes must not be negative, got %d", max)
	}
	bundle, cleanup, err := openBundle(input, opts.ZipLimits)
	if err != nil {
		return err
	}
	defer cleanup()

	m, err := export.Check(bundle)
	if err != nil {
		return fmt.Errorf("site: bundle does not verify, no site written: %w", err)
	}
	events, err := readEvents(filepath.Join(bundle, export.EventsFile))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("site: creating %s: %w", outDir, err)
	}
	records, err := artifactRecords(bundle, outDir, m, max)
	if err != nil {
		return err
	}
	if zipPath := bundleZipPath(input); zipPath != "" {
		rec, err := bundleZipRecord(zipPath, outDir, max)
		if err != nil {
			return err
		}
		records = append(records, rec)
	}

	manifestData, err := os.ReadFile(filepath.Join(bundle, export.ManifestFile))
	if err != nil {
		return fmt.Errorf("site: reading manifest: %w", err)
	}
	if err := writeInRoot(outDir, ManifestFile, manifestData); err != nil {
		return fmt.Errorf("site: writing %s: %w", ManifestFile, err)
	}
	records = append(records, jsonRecord(kindManifest, ManifestFile, manifestData))

	eventsJSON, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		return fmt.Errorf("site: encoding events: %w", err)
	}
	eventsJSON = append(eventsJSON, '\n')
	if err := os.WriteFile(filepath.Join(outDir, EventsFile), eventsJSON, 0o644); err != nil {
		return fmt.Errorf("site: writing %s: %w", EventsFile, err)
	}
	records = append(records, jsonRecord(kindEvents, EventsFile, eventsJSON))

	if err := writeArtifactsDoc(outDir, m.CampaignID, records); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, IndexFile), []byte(renderIndex(m, events, records)), 0o644); err != nil {
		return fmt.Errorf("site: writing %s: %w", IndexFile, err)
	}
	return nil
}

// bundleZipPath returns input when it is a zip, or "" for a directory.
func bundleZipPath(input string) string {
	if strings.EqualFold(filepath.Ext(input), ".zip") {
		return input
	}
	return ""
}

// openBundle returns a directory holding the bundle. For a zip it extracts into
// a fresh temporary directory, which cleanup removes.
func openBundle(input string, limits export.ZipLimits) (string, func(), error) {
	noop := func() {}
	if !strings.EqualFold(filepath.Ext(input), ".zip") {
		return input, noop, nil
	}
	tmp, err := os.MkdirTemp("", "abundance-site-")
	if err != nil {
		return "", noop, fmt.Errorf("site: creating temporary directory: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	if err := export.UnzipBundleWithLimits(input, tmp, limits); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("site: %w", err)
	}
	return tmp, cleanup, nil
}

func readEvents(path string) ([]*protocol.Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("site: opening events: %w", err)
	}
	defer f.Close()
	var out []*protocol.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e protocol.Event
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("site: decoding event line: %w", err)
		}
		out = append(out, &e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("site: reading events: %w", err)
	}
	return out, nil
}

// renderIndex builds the single HTML page. It has no script and a CSP that
// allows only inline styles, so nothing in the bundle can execute.
func renderIndex(m export.Manifest, events []*protocol.Event, files []FileRecord) string {
	var b strings.Builder
	esc := html.EscapeString
	b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"default-src 'none'; style-src 'unsafe-inline'\">\n")
	fmt.Fprintf(&b, "<title>Campaign %s</title>\n", esc(m.CampaignID))
	b.WriteString("<style>body{font-family:sans-serif;margin:2rem;max-width:72rem}table{border-collapse:collapse;width:100%}td,th{border:1px solid #bbb;padding:.3rem .5rem;text-align:left;font-size:.85rem;word-break:break-all}</style>\n")
	b.WriteString("</head>\n<body>\n")
	fmt.Fprintf(&b, "<h1>Campaign <code>%s</code></h1>\n", esc(m.CampaignID))
	b.WriteString("<p>Static read-only mirror of a verified export bundle. The bundle is the source of truth; ")
	b.WriteString("this page only displays it. Counts are of events and artifacts in this bundle, not of people.</p>\n")
	fmt.Fprintf(&b, "<ul><li>events: %d</li><li>artifacts: %d</li><li>signed manifest: %t</li></ul>\n",
		m.EventCount, m.ArtifactCount, m.Signature != "")
	fmt.Fprintf(&b, "<p>Files: <a href=\"%s\">%s</a>, <a href=\"%s\">%s</a></p>\n",
		ManifestFile, ManifestFile, EventsFile, EventsFile)
	b.WriteString("<table>\n<thead><tr><th>#</th><th>kind</th><th>task</th><th>event id</th><th>author key</th><th>created at</th></tr></thead>\n<tbody>\n")
	for i, e := range events {
		fmt.Fprintf(&b, "<tr><td>%d</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>\n",
			i+1, esc(e.Kind), esc(e.TaskID), esc(e.EventID), esc(e.AuthorKey), esc(e.CreatedAt))
	}
	b.WriteString("</tbody>\n</table>\n")
	b.WriteString("<h2>Files</h2>\n<p>Each artifact is addressed by its sha256 and was re-hashed while it was copied. ")
	fmt.Fprintf(&b, "Machine-readable list: <a href=\"%s\">%s</a>.</p>\n", ArtifactsIndexFile, ArtifactsIndexFile)
	b.WriteString("<table>\n<thead><tr><th>kind</th><th>file</th><th>sha256</th><th>bytes</th><th>declared type</th><th>license</th></tr></thead>\n<tbody>\n")
	for _, f := range files {
		license := "not recorded"
		if f.License != nil {
			license = *f.License
		}
		fmt.Fprintf(&b, "<tr><td>%s</td><td><a href=\"%s\">%s</a></td><td>%s</td><td>%d</td><td>%s</td><td>%s</td></tr>\n",
			esc(f.Kind), esc(f.Path), esc(f.Path), esc(f.SHA256), f.SizeBytes, esc(f.DeclaredMIME), esc(license))
	}
	b.WriteString("</tbody>\n</table>\n</body>\n</html>\n")
	return b.String()
}

// writeInRoot writes name under dir through os.Root, so the write cannot leave dir.
func writeInRoot(dir, name string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.WriteFile(name, data, 0o644)
}
