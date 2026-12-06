// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/participate"
)

// publicCampaignCopy copies the campaign without private/, as an operator would before publishing.
func publicCampaignCopy(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(cliCampaign, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(cliCampaign, p)
		if err != nil {
			return err
		}
		if rel == "private" && d.IsDir() {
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

func TestCampaignPublishRefusesWithoutConfirmation(t *testing.T) {
	var out, errOut bytes.Buffer
	data := nodeDir(t)
	code := cmdCampaignPublish(strings.NewReader("n\n"), &out, &errOut,
		[]string{"--dir", publicCampaignCopy(t), "--data-dir", data})
	if code != 1 {
		t.Fatalf("exit %d, want 1 when not confirmed", code)
	}
	if !strings.Contains(errOut.String(), "confirmation required") {
		t.Fatalf("refusal does not say why: %q", errOut.String())
	}
	if n := eventCount(t, data); n != 0 {
		t.Fatalf("%d events stored without confirmation", n)
	}
}

func TestCampaignPublishWithYesRecordsCampaignAndTaskEvents(t *testing.T) {
	var out, errOut bytes.Buffer
	data := nodeDir(t)
	code := cmdCampaignPublish(strings.NewReader(""), &out, &errOut,
		[]string{"--dir", publicCampaignCopy(t), "--data-dir", data, "--yes"})
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "published campaign") || !strings.Contains(out.String(), "dataset") {
		t.Fatalf("output lacks the plan or the ids: %q", out.String())
	}
	if n := eventCount(t, data); n != 2 {
		t.Fatalf("stored %d events, want campaign.create and task.create", n)
	}
}

func TestCampaignPublishRefusesPrivateContentEvenWithYes(t *testing.T) {
	var out, errOut bytes.Buffer
	data := nodeDir(t)
	// Build the private/ content explicitly: the repository's private/ directory is
	// gitignored, so a clean checkout (CI) has none and this test used to pass only
	// on a machine that happened to hold the held-out answers.
	dir := publicCampaignCopy(t)
	if err := os.MkdirAll(filepath.Join(dir, "private"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "private", "heldout_answers.jsonl"), []byte("{\"id\":\"x\",\"answer\":\"y\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := cmdCampaignPublish(strings.NewReader("y\n"), &out, &errOut,
		[]string{"--dir", dir, "--data-dir", data, "--yes"})
	if code != 1 {
		t.Fatalf("exit %d, want 1 for a campaign with private/", code)
	}
	if n := eventCount(t, data); n != 0 {
		t.Fatalf("%d events stored for a refused campaign", n)
	}
}

func TestConfirmPromptAcceptsOnlyYes(t *testing.T) {
	cases := map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "yes please\n": false}
	for in, want := range cases {
		var out bytes.Buffer
		if got := confirmPrompt(strings.NewReader(in), &out, "ok? "); got != want {
			t.Fatalf("input %q: got %v, want %v", in, got, want)
		}
	}
}

// goldBundleFiles writes one checked-format bundle per dev task, answering with the public key.
func goldBundleFiles(t *testing.T, dir string) []string {
	t.Helper()
	c, err := eval.LoadCampaign(cliCampaign)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, task := range c.Splits["dev"].Tasks {
		answer := c.DevAnswers[task.TaskID]
		digest := "sha256:" + sha256Hex(answer)
		b := participate.ResultBundle{
			Record: eval.Record{
				Schema: eval.ResultSchema, CampaignID: c.Manifest.CampaignID, ManifestDigest: c.ManifestDigest,
				TaskID: task.TaskID, SplitID: "dev", InputDigest: task.InputDigest, EvaluationDigest: c.EvaluationDigest,
				Arm: participate.ManualArm, Attempt: 1, ModelID: "human-entry",
				Outcome: "submitted", AnswerArtifactDigest: &digest, License: c.Manifest.License,
			},
			Provider: "human",
			Answer:   answer,
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, fmt.Sprintf("%s.json", task.TaskID))
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, path)
	}
	return files
}

// TestEvalGenerateThenScoreWithImportsReproducesReport runs the whole path through the CLI:
// generate with the none adapter, import one answer per dev task, score, and score again.
func TestEvalGenerateThenScoreWithImportsReproducesReport(t *testing.T) {
	t.Setenv("ABUNDANCE_WORKER_DIR", "../../worker")
	base := t.TempDir()
	gen := filepath.Join(base, "gen")
	var out, errOut bytes.Buffer
	data := nodeDir(t)
	if code := cmdEvalGenerate(&out, &errOut, []string{
		"--campaign", cliCampaign, "--adapter", "none", "--budget-tokens", "1000000",
		"--out", gen, "--data-dir", data, "--arms", "S1,S2,S3,S4",
	}); code != 0 {
		t.Fatalf("generate exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "NOTE: adapter none is a deterministic fixture") {
		t.Fatalf("fixture note missing: %q", out.String())
	}
	bundles := goldBundleFiles(t, base)
	args := []string{"--campaign", cliCampaign, "--submissions", gen}
	for _, b := range bundles {
		args = append(args, "--import-bundle", b)
	}
	reports := []string{}
	for i := 0; i < 2; i++ {
		var o, e bytes.Buffer
		runArgs := append([]string{"run"}, append(args, "--out", filepath.Join(base, fmt.Sprintf("run%d", i)))...)
		if code := cmdEval(&o, &e, runArgs); code != 0 {
			t.Fatalf("eval run exit %d: %s", code, e.String())
		}
		reports = append(reports, o.String())
	}
	// The bundle path differs by output directory; the label and report digest must not.
	if summary(reports[0]) != summary(reports[1]) {
		t.Fatalf("report differs between identical runs:\n%s\n%s", reports[0], reports[1])
	}
	if !strings.Contains(reports[0], "label: mixed-provenance") {
		t.Fatalf("expected mixed-provenance label, got %q", reports[0])
	}
}

func TestEvalImportRejectsWrongLicenseBeforeScoring(t *testing.T) {
	base := t.TempDir()
	files := goldBundleFiles(t, base)
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(raw, []byte(`"license":"CC0-1.0"`), []byte(`"license":"MIT"`), 1)
	if err := os.WriteFile(files[0], bad, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cmdEval(&out, &errOut, []string{"run", "--campaign", cliCampaign, "--submissions", base,
		"--out", filepath.Join(base, "o"), "--import-bundle", files[0]})
	if code == 0 || !strings.Contains(errOut.String(), "license") {
		t.Fatalf("wrong-licence bundle must be refused, exit %d: %s", code, errOut.String())
	}
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// summary keeps the label and report lines of `eval run` output.
func summary(out string) string {
	var keep []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "label:") || strings.HasPrefix(line, "report:") {
			keep = append(keep, line)
		}
	}
	return strings.Join(keep, "\n")
}
