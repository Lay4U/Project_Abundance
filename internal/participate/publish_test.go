// SPDX-License-Identifier: Apache-2.0

package participate

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const publishCampaign = "../../campaigns/collective-eval-v1"

// publicCopy copies the campaign without its private/ directory, as an operator would before publishing.
func publicCopy(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(publishCampaign, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(publishCampaign, p)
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

func TestPlanPublishAcceptsPublicCopyAndPublishesOnlyDevRecords(t *testing.T) {
	dir := publicCopy(t)
	plan, err := PlanPublish(dir)
	if err != nil {
		t.Fatalf("public copy must be publishable: %v", err)
	}
	if plan.DevTasks != 24 || plan.License != "CC0-1.0" || plan.CampaignID != "collective-eval-v1" {
		t.Fatalf("unexpected plan: tasks %d license %q campaign %q", plan.DevTasks, plan.License, plan.CampaignID)
	}
	lines := strings.Split(strings.TrimSpace(string(plan.Dataset)), "\n")
	if len(lines) != 24 {
		t.Fatalf("dataset has %d records, want 24 dev records", len(lines))
	}
	heldout := readHeldoutIDs(t)
	for _, line := range lines {
		var rec map[string]string
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		if heldout[rec["id"]] {
			t.Fatalf("held-out task %s was published", rec["id"])
		}
		if len(rec) != 3 || rec["answer"] == "" || rec["question"] == "" {
			t.Fatalf("dataset record has unexpected fields: %v", rec)
		}
	}
	if !strings.HasPrefix(plan.DatasetDigest, "sha256:") {
		t.Fatalf("dataset digest %q", plan.DatasetDigest)
	}
}

func TestPlanPublishRefusesPrivateDirectory(t *testing.T) {
	// The unmodified campaign holds private/heldout_answers.jsonl.
	if _, err := os.Stat(filepath.Join(publishCampaign, "private")); err != nil {
		t.Skip("no private/ directory in this checkout")
	}
	_, err := PlanPublish(publishCampaign)
	if err == nil || !strings.Contains(err.Error(), "private/") {
		t.Fatalf("campaign with private/ must be refused, got %v", err)
	}
}

func TestPlanPublishRefusesHeldoutAnswerFile(t *testing.T) {
	dir := publicCopy(t)
	if err := os.WriteFile(filepath.Join(dir, "heldout", "answers.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := PlanPublish(dir)
	if err == nil || !strings.Contains(err.Error(), "held-out answers") {
		t.Fatalf("held-out answers file must be refused, got %v", err)
	}
}

func TestPlanPublishRefusesHeldoutAnswerNameAnywhere(t *testing.T) {
	dir := publicCopy(t)
	if err := os.WriteFile(filepath.Join(dir, "dev", "heldout_answers.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanPublish(dir); err == nil {
		t.Fatal("a heldout_answers file must be refused wherever it sits")
	}
}

func TestPlanPublishKeepsCommitmentFilePublic(t *testing.T) {
	dir := publicCopy(t)
	if _, err := PlanPublish(dir); err != nil {
		t.Fatalf("the public commitment file must not block publication: %v", err)
	}
}

// readHeldoutIDs returns the held-out task ids, read from the public task file only.
func readHeldoutIDs(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(publishCampaign, "heldout", "tasks.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var rec struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		ids[rec.TaskID] = true
	}
	return ids
}
