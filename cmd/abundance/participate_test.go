// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
)

const cliCampaign = "../../campaigns/collective-eval-v1"

// writeBundle writes a valid manual result bundle for dev task d01 and returns its path.
func writeBundle(t *testing.T, dir string) string {
	t.Helper()
	c, err := eval.LoadCampaign(cliCampaign)
	if err != nil {
		t.Fatal(err)
	}
	task := c.Splits["dev"].Tasks[0]
	sum := sha256.Sum256([]byte("42"))
	b := map[string]any{
		"schema":                 eval.ResultSchema,
		"campaign_id":            c.Manifest.CampaignID,
		"manifest_digest":        c.ManifestDigest,
		"evaluation_digest":      c.EvaluationDigest,
		"task_id":                task.TaskID,
		"split_id":               "dev",
		"input_digest":           task.InputDigest,
		"arm":                    "manual",
		"attempt":                1,
		"model_id":               "local-test-model",
		"provider":               "manual-test",
		"provider_version":       nil,
		"resource_limits":        map[string]any{"max_runtime_seconds": 60, "max_api_cost_micros": 0},
		"resource_observed":      map[string]any{"input_tokens": nil, "output_tokens": nil, "elapsed_ms": nil, "cost_micros": nil},
		"outcome":                "submitted",
		"answer_artifact_digest": "sha256:" + hex.EncodeToString(sum[:]),
		"license":                c.Manifest.License,
		"answer":                 "42",
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "bundle.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// nodeDir makes a data directory that holds a node key, as `abundance init` would.
func nodeDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := p2p.LoadOrCreateIdentity(filepath.Join(dir, keyFileName)); err != nil {
		t.Fatal(err)
	}
	return dir
}

// eventCount reads how many events the node's index holds.
func eventCount(t *testing.T, dir string) int {
	t.Helper()
	ctx := context.Background()
	cas, err := store.NewCAS(filepath.Join(dir, casName))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := store.OpenIndex(ctx, filepath.Join(dir, indexName), cas)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	n, err := idx.Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestResultImportRefusesWithoutConfirmation(t *testing.T) {
	dir := nodeDir(t)
	bundle := writeBundle(t, t.TempDir())
	var out, errOut bytes.Buffer
	code := cmdResult(strings.NewReader("n\n"), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir})
	if code == 0 {
		t.Fatal("import without confirmation must fail")
	}
	if !strings.Contains(errOut.String(), "confirmation required") {
		t.Fatalf("refusal not explained: %q", errOut.String())
	}
	if n := eventCount(t, dir); n != 0 {
		t.Fatalf("refused import stored %d events", n)
	}
}

func TestResultImportRefusesWhenStdinIsEmpty(t *testing.T) {
	dir := nodeDir(t)
	bundle := writeBundle(t, t.TempDir())
	var out, errOut bytes.Buffer
	code := cmdResult(strings.NewReader(""), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir})
	if code == 0 || eventCount(t, dir) != 0 {
		t.Fatalf("empty input must not confirm: code %d", code)
	}
}

func TestResultImportAcceptsTypedYesAndStoresOneEvent(t *testing.T) {
	dir := nodeDir(t)
	bundle := writeBundle(t, t.TempDir())
	var out, errOut bytes.Buffer
	code := cmdResult(strings.NewReader("y\n"), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir})
	if code != 0 {
		t.Fatalf("confirmed import failed (%d): %s", code, errOut.String())
	}
	if n := eventCount(t, dir); n != 1 {
		t.Fatalf("want 1 event, have %d", n)
	}
	if !strings.Contains(out.String(), "imported result event sha256:") {
		t.Fatalf("event id not printed: %q", out.String())
	}
}

func TestResultImportWithYesNeedsNoPrompt(t *testing.T) {
	dir := nodeDir(t)
	bundle := writeBundle(t, t.TempDir())
	var out, errOut bytes.Buffer
	code := cmdResult(strings.NewReader(""), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir, "--yes"})
	if code != 0 {
		t.Fatalf("--yes import failed (%d): %s", code, errOut.String())
	}
	if n := eventCount(t, dir); n != 1 {
		t.Fatalf("want 1 event, have %d", n)
	}
}

func TestResultImportRejectedBundleStoresNothingEvenWithYes(t *testing.T) {
	dir := nodeDir(t)
	bundle := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bundle, []byte(`{"schema":"abundance-eval-result/9"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := cmdResult(strings.NewReader(""), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir, "--yes"})
	if code == 0 || eventCount(t, dir) != 0 {
		t.Fatalf("rejected bundle must not be stored: code %d", code)
	}
	if !strings.Contains(errOut.String(), "unknown schema") {
		t.Fatalf("schema refusal not explained: %q", errOut.String())
	}
}

func TestTaskExportWritesOnlyPublicInputAndNeverOverwrites(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "d01.json")
	var out, errOut bytes.Buffer
	args := []string{"export", "d01", "--campaign", cliCampaign, "--out", dest}
	if code := cmdTask(&out, &errOut, args); code != 0 {
		t.Fatalf("export failed (%d): %s", code, errOut.String())
	}
	raw, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "canary") || strings.Contains(string(raw), `"answer"`) {
		t.Fatal("export carries a canary or answer")
	}
	if code := cmdTask(&out, &errOut, args); code == 0 {
		t.Fatal("an existing export file must not be overwritten")
	}
}

func TestCampaignInspectIsReadOnlyAndPrintsNoAnswers(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := cmdCampaign(strings.NewReader(""), &out, &errOut, []string{"inspect", cliCampaign}); code != 0 {
		t.Fatalf("inspect failed: %s", errOut.String())
	}
	text := out.String()
	for _, want := range []string{"manifest", "evaluation", "license", "canary", "verification"} {
		if !strings.Contains(text, want) {
			t.Fatalf("inspect output lacks %q", want)
		}
	}
	c, err := eval.LoadCampaign(cliCampaign)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, c.Manifest.Canary) {
		t.Fatal("inspect printed the canary value")
	}
}

func TestVerifyPrintsManualScopeBeforeRefusing(t *testing.T) {
	dir := nodeDir(t)
	bundle := writeBundle(t, t.TempDir())
	var out, errOut bytes.Buffer
	if code := cmdResult(strings.NewReader("y\n"), &out, &errOut,
		[]string{"import", "--bundle", bundle, "--campaign", cliCampaign, "--data-dir", dir}); code != 0 {
		t.Fatalf("import failed: %s", errOut.String())
	}
	var id string
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.HasPrefix(line, "check with: abundance verify ") {
			id = strings.TrimPrefix(line, "check with: abundance verify ")
		}
	}
	if id == "" {
		t.Fatalf("no event id in output: %q", out.String())
	}
	out.Reset()
	errOut.Reset()
	code := cmdVerify(context.Background(), &out, &errOut, []string{id, "--data-dir", dir})
	if code == 0 {
		t.Fatal("a manual result must not verify as reproduced")
	}
	if !strings.Contains(out.String(), "manual answer") {
		t.Fatalf("scope not printed: %q", out.String())
	}
}
