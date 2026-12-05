// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// committedCampaign is the campaign directory checked into the repository.
var committedCampaign = filepath.Join("..", "..", "campaigns", "collective-eval-v1")

func mustWrite(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// copyTree copies a directory tree into a fresh temp directory and returns it.
func copyTree(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "private" && d.IsDir() {
			// Tests never copy the operator's held-out answers; they make their own.
			return filepath.SkipDir
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

// sealCampaign rewrites heldout_answers.sha256 (when answersPath is set) and the
// manifest's file digests, so a deliberately edited campaign copy is internally
// consistent. Tests use it to exercise rules other than file integrity.
func sealCampaign(t *testing.T, dir, answersPath string) {
	t.Helper()
	if answersPath != "" {
		body, err := os.ReadFile(answersPath)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(dir, CommitmentFile), []byte(sha256Digest(body)+"  held-out answers\n"))
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m.Files = map[string]string{}
	for _, rel := range publicFiles {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		m.Files[rel] = sha256Digest(body)
	}
	mustWrite(t, filepath.Join(dir, "manifest.json"), mustJSON(t, m))
}

// editRecords rewrites every record of one arm with edit applied, leaving the
// rest of the submission set untouched.
func editRecords(t *testing.T, subDir, arm string, edit func(rec map[string]any)) {
	t.Helper()
	path := filepath.Join(subDir, arm, "results.jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, line := range nonEmptyLines(raw) {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		edit(rec)
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b...)
		out = append(out, '\n')
	}
	mustWrite(t, path, out)
}

// appendLine adds one line to a file in the submission set.
func appendLine(t *testing.T, path, line string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(raw, []byte("\n")) {
		raw = append(raw, '\n')
	}
	mustWrite(t, path, append(raw, []byte(line+"\n")...))
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustUnmarshal(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatal(err)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// joinLines joins lines with newlines and a trailing newline.
func joinLines(lines [][]byte) []byte {
	var out []byte
	for _, l := range lines {
		out = append(out, l...)
		out = append(out, '\n')
	}
	return out
}

// firstLine returns the first non-empty line of a file.
func firstLine(t *testing.T, path string) string {
	t.Helper()
	return string(nonEmptyLines(mustRead(t, path))[0])
}

// dropLastLine returns raw without its final non-empty line.
func dropLastLine(raw []byte) []byte {
	lines := nonEmptyLines(raw)
	return joinLines(lines[:len(lines)-1])
}

// devFixtureDir returns a temp copy of the committed dev fixtures.
func devFixtureDir(t *testing.T) string {
	t.Helper()
	return copyTree(t, filepath.Join(committedCampaign, "submissions", "dev"))
}

// campaignCopy returns a temp copy of the committed campaign.
func campaignCopy(t *testing.T) string {
	t.Helper()
	return copyTree(t, committedCampaign)
}
