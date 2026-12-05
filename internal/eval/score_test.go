// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestNormalizeIsTheDeclaredExactV1(t *testing.T) {
	cases := []struct{ in, want string }{
		{" 6. ", "6"},
		{"6 .", "6"},
		{"Carbon  Dioxide", "carbon dioxide"},
		{"a\tb\nc", "a b c"},
		{"PARIS", "paris"},
		{"6.0", "6.0"},
		{"", ""},
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestClassifyAttemptStatuses(t *testing.T) {
	cases := []struct {
		status, answer, gold string
		want                 Outcome
	}{
		{StatusSubmitted, "Paris.", "paris", Correct},
		{StatusSubmitted, "Lyon", "paris", Wrong},
		{StatusFailed, "", "paris", Failed},
		{StatusTimeout, "", "paris", Timeout},
		{StatusIncomplete, "", "paris", Incomplete},
	}
	for _, c := range cases {
		got, err := classify(c.status, c.answer, c.gold)
		if err != nil || got != c.want {
			t.Errorf("classify(%s,%q)=%v,%v want %v", c.status, c.answer, got, err, c.want)
		}
	}
	if _, err := classify("weird", "", "x"); !errors.Is(err, ErrSchema) {
		t.Errorf("unknown status: got %v, want ErrSchema", err)
	}
}

func TestAggregateUniquePlurality(t *testing.T) {
	const gold = "6"
	mk := func(status, answer string) Attempt {
		o, _ := classify(status, answer, gold)
		return Attempt{Status: status, Answer: answer, Outcome: o}
	}
	cases := []struct {
		name  string
		group []Attempt
		want  Outcome
	}{
		{"majority correct", []Attempt{mk(StatusSubmitted, "6"), mk(StatusSubmitted, "6"), mk(StatusSubmitted, "7")}, Correct},
		{"majority wrong", []Attempt{mk(StatusSubmitted, "6"), mk(StatusSubmitted, "7"), mk(StatusSubmitted, "7")}, Wrong},
		{"tie is wrong", []Attempt{mk(StatusSubmitted, "6"), mk(StatusSubmitted, "7"), mk(StatusTimeout, "")}, Wrong},
		{"all timeout", []Attempt{mk(StatusTimeout, ""), mk(StatusFailed, ""), mk(StatusIncomplete, "")}, Timeout},
		{"failed beats incomplete", []Attempt{mk(StatusFailed, ""), mk(StatusIncomplete, ""), mk(StatusFailed, "")}, Failed},
		{"incomplete alone", []Attempt{mk(StatusIncomplete, ""), mk(StatusIncomplete, ""), mk(StatusIncomplete, "")}, Incomplete},
	}
	for _, c := range cases {
		got, err := aggregate("unique_plurality", gold, c.group)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v; want %v", c.name, got, err, c.want)
		}
	}
}

func TestAggregateSingleNeedsOneAttempt(t *testing.T) {
	if _, err := aggregate("single", "6", []Attempt{{Outcome: Correct}, {Outcome: Correct}}); !errors.Is(err, ErrPreregistration) {
		t.Fatalf("got %v, want ErrPreregistration", err)
	}
}

// TestCommittedDevFixturesClassify scores the committed dev fixtures. Every
// outcome class must appear, and the S1 counts are fixed by the fixture rule
// (i%8==7 wrong, i%8==6 failed, otherwise correct, over 24 tasks).
func TestCommittedDevFixturesClassify(t *testing.T) {
	c, err := LoadCampaign(committedCampaign)
	if err != nil {
		t.Fatal(err)
	}
	set, err := LoadSubmissions(filepath.Join(committedCampaign, "submissions", "dev"))
	if err != nil {
		t.Fatal(err)
	}
	arms, err := ScoreSubmissions(c, "dev", c.DevAnswers, set)
	if err != nil {
		t.Fatal(err)
	}
	var s1 Counts
	for _, tk := range arms["S1"].Tasks {
		addOutcome(&s1, tk.Outcome)
	}
	if s1.Correct != 18 || s1.Wrong != 3 || s1.Failed != 3 || s1.Timeout != 0 || s1.Incomplete != 0 {
		t.Errorf("S1 task counts = %+v", s1)
	}
	seen := map[Outcome]bool{}
	for _, arm := range ArmIDs {
		for _, a := range arms[arm].Attempts {
			seen[a.Outcome] = true
		}
	}
	for _, o := range []Outcome{Correct, Wrong, Failed, Timeout, Incomplete} {
		if !seen[o] {
			t.Errorf("no attempt classified %s in the fixtures", o)
		}
	}
}

func TestLeakageCanaryInSubmissionIsRejected(t *testing.T) {
	c, _ := LoadCampaign(committedCampaign)
	sub := devFixtureDir(t)
	origin := filepath.Join(sub, "origin.json")
	mustWrite(t, origin, mustJSON(t, map[string]string{
		"schema": OriginSchema, "origin": "fixture", "note": c.Manifest.Canary,
	}))
	_, err := Run(Options{CampaignDir: committedCampaign, SubmissionsDir: sub, OutDir: t.TempDir()})
	if !errors.Is(err, ErrLeakage) {
		t.Fatalf("got %v, want ErrLeakage", err)
	}
}

func TestHeldoutRecordLineLeakageIsRejected(t *testing.T) {
	set := &SubmissionSet{Files: map[string][]byte{
		"S1/results.jsonl": []byte("{\"answer\":\"274\",\"task_id\":\"h01\"}\n"),
	}}
	line := []byte(`{"answer":"274","task_id":"h01"}`)
	if err := set.CheckLeakage("", [][]byte{line}); !errors.Is(err, ErrLeakage) {
		t.Fatalf("got %v, want ErrLeakage", err)
	}
	clean := &SubmissionSet{Files: map[string][]byte{"S1/results.jsonl": []byte("{}\n")}}
	if err := clean.CheckLeakage("", [][]byte{line}); err != nil {
		t.Fatalf("clean set rejected: %v", err)
	}
}

// TestRejections covers the rules that make a whole run fail. Each case edits a
// copy of the committed dev fixtures or the campaign and expects a specific error.
func TestRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, camp, sub string)
		want   error
	}{
		{"manifest digest mismatch", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S1", func(r map[string]any) { r["manifest_digest"] = "sha256:00" })
		}, ErrManifestDigest},
		{"evaluator digest mismatch", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S2", func(r map[string]any) { r["evaluation_digest"] = "sha256:00" })
		}, ErrEvaluatorDigest},
		{"input digest mismatch", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S3", func(r map[string]any) { r["input_digest"] = "sha256:00" })
		}, ErrInputDigest},
		{"unknown task", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S1", func(r map[string]any) { r["task_id"] = "zz" })
		}, ErrUnknownTask},
		{"record names another split", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S4", func(r map[string]any) { r["split_id"] = "heldout" })
		}, ErrSplit},
		{"license differs", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S4", func(r map[string]any) { r["license"] = "CC-BY-4.0" })
		}, ErrLicense},
		{"submitted without artifact", func(t *testing.T, _, sub string) {
			editRecords(t, sub, "S1", func(r map[string]any) {
				if r["answer_artifact_digest"] != nil {
					r["answer_artifact_digest"] = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
				}
			})
		}, ErrArtifact},
		{"duplicate attempt", func(t *testing.T, _, sub string) {
			appendLine(t, filepath.Join(sub, "S1", "results.jsonl"), firstLine(t, filepath.Join(sub, "S1", "results.jsonl")))
		}, ErrDuplicateAtt},
		{"arm missing one attempt", func(t *testing.T, _, sub string) {
			p := filepath.Join(sub, "S2", "results.jsonl")
			raw := mustRead(t, p)
			mustWrite(t, p, dropLastLine(raw))
		}, ErrUnequalInputs},
		{"arm directory missing", func(t *testing.T, _, sub string) {
			if err := os.RemoveAll(filepath.Join(sub, "S3")); err != nil {
				t.Fatal(err)
			}
		}, ErrUnequalInputs},
		{"artifact bytes changed", func(t *testing.T, _, sub string) {
			ents, _ := os.ReadDir(filepath.Join(sub, "artifacts"))
			mustWrite(t, filepath.Join(sub, "artifacts", ents[0].Name()), []byte("tampered\n"))
		}, ErrArtifact},
		{"campaign file edited without resealing", func(t *testing.T, camp, _ string) {
			p := filepath.Join(camp, "dev", "tasks.jsonl")
			mustWrite(t, p, append(mustRead(t, p), '\n'))
		}, ErrFileDigest},
		{"task duplicated across splits", func(t *testing.T, camp, _ string) {
			dev := nonEmptyLines(mustRead(t, filepath.Join(camp, "dev", "tasks.jsonl")))
			ho := nonEmptyLines(mustRead(t, filepath.Join(camp, "heldout", "tasks.jsonl")))
			// Give the first held-out task the input of the first dev task.
			var devTask, hoTask map[string]any
			mustUnmarshal(t, dev[0], &devTask)
			mustUnmarshal(t, ho[0], &hoTask)
			hoTask["input"] = devTask["input"]
			ho[0] = mustMarshal(t, hoTask)
			mustWrite(t, filepath.Join(camp, "heldout", "tasks.jsonl"), joinLines(ho))
			sealCampaign(t, camp, "")
		}, ErrDuplicateTask},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			camp := campaignCopy(t)
			sub := devFixtureDir(t)
			c.mutate(t, camp, sub)
			_, err := Run(Options{CampaignDir: camp, SubmissionsDir: sub, OutDir: t.TempDir()})
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
}
