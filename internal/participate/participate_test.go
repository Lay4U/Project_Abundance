// SPDX-License-Identifier: Apache-2.0

package participate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// campaignDir is the synthetic collective-eval-v1 campaign in the repository.
const campaignDir = "../../campaigns/collective-eval-v1"

func loadCampaign(t *testing.T) *eval.Campaign {
	t.Helper()
	c, err := LoadCampaign(campaignDir)
	if err != nil {
		t.Fatalf("loading campaign: %v", err)
	}
	return c
}

// answerKeys returns every answer string the campaign holds, public and held-out.
func answerKeys(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, rel := range []string{"dev/answers.jsonl", "private/heldout_answers.jsonl"} {
		raw, err := os.ReadFile(filepath.Join(campaignDir, rel))
		if err != nil {
			t.Skipf("answer file %s not present: %v", rel, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			var a struct {
				Answer string `json:"answer"`
			}
			if strings.TrimSpace(line) == "" {
				continue
			}
			if err := json.Unmarshal([]byte(line), &a); err != nil {
				t.Fatalf("%s: %v", rel, err)
			}
			if len(a.Answer) >= 4 {
				out = append(out, a.Answer)
			}
		}
	}
	return out
}

func TestExportNeverContainsAnswersCanaryOrPrivateFiles(t *testing.T) {
	c := loadCampaign(t)
	ids := []string{c.Splits["dev"].Tasks[0].TaskID, c.Splits["heldout"].Tasks[0].TaskID}
	for _, id := range ids {
		raw, doc, err := ExportTask(c, id)
		if err != nil {
			t.Fatalf("export %s: %v", id, err)
		}
		text := string(raw)
		if strings.Contains(text, c.Manifest.Canary) || strings.Contains(text, "ABUNDANCE-EVAL-CANARY") {
			t.Fatalf("export of %s contains the canary", id)
		}
		if strings.Contains(text, `"canary"`) || strings.Contains(text, `"answer"`) {
			t.Fatalf("export of %s carries a canary or answer field", id)
		}
		for _, a := range answerKeys(t) {
			if strings.Contains(text, a) {
				t.Fatalf("export of %s contains an answer string", id)
			}
		}
		if doc.InputDigest == "" || doc.ManifestDigest != c.ManifestDigest || doc.License != c.Manifest.License {
			t.Fatalf("export of %s lacks its digests or license: %+v", id, doc)
		}
	}
}

func TestExportRefusesAnUnknownTask(t *testing.T) {
	_, _, err := ExportTask(loadCampaign(t), "no-such-task")
	if !errors.Is(err, ErrNoSuchTask) {
		t.Fatalf("want ErrNoSuchTask, got %v", err)
	}
}

// bundleFor builds a valid abundance-eval-result/1 bundle for dev task d01, then
// applies mutate so each test breaks exactly one thing.
func bundleFor(t *testing.T, c *eval.Campaign, mutate func(map[string]any)) []byte {
	t.Helper()
	answer := "42"
	sum := sha256.Sum256([]byte(answer))
	task := c.Splits["dev"].Tasks[0]
	b := map[string]any{
		"schema":                 eval.ResultSchema,
		"campaign_id":            c.Manifest.CampaignID,
		"manifest_digest":        c.ManifestDigest,
		"evaluation_digest":      c.EvaluationDigest,
		"task_id":                task.TaskID,
		"split_id":               "dev",
		"input_digest":           task.InputDigest,
		"arm":                    ManualArm,
		"attempt":                1,
		"model_id":               "local-test-model",
		"provider":               "manual-test",
		"provider_version":       nil,
		"resource_limits":        map[string]any{"max_runtime_seconds": 60, "max_api_cost_micros": 0},
		"resource_observed":      map[string]any{"input_tokens": nil, "output_tokens": nil, "elapsed_ms": nil, "cost_micros": nil},
		"outcome":                "submitted",
		"answer_artifact_digest": "sha256:" + hex.EncodeToString(sum[:]),
		"license":                c.Manifest.License,
		"answer":                 answer,
	}
	if mutate != nil {
		mutate(b)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestImportAcceptsAValidBundle(t *testing.T) {
	c := loadCampaign(t)
	if _, err := CheckResult(c, bundleFor(t, c, nil)); err != nil {
		t.Fatalf("valid bundle refused: %v", err)
	}
}

func TestImportRejectsBadInputs(t *testing.T) {
	c := loadCampaign(t)
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"bad answer hash", func(b map[string]any) { b["answer_artifact_digest"] = "sha256:" + strings.Repeat("0", 64) }},
		{"input digest mismatch", func(b map[string]any) { b["input_digest"] = "sha256:" + strings.Repeat("1", 64) }},
		{"manifest digest mismatch", func(b map[string]any) { b["manifest_digest"] = "sha256:" + strings.Repeat("2", 64) }},
		{"missing license", func(b map[string]any) { delete(b, "license") }},
		{"wrong license", func(b map[string]any) { b["license"] = "All-Rights-Reserved" }},
		{"secret-bearing answer", func(b map[string]any) {
			answer := "sk-abcdefghijklmnopqrstuvwx"
			sum := sha256.Sum256([]byte(answer))
			b["answer"] = answer
			b["answer_artifact_digest"] = "sha256:" + hex.EncodeToString(sum[:])
		}},
		{"e-mail in answer", func(b map[string]any) {
			answer := "contact ops@example.org"
			sum := sha256.Sum256([]byte(answer))
			b["answer"] = answer
			b["answer_artifact_digest"] = "sha256:" + hex.EncodeToString(sum[:])
		}},
		{"canary in answer", func(b map[string]any) {
			answer := c.Manifest.Canary
			sum := sha256.Sum256([]byte(answer))
			b["answer"] = answer
			b["answer_artifact_digest"] = "sha256:" + hex.EncodeToString(sum[:])
		}},
		{"unknown schema", func(b map[string]any) { b["schema"] = "abundance-eval-result/9" }},
		{"unknown field", func(b map[string]any) { b["extra"] = "x" }},
		{"not an attributable arm", func(b map[string]any) { b["arm"] = "S1" }},
		{"claims verification", func(b map[string]any) { b["verification_state"] = "reproduced" }},
		{"no model named", func(b map[string]any) { b["model_id"] = "" }},
		{"task not in campaign", func(b map[string]any) { b["task_id"] = "zz99" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CheckResult(c, bundleFor(t, c, tc.mutate))
			if !errors.Is(err, ErrRejected) {
				t.Fatalf("want rejection, got %v", err)
			}
		})
	}
}

func TestRecordedEventIsSignedAndItsArtifactMatches(t *testing.T) {
	ctx := context.Background()
	c := loadCampaign(t)
	dir := t.TempDir()
	id, err := p2p.LoadOrCreateIdentity(filepath.Join(dir, "node.key"))
	if err != nil {
		t.Fatal(err)
	}
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := store.OpenIndex(ctx, filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	raw := bundleFor(t, c, nil)
	checked, err := CheckResult(c, raw)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := Record(ctx, idx, id, checked)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := idx.Event(ctx, ev.EventID)
	if err != nil {
		t.Fatalf("event not stored: %v", err)
	}
	if err := protocol.Verify(stored); err != nil {
		t.Fatalf("stored event does not verify: %v", err)
	}
	if stored.Kind != protocol.KindResultSubmitted || stored.Payload["adapter"] != "manual" {
		t.Fatalf("unexpected event: kind %s adapter %v", stored.Kind, stored.Payload["adapter"])
	}
	ref, ok := stored.Payload["artifact_manifest"].(string)
	if !ok {
		t.Fatal("event has no artifact_manifest")
	}
	hash, ok := protocol.ArtifactAddress(ref)
	if !ok {
		t.Fatalf("bad artifact reference %q", ref)
	}
	got, err := idx.ArtifactBytes(ctx, hash)
	if err != nil {
		t.Fatalf("bundle artifact not held: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("stored artifact differs from the checked bundle bytes")
	}
}
