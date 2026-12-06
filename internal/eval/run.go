// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Options configures one evaluation run.
type Options struct {
	CampaignDir    string
	SubmissionsDir string
	OutDir         string
	// Split is "dev" (default) or "heldout". Heldout needs HeldoutAnswers.
	Split          string
	HeldoutAnswers string
	// Imported are checked participant answers, scored as the manual arm.
	Imported []Imported
}

// Result summarizes a finished run.
type Result struct {
	ReportSHA256 string
	Label        string
	Bundle       string // path of bundle.json inside OutDir
}

// Run scores the submissions against the campaign and writes, into OutDir:
//
//	report.json, report.md     the report (integers only, no paths or times)
//	bundle.json                sha256 and size of every bundle file below
//	campaign/                  the public campaign files (never the held-out answers)
//	submissions/               the submission set, artifacts in content-addressed names
//
// Running Run on OutDir/campaign and OutDir/submissions gives the same report.json.
func Run(opts Options) (*Result, error) {
	if opts.Split == "" {
		opts.Split = "dev"
	}
	if sameOrInside(opts.OutDir, opts.CampaignDir) || sameOrInside(opts.OutDir, opts.SubmissionsDir) {
		return nil, fmt.Errorf("eval: --out must not be inside the campaign or submissions directory")
	}
	c, err := LoadCampaign(opts.CampaignDir)
	if err != nil {
		return nil, err
	}
	gold, err := goldFor(c, opts)
	if err != nil {
		return nil, err
	}
	heldoutLines, err := heldoutLeakLines(c, opts)
	if err != nil {
		return nil, err
	}
	set, err := LoadSubmissions(opts.SubmissionsDir)
	if err != nil {
		return nil, err
	}
	if err := addImported(set, opts.Imported); err != nil {
		return nil, err
	}
	if err := set.CheckLeakage(c.Manifest.Canary, heldoutLines); err != nil {
		return nil, err
	}
	arms, err := ScoreSubmissions(c, opts.Split, gold, set)
	if err != nil {
		return nil, err
	}
	rep := BuildReport(c, opts.Split, set, arms)
	repJSON, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("eval: encoding report: %w", err)
	}
	repJSON = append(repJSON, '\n')
	if err := writeOutputs(opts.OutDir, c, set, repJSON, []byte(rep.Markdown())); err != nil {
		return nil, err
	}
	return &Result{
		ReportSHA256: sha256Digest(repJSON),
		Label:        rep.Label,
		Bundle:       filepath.Join(opts.OutDir, "bundle.json"),
	}, nil
}

// sameOrInside reports whether path is dir or lies under it.
func sameOrInside(path, dir string) bool {
	a, errA := filepath.Abs(path)
	b, errB := filepath.Abs(dir)
	if errA != nil || errB != nil {
		return true
	}
	rel, err := filepath.Rel(b, a)
	if err != nil {
		// Different volumes cannot be nested.
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// goldFor returns the answer key of the requested split. Held-out answers are
// verified against the commitment before use.
func goldFor(c *Campaign, opts Options) (map[string]string, error) {
	switch opts.Split {
	case "dev":
		return c.DevAnswers, nil
	case "heldout":
		if opts.HeldoutAnswers == "" {
			return nil, fmt.Errorf("eval: --split heldout needs the revealed held-out answers")
		}
		ans, _, err := c.LoadHeldoutAnswers(opts.HeldoutAnswers)
		return ans, err
	}
	return nil, wrap(ErrSplit, "unknown split %q", opts.Split)
}

// heldoutLeakLines returns the held-out answer record lines to scan for. They come
// from the revealed file when given, or from the operator's private copy when it
// exists. A private copy that fails its commitment is an error.
func heldoutLeakLines(c *Campaign, opts Options) ([][]byte, error) {
	path := opts.HeldoutAnswers
	if path == "" {
		private := filepath.Join(c.Dir, filepath.FromSlash(PrivateHeldoutPath))
		if _, err := os.Stat(private); err != nil {
			return nil, nil
		}
		path = private
	}
	_, raw, err := c.LoadHeldoutAnswers(path)
	if err != nil {
		return nil, err
	}
	return nonEmptyLines(raw), nil
}

// writeOutputs writes the report, the offline bundle and bundle.json. Only
// managed paths are removed or rewritten, so an unrelated file in OutDir is left alone.
func writeOutputs(out string, c *Campaign, set *SubmissionSet, repJSON, repMD []byte) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("eval: creating %s: %w", out, err)
	}
	for _, p := range []string{"campaign", "submissions"} {
		if err := os.RemoveAll(filepath.Join(out, p)); err != nil {
			return fmt.Errorf("eval: clearing %s: %w", p, err)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "report.json"), repJSON, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "report.md"), repMD, 0o644); err != nil {
		return err
	}
	campaignFiles := append([]string{"manifest.json"}, publicFiles...)
	for _, rel := range campaignFiles {
		body, err := readCampaignFile(c.Dir, rel)
		if err != nil {
			return err
		}
		if err := writeBundleFile(out, filepath.ToSlash(filepath.Join("campaign", rel)), body); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(set.Files))
	for n := range set.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := writeBundleFile(out, "submissions/"+n, set.Files[n]); err != nil {
			return err
		}
	}
	return writeBundleIndex(out)
}

func writeBundleFile(out, rel string, body []byte) error {
	p := filepath.Join(out, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, body, 0o644)
}

// writeBundleIndex records sha256 and size for every managed bundle file, the
// report files included, so another node can check the copy before re-scoring.
func writeBundleIndex(out string) error {
	files := map[string]map[string]any{}
	for _, top := range []string{"report.json", "report.md", "campaign", "submissions"} {
		if _, err := os.Lstat(filepath.Join(out, top)); err != nil {
			continue
		}
		if err := indexTop(out, top, files); err != nil {
			return fmt.Errorf("eval: indexing %s: %w", top, err)
		}
	}
	doc := map[string]any{"format": BundleFormat, "files": files}
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "bundle.json"), append(b, '\n'), 0o644)
}

// indexTop adds the file or tree out/top to files. It reads inside os.Root and
// refuses symlinks and other non-regular entries instead of following them.
func indexTop(out, top string, files map[string]map[string]any) error {
	root, err := os.OpenRoot(out)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), top, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		body, err := fs.ReadFile(root.FS(), p)
		if err != nil {
			return err
		}
		files[p] = fileEntry(body)
		return nil
	})
}

func fileEntry(body []byte) map[string]any {
	return map[string]any{"sha256": sha256Digest(body), "size": int64(len(body))}
}
