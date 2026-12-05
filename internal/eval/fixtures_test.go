// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fixtureOrigin is written to origin.json of every generated fixture set. The
// report labels any set with this origin "fixture-only".
const fixtureOrigin = "fixture"

// fixtureAnswer returns the deterministic synthetic answer of one attempt. The
// pattern is fixed and written here, so the same campaign always produces the
// same files. These are not model outputs.
func fixtureAnswer(arm string, i int, attempt int64, gold string) (status, answer string) {
	switch arm {
	case "S1":
		switch {
		case i%8 == 7:
			return StatusSubmitted, "not-sure"
		case i%8 == 6:
			return StatusFailed, ""
		}
	case "S2", "S3":
		off := 0
		if arm == "S3" {
			off = 3
		}
		switch {
		case (i+int(attempt)+off)%7 == 0:
			return StatusTimeout, ""
		case (i+int(attempt)+off)%5 == 0:
			return StatusSubmitted, fmt.Sprintf("guess-%d", attempt)
		}
	case "S4":
		switch {
		case i%5 == 0:
			return StatusIncomplete, ""
		case i%9 == 8:
			return StatusSubmitted, "unclear"
		}
	}
	return StatusSubmitted, gold
}

// fixtureUsage returns deterministic token and latency values for one attempt.
// S4 spends more tokens, so the budget comparison has something to report.
func fixtureUsage(arm string, i int, status string) ResourceObserved {
	in := int64(120 + 3*i)
	out := int64(8 + (i*7)%20)
	if arm == "S4" {
		in *= 2
		out *= 2
	}
	ms := int64(900 + (i*37)%500)
	o := ResourceObserved{ElapsedMS: &ms, CostMicros: nil}
	if arm == "S4" && i%4 == 3 {
		// S4 leaves some token counts unmeasured, which must show as unknown.
		return o
	}
	o.InputTokens, o.OutputTokens = &in, &out
	return o
}

// buildFixtureSet writes a complete fixture submission set for one split into dir.
func buildFixtureSet(t *testing.T, c *Campaign, split, dir string, gold map[string]string) {
	t.Helper()
	sp := c.Splits[split]
	origin := map[string]string{"schema": OriginSchema, "origin": fixtureOrigin, "note": "SYNTHETIC FIXTURE: deterministic, not a model output"}
	mustWrite(t, filepath.Join(dir, "origin.json"), mustJSON(t, origin))
	for _, arm := range ArmIDs {
		spec := c.Prereg.Arms[arm]
		var lines []byte
		for i, task := range sp.Tasks {
			for att := int64(1); att <= spec.Attempts; att++ {
				status, answer := fixtureAnswer(arm, i, att, gold[task.TaskID])
				usage := fixtureUsage(arm, i, status)
				rec := Record{
					Schema:            ResultSchema,
					CampaignID:        c.Manifest.CampaignID,
					ManifestDigest:    c.ManifestDigest,
					TaskID:            task.TaskID,
					SplitID:           split,
					InputDigest:       task.InputDigest,
					EvaluationDigest:  c.EvaluationDigest,
					Arm:               arm,
					Attempt:           att,
					ModelID:           "fixture/" + arm + "-deterministic-v1",
					ResourceLimits:    ResourceLimits{MaxRuntimeSeconds: 60, MaxAPICostMicros: 0},
					ResourceObserved:  usage,
					Outcome:           status,
					License:           c.Manifest.License,
					VerificationState: "submitted",
				}
				if status == StatusSubmitted {
					body := []byte(answer + "\n")
					d := sha256Digest(body)
					rec.AnswerArtifactDigest = &d
					mustWrite(t, filepath.Join(dir, "artifacts", d[len("sha256:"):]), body)
				}
				b, err := json.Marshal(rec)
				if err != nil {
					t.Fatal(err)
				}
				lines = append(lines, b...)
				lines = append(lines, '\n')
			}
		}
		mustWrite(t, filepath.Join(dir, arm, "results.jsonl"), lines)
	}
}

// TestWriteCommittedDevFixtures regenerates the committed dev fixtures under
// campaigns/collective-eval-v1/submissions/dev. It only runs when
// ABUNDANCE_EVAL_WRITE_FIXTURES=1, so an ordinary test run never rewrites
// committed files. Held-out fixtures are never committed: they would publish
// held-out answers.
func TestWriteCommittedDevFixtures(t *testing.T) {
	if os.Getenv("ABUNDANCE_EVAL_WRITE_FIXTURES") != "1" {
		t.Skip("set ABUNDANCE_EVAL_WRITE_FIXTURES=1 to regenerate committed fixtures")
	}
	dir := filepath.Join("..", "..", "campaigns", "collective-eval-v1")
	c, err := LoadCampaign(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "submissions", "dev")
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	buildFixtureSet(t, c, "dev", out, c.DevAnswers)
}
