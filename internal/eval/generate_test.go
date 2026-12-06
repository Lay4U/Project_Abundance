// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/project-abundance/abundance/internal/policy"
)

const realCampaign = "../../campaigns/collective-eval-v1"

// requirePython skips a test that runs the Python worker when no interpreter is on PATH.
func requirePython(t *testing.T) string {
	t.Helper()
	py, err := exec.LookPath("python")
	if err != nil {
		t.Skip("python is not on PATH; the generator test needs the worker")
	}
	return py
}

// fakeOllama answers every /api/generate call on 127.0.0.1 with a deterministic
// reply and records each prompt it receives.
type fakeOllama struct {
	mu      sync.Mutex
	prompts []string
	srv     *httptest.Server
}

func newFakeOllama(t *testing.T) *fakeOllama {
	t.Helper()
	f := &fakeOllama{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Prompt string `json:"prompt"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.prompts = append(f.prompts, body.Prompt)
		n := len(f.prompts)
		f.mu.Unlock()
		reply := fmt.Sprintf("reply-%d", n)
		if strings.Contains(body.Prompt, "candidate answers") {
			reply = "review-final"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"response": reply})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOllama) captured() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.prompts...)
}

func ollamaConfig(base string) map[string]any {
	return map[string]any{
		"adapter":   "ollama",
		"timeout_s": 10.0,
		"ollama":    map[string]any{"base_url": base, "model": "fake", "max_output_tokens": 16},
	}
}

func TestGenerateCostFollowsConsentAndBudget(t *testing.T) {
	free := policy.Default()
	paid := policy.Default()
	paid.ExternalModel = true
	paid.DailyAPIUSD = 1.0
	noBudget := policy.Default()
	noBudget.ExternalModel = true

	cases := []struct {
		name     string
		consent  policy.Consent
		adapter  string
		max      int64
		want     int64
		wantErr  error // sentinel; nil with wantFail means any error
		wantFail bool
	}{
		{name: "none is free", consent: free, adapter: AdapterNone, want: 0},
		{name: "ollama is free", consent: free, adapter: AdapterOllama, want: 0},
		{name: "paid without scope", consent: free, adapter: AdapterOpenAICompatible, max: 500, wantErr: policy.ErrExternalModelScope},
		{name: "paid without daily budget", consent: noBudget, adapter: AdapterOpenAICompatible, max: 500, wantErr: policy.ErrPaidAdapterNoBudget},
		{name: "paid without a cap", consent: paid, adapter: AdapterOpenAICompatible, max: 0, wantFail: true},
		{name: "paid takes the smaller cap", consent: paid, adapter: AdapterOpenAICompatible, max: 500, want: 500},
		{name: "unknown adapter", consent: free, adapter: "shell", wantFail: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GenerateCost(tc.consent, tc.adapter, tc.max)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if tc.wantFail {
				if err == nil {
					t.Fatalf("expected refusal, got cost %d", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("cost = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestGenerateRefusesUnknownOrDependentArms(t *testing.T) {
	c, err := LoadCampaign(realCampaign)
	if err != nil {
		t.Fatal(err)
	}
	for _, arms := range [][]string{{"S9"}, {"S1", "S1"}, {}, {"S4"}} {
		if _, err := armPlan(c, arms); err == nil {
			t.Fatalf("armPlan(%v) accepted", arms)
		}
	}
	plan, err := armPlan(c, []string{"S3", "S4", "S1", "S2"})
	if err != nil {
		t.Fatal(err)
	}
	if plan["S2"] != 3 || plan["S3"] != 3 || plan["S1"] != 1 || plan["S4"] != 1 {
		t.Fatalf("declared attempts not read from preregistration: %v", plan)
	}
}

func TestGenerateNoneAdapterScoresAndRerunsIdentically(t *testing.T) {
	py := requirePython(t)
	base := t.TempDir()
	gen := filepath.Join(base, "generated")
	res, err := Generate(context.Background(), GenerateOptions{
		CampaignDir: realCampaign, Split: "dev", Adapter: AdapterNone,
		Arms: []string{"S1", "S2", "S3", "S4"}, BudgetTokens: 1_000_000, OutDir: gen,
		Python: py, WorkerDir: "../../worker", Config: map[string]any{"adapter": "none", "timeout_s": 10.0},
		MaxRuntimeSeconds: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Origin != "fixture" {
		t.Fatalf("none adapter must be labelled fixture, got %q", res.Origin)
	}
	wantAttempts := 24 * (1 + 3 + 3 + 1)
	if res.Attempts != wantAttempts {
		t.Fatalf("attempts = %d, want %d", res.Attempts, wantAttempts)
	}
	for _, f := range []string{"origin.json", GenerationFile, "S1/results.jsonl", "S4/results.jsonl"} {
		if _, err := os.Stat(filepath.Join(gen, f)); err != nil {
			t.Fatalf("missing %s: %v", f, err)
		}
	}

	first := runReport(t, realCampaign, gen, filepath.Join(base, "run1"), nil)
	second := runReport(t, realCampaign, gen, filepath.Join(base, "run2"), nil)
	if first != second {
		t.Fatalf("report hash differs between identical runs: %s vs %s", first, second)
	}
}

func TestGenerateNeverSendsReferenceAnswersAndS4SeesOnlyCandidates(t *testing.T) {
	c, err := LoadCampaign(realCampaign)
	if err != nil {
		t.Fatal(err)
	}
	fake := newFakeOllama(t)
	gen := filepath.Join(t.TempDir(), "gen")
	_, err = Generate(context.Background(), GenerateOptions{
		CampaignDir: realCampaign, Split: "dev", Adapter: AdapterOllama,
		Arms: []string{"S1", "S2", "S3", "S4"}, BudgetTokens: 1_000_000, OutDir: gen,
		Python: requirePython(t), WorkerDir: "../../worker", Config: ollamaConfig(fake.srv.URL),
		MaxRuntimeSeconds: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	prompts := fake.captured()
	if len(prompts) != 24*(1+3+3+1) {
		t.Fatalf("model calls = %d, want %d", len(prompts), 24*8)
	}
	for _, task := range c.Splits["dev"].Tasks {
		gold := c.DevAnswers[task.TaskID]
		question := task.Input["prompt"].(string)
		for _, p := range prompts {
			if !strings.Contains(p, question) {
				continue
			}
			if leaksToken(p, question, gold) {
				t.Fatalf("task %s: a prompt carries the reference answer %q: %q", task.TaskID, gold, p)
			}
		}
	}
	reviews := 0
	for _, p := range prompts {
		if !strings.Contains(p, "candidate answers") {
			continue
		}
		reviews++
		if !strings.Contains(p, "- reply-") {
			t.Fatalf("S4 review does not list S3 candidates: %q", p)
		}
	}
	if reviews != 24 {
		t.Fatalf("S4 reviews = %d, want 24", reviews)
	}
}

func TestGenerateStopsAtTokenBudget(t *testing.T) {
	py := requirePython(t)
	fake := newFakeOllama(t)
	gen := filepath.Join(t.TempDir(), "gen")
	_, err := Generate(context.Background(), GenerateOptions{
		CampaignDir: realCampaign, Split: "dev", Adapter: AdapterOllama,
		Arms: []string{"S1", "S2", "S3", "S4"}, BudgetTokens: 2_000, OutDir: gen,
		Python: py, WorkerDir: "../../worker", Config: ollamaConfig(fake.srv.URL),
		MaxRuntimeSeconds: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(gen, GenerationFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc generationDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Refused == 0 || doc.SpentTokensEstimated > doc.BudgetTokens {
		t.Fatalf("budget not enforced: %+v", doc)
	}
	if int(doc.Calls) != len(fake.captured()) {
		t.Fatalf("recorded calls %d, model saw %d", doc.Calls, len(fake.captured()))
	}
}

func TestGenerateRefusesNonEmptyOutputDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkOutDir(dir); err == nil {
		t.Fatal("a non-empty output directory must be refused")
	}
}

var scaffoldPattern = regexp.MustCompile(`reply-[0-9]+|review-final|\[variant [0-9]+\] |Answer with a short answer only\.|Question:|Answer:|Several independent attempts gave these candidate answers:|Give one final answer to the question below\.`)

// leaksToken reports whether the reference answer appears as a whole token in a
// prompt once the question text and the fixed scaffolding are removed.
func leaksToken(prompt, question, gold string) bool {
	rest := strings.Replace(prompt, question, " ", 1)
	rest = scaffoldPattern.ReplaceAllString(rest, " ")
	if gold == "" {
		return false
	}
	token := regexp.MustCompile(`(^|[^A-Za-z0-9-])` + regexp.QuoteMeta(gold) + `($|[^A-Za-z0-9])`)
	return token.MatchString(rest)
}

// runReport scores a submission set (plus optional imports) into a new directory
// and returns the report.json digest.
func runReport(t *testing.T, campaign, subs, out string, imports []Imported) string {
	t.Helper()
	res, err := Run(Options{CampaignDir: campaign, SubmissionsDir: subs, OutDir: out, Split: "dev", Imported: imports})
	if err != nil {
		t.Fatal(err)
	}
	return res.ReportSHA256
}

// goldImports makes one correct manual answer per dev task, as a checked bundle would give.
func goldImports(t *testing.T, c *Campaign) []Imported {
	t.Helper()
	var out []Imported
	for _, task := range c.Splits["dev"].Tasks {
		answer := c.DevAnswers[task.TaskID]
		digest := sha256Digest([]byte(answer))
		rec := Record{
			Schema: ResultSchema, CampaignID: c.Manifest.CampaignID, ManifestDigest: c.ManifestDigest,
			TaskID: task.TaskID, SplitID: "dev", InputDigest: task.InputDigest, EvaluationDigest: c.EvaluationDigest,
			Arm: ManualArm, Attempt: 1, ModelID: "human", ResourceLimits: ResourceLimits{MaxRuntimeSeconds: 0},
			Outcome: StatusSubmitted, AnswerArtifactDigest: &digest, License: c.Manifest.License,
			VerificationState: "submitted",
		}
		out = append(out, Imported{Record: rec, Answer: answer})
	}
	return out
}

func TestImportedManualResultsAreScoredAndReproduce(t *testing.T) {
	py := requirePython(t)
	c, err := LoadCampaign(realCampaign)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	gen := filepath.Join(base, "gen")
	if _, err := Generate(context.Background(), GenerateOptions{
		CampaignDir: realCampaign, Split: "dev", Adapter: AdapterNone,
		Arms: []string{"S1", "S2", "S3", "S4"}, BudgetTokens: 1_000_000, OutDir: gen,
		Python: py, WorkerDir: "../../worker", Config: map[string]any{"adapter": "none", "timeout_s": 10.0},
		MaxRuntimeSeconds: 10,
	}); err != nil {
		t.Fatal(err)
	}
	imports := goldImports(t, c)
	first := runReport(t, realCampaign, gen, filepath.Join(base, "mixed1"), imports)
	second := runReport(t, realCampaign, gen, filepath.Join(base, "mixed2"), imports)
	if first != second {
		t.Fatalf("mixed run not reproducible: %s vs %s", first, second)
	}
	// Rescoring the bundle's own submissions/ must give the same report.
	rescored := runReport(t, filepath.Join(base, "mixed1", "campaign"), filepath.Join(base, "mixed1", "submissions"), filepath.Join(base, "rescore"), nil)
	if rescored != first {
		t.Fatalf("rescoring the bundle changed the report: %s vs %s", rescored, first)
	}

	raw, err := os.ReadFile(filepath.Join(base, "mixed1", "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	var manual *ArmReport
	for i := range rep.Arms {
		if rep.Arms[i].Arm == ManualArm {
			manual = &rep.Arms[i]
		}
	}
	if manual == nil {
		t.Fatal("report has no manual arm")
	}
	if manual.Provenance != "manual-import" || rep.Label != "mixed-provenance" {
		t.Fatalf("provenance not marked: arm %q label %q", manual.Provenance, rep.Label)
	}
	if manual.TaskOutcomes.Correct != 24 {
		t.Fatalf("gold manual answers should all be correct, got %+v", manual.TaskOutcomes)
	}
	for _, arm := range rep.Arms {
		if arm.Arm != ManualArm && arm.Provenance != "fixture" {
			t.Fatalf("generated arm %s has provenance %q", arm.Arm, arm.Provenance)
		}
	}
	if !bytes.Contains(raw, []byte(`"provenance": "manual-import"`)) {
		t.Fatal("report.json lacks the manual-import provenance mark")
	}
}

func TestManualArmNeedsEveryTaskOnce(t *testing.T) {
	c, err := LoadCampaign(realCampaign)
	if err != nil {
		t.Fatal(err)
	}
	imports := goldImports(t, c)
	if err := addImported(&SubmissionSet{Records: map[string][]Record{}, Artifacts: map[string][]byte{}, Files: map[string][]byte{}}, imports[:1]); err != nil {
		t.Fatalf("adding one answer must succeed: %v", err)
	}
	set := &SubmissionSet{Records: map[string][]Record{}, Artifacts: map[string][]byte{}, Files: map[string][]byte{}}
	if err := addImported(set, imports); err != nil {
		t.Fatal(err)
	}
	if err := addImported(set, imports); err == nil {
		t.Fatal("a second manual arm must be refused")
	}
}
