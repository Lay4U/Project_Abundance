// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/project-abundance/abundance/internal/policy"
)

const (
	genPlanSchema = "abundance-eval-gen-plan/1"
	genOutSchema  = "abundance-eval-gen-out/1"
	// GenerationSchema is the schema of generation.json.
	GenerationSchema = "abundance-eval-generation/1"
)

// Adapter names accepted by the generator. They are the worker's adapters; the
// generator adds no adapter of its own.
const (
	AdapterNone             = "none"
	AdapterOllama           = "ollama"
	AdapterOpenAICompatible = "openai-compatible"
)

// GenerateOptions describe one generation run. Config is the worker config object
// (adapter section, timeouts, paid flags); the CLI builds it after the consent check.
type GenerateOptions struct {
	CampaignDir       string
	Split             string
	Adapter           string
	Arms              []string
	BudgetTokens      int64
	OutDir            string
	Python            string
	WorkerDir         string
	Config            map[string]any
	MaxRuntimeSeconds int64
	MaxAPICostMicros  int64
}

// GenerateResult summarizes a generation run.
type GenerateResult struct {
	OutDir      string
	Origin      string
	Attempts    int
	Calls       int64
	Refused     int64
	SpentTokens int64
}

// GenerateCost applies the consent and budget rules to a generation request and
// returns the per-task API cost cap. Free adapters cost 0 and need no consent.
// A paid adapter needs the external_model scope, a daily budget above zero, and
// an explicit maximum, and gets the smaller of the two.
func GenerateCost(consent policy.Consent, adapter string, maxCostMicros int64) (int64, error) {
	switch adapter {
	case AdapterNone, AdapterOllama:
		return 0, nil
	case AdapterOpenAICompatible:
		if err := consent.Validate(); err != nil {
			return 0, err
		}
		if !consent.ExternalModel {
			return 0, policy.ErrExternalModelScope
		}
		daily := policy.MicrosFromUSD(consent.DailyAPIUSD)
		if daily == 0 {
			return 0, policy.ErrPaidAdapterNoBudget
		}
		if maxCostMicros <= 0 {
			return 0, errors.New("eval generate: a paid adapter needs --max-api-cost-micros above zero")
		}
		return min(daily, maxCostMicros), nil
	}
	return 0, fmt.Errorf("eval generate: unknown adapter %q", adapter)
}

// Generate runs the arms the caller asked for on one split and writes a
// submission set to OutDir. It never reads reference answers: the plan carries
// only each task's public prompt.
func Generate(ctx context.Context, opts GenerateOptions) (GenerateResult, error) {
	c, err := LoadCampaign(opts.CampaignDir)
	if err != nil {
		return GenerateResult{}, err
	}
	sp, ok := c.Splits[opts.Split]
	if !ok {
		return GenerateResult{}, wrap(ErrSplit, "campaign has no split %q", opts.Split)
	}
	arms, err := armPlan(c, opts.Arms)
	if err != nil {
		return GenerateResult{}, err
	}
	items, err := generatorItems(sp)
	if err != nil {
		return GenerateResult{}, err
	}
	if err := checkOutDir(opts.OutDir); err != nil {
		return GenerateResult{}, err
	}
	out, err := runGenerator(ctx, opts, arms, items)
	if err != nil {
		return GenerateResult{}, err
	}
	if err := checkGenerated(out, arms, items, opts.BudgetTokens); err != nil {
		return GenerateResult{}, err
	}
	origin := "model"
	if opts.Adapter == AdapterNone {
		origin = "fixture"
	}
	return writeGenerated(c, sp, opts, arms, out, origin)
}

// armPlan validates the requested arms against the preregistration and returns
// the declared attempts of each. S4 reviews S3, so it needs S3.
func armPlan(c *Campaign, requested []string) (map[string]int64, error) {
	arms := map[string]int64{}
	for _, arm := range requested {
		if !contains(ArmIDs, arm) {
			return nil, fmt.Errorf("eval generate: unknown arm %q (want S1,S2,S3,S4)", arm)
		}
		if _, dup := arms[arm]; dup {
			return nil, fmt.Errorf("eval generate: arm %s requested twice", arm)
		}
		spec, ok := c.Prereg.Arms[arm]
		if !ok || spec.Attempts < 1 {
			return nil, wrap(ErrPreregistration, "arm %s has no declared attempts", arm)
		}
		arms[arm] = spec.Attempts
	}
	if len(arms) == 0 {
		return nil, errors.New("eval generate: no arms requested")
	}
	if _, ok := arms["S4"]; ok {
		if _, ok := arms["S3"]; !ok {
			return nil, errors.New("eval generate: S4 reviews the S3 candidates, so S3 must be requested too")
		}
	}
	return arms, nil
}

// genItem is the only task data the generator sends: an id and the public prompt.
type genItem struct {
	ID       string `json:"id"`
	Question string `json:"question"`
}

func generatorItems(sp *Split) ([]genItem, error) {
	items := make([]genItem, 0, len(sp.Tasks))
	for _, t := range sp.Tasks {
		prompt, ok := t.Input["prompt"].(string)
		if !ok || prompt == "" {
			return nil, fmt.Errorf("eval generate: task %s has no input prompt", t.TaskID)
		}
		items = append(items, genItem{ID: t.TaskID, Question: prompt})
	}
	return items, nil
}

// genAttempt is one attempt as the Python generator reports it.
type genAttempt struct {
	Arm             string  `json:"arm"`
	TaskID          string  `json:"task_id"`
	Attempt         int64   `json:"attempt"`
	PromptSHA256    string  `json:"prompt_sha256"`
	EstimatedTokens int64   `json:"estimated_tokens"`
	Answer          *string `json:"answer"`
	Status          string  `json:"status"`
	FailureCause    string  `json:"failure_cause"`
	ElapsedMS       *int64  `json:"elapsed_ms"`
	CostMicros      *int64  `json:"cost_micros"`
}

type genOutput struct {
	Schema          string       `json:"schema"`
	ModelID         string       `json:"model_id"`
	Provider        string       `json:"provider"`
	Adapter         string       `json:"adapter"`
	MaxOutputTokens int64        `json:"max_output_tokens"`
	Attempts        []genAttempt `json:"attempts"`
	Budget          genBudget    `json:"budget"`
}

type genBudget struct {
	BudgetTokens         int64  `json:"budget_tokens"`
	SpentTokensEstimated int64  `json:"spent_tokens_estimated"`
	Calls                int64  `json:"calls"`
	Refused              int64  `json:"refused"`
	TokensObserved       *int64 `json:"tokens_observed"`
}

// runGenerator writes the plan to a private temp directory, runs the worker's
// eval-gen entry point, and decodes its output with strict field checks.
func runGenerator(ctx context.Context, opts GenerateOptions, arms map[string]int64, items []genItem) (genOutput, error) {
	tmp, err := os.MkdirTemp("", "abundance-eval-gen-")
	if err != nil {
		return genOutput{}, fmt.Errorf("eval generate: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	plan := map[string]any{
		"schema":        genPlanSchema,
		"arms":          arms,
		"budget_tokens": opts.BudgetTokens,
		"items":         items,
		"config":        opts.Config,
	}
	planRaw, err := json.Marshal(plan)
	if err != nil {
		return genOutput{}, fmt.Errorf("eval generate: encoding plan: %w", err)
	}
	planPath := filepath.Join(tmp, "plan.json")
	outPath := filepath.Join(tmp, "attempts.json")
	if err := os.WriteFile(planPath, planRaw, 0o600); err != nil {
		return genOutput{}, fmt.Errorf("eval generate: writing plan: %w", err)
	}
	cmd := exec.CommandContext(ctx, opts.Python, "-B", "-m", "abundance_worker", "eval-gen",
		"--plan", planPath, "--out", outPath)
	cmd.Dir = opts.WorkerDir
	cmd.Env = os.Environ()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return genOutput{}, fmt.Errorf("eval generate: generator failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		return genOutput{}, fmt.Errorf("eval generate: reading output: %w", err)
	}
	var out genOutput
	if err := strictDecode(raw, &out); err != nil {
		return genOutput{}, wrap(ErrSchema, "generator output: %v", err)
	}
	if out.Schema != genOutSchema {
		return genOutput{}, wrap(ErrSchema, "generator output schema %q", out.Schema)
	}
	return out, nil
}

// checkGenerated confirms the generator did what the plan asked: every declared
// attempt exists once, submitted attempts carry an answer, and the budget held.
func checkGenerated(out genOutput, arms map[string]int64, items []genItem, budget int64) error {
	want := 0
	for _, n := range arms {
		want += int(n) * len(items)
	}
	if len(out.Attempts) != want {
		return wrap(ErrUnequalInputs, "generator returned %d attempts, plan declared %d", len(out.Attempts), want)
	}
	seen := map[string]bool{}
	for _, a := range out.Attempts {
		key := fmt.Sprintf("%s/%s/%d", a.Arm, a.TaskID, a.Attempt)
		if seen[key] {
			return wrap(ErrUnequalInputs, "duplicate attempt %s", key)
		}
		seen[key] = true
		switch a.Status {
		case StatusSubmitted:
			if a.Answer == nil {
				return wrap(ErrSchema, "submitted attempt %s has no answer", key)
			}
		case StatusFailed, StatusTimeout:
			if a.Answer != nil {
				return wrap(ErrSchema, "%s attempt %s carries an answer", a.Status, key)
			}
		default:
			return wrap(ErrSchema, "attempt %s status %q", key, a.Status)
		}
	}
	if out.Budget.SpentTokensEstimated > budget || out.Budget.BudgetTokens != budget {
		return wrap(ErrSchema, "generator budget record does not match the plan")
	}
	return nil
}

// generationDoc is generation.json: what was run and what it cost in tokens.
type generationDoc struct {
	Schema               string           `json:"schema"`
	CampaignID           string           `json:"campaign_id"`
	ManifestDigest       string           `json:"manifest_digest"`
	EvaluationDigest     string           `json:"evaluation_digest"`
	Split                string           `json:"split"`
	Adapter              string           `json:"adapter"`
	ModelID              string           `json:"model_id"`
	Provider             string           `json:"provider"`
	MaxOutputTokens      int64            `json:"max_output_tokens"`
	Arms                 map[string]int64 `json:"arms"`
	Tasks                int              `json:"tasks"`
	BudgetTokens         int64            `json:"budget_tokens"`
	SpentTokensEstimated int64            `json:"spent_tokens_estimated"`
	Calls                int64            `json:"calls"`
	Refused              int64            `json:"refused"`
	TokensObserved       *int64           `json:"tokens_observed"`
	MaxRuntimeSeconds    int64            `json:"max_runtime_seconds"`
	MaxAPICostMicros     int64            `json:"max_api_cost_micros"`
}

// writeGenerated writes origin.json, one results.jsonl per requested arm, the
// answer artifacts and generation.json. Records keep the plan's order.
func writeGenerated(c *Campaign, sp *Split, opts GenerateOptions, arms map[string]int64, out genOutput, origin string) (GenerateResult, error) {
	byKey := map[string]genAttempt{}
	for _, a := range out.Attempts {
		byKey[fmt.Sprintf("%s/%s/%d", a.Arm, a.TaskID, a.Attempt)] = a
	}
	artifacts := map[string][]byte{}
	perArm := map[string][]byte{}
	count := 0
	for _, arm := range ArmIDs {
		n, ok := arms[arm]
		if !ok {
			continue
		}
		var lines []byte
		for _, t := range sp.Tasks {
			for k := int64(1); k <= n; k++ {
				a := byKey[fmt.Sprintf("%s/%s/%d", arm, t.TaskID, k)]
				rec := Record{
					Schema:            ResultSchema,
					CampaignID:        c.Manifest.CampaignID,
					ManifestDigest:    c.ManifestDigest,
					TaskID:            t.TaskID,
					SplitID:           opts.Split,
					InputDigest:       t.InputDigest,
					EvaluationDigest:  c.EvaluationDigest,
					Arm:               arm,
					Attempt:           k,
					ModelID:           out.ModelID,
					ResourceLimits:    ResourceLimits{MaxRuntimeSeconds: opts.MaxRuntimeSeconds, MaxAPICostMicros: opts.MaxAPICostMicros},
					ResourceObserved:  ResourceObserved{ElapsedMS: a.ElapsedMS, CostMicros: a.CostMicros},
					Outcome:           a.Status,
					License:           c.Manifest.License,
					VerificationState: "submitted",
				}
				if a.Status == StatusSubmitted {
					digest := sha256Digest([]byte(*a.Answer))
					rec.AnswerArtifactDigest = &digest
					artifacts[strings.TrimPrefix(digest, "sha256:")] = []byte(*a.Answer)
				}
				body, err := json.Marshal(rec)
				if err != nil {
					return GenerateResult{}, fmt.Errorf("eval generate: encoding record: %w", err)
				}
				lines = append(lines, body...)
				lines = append(lines, '\n')
				count++
			}
		}
		perArm[arm] = lines
	}
	if err := os.MkdirAll(filepath.Join(opts.OutDir, "artifacts"), 0o755); err != nil {
		return GenerateResult{}, fmt.Errorf("eval generate: creating %s: %w", opts.OutDir, err)
	}
	originRaw, err := json.Marshal(originFile{Schema: OriginSchema, Origin: origin, Note: "generated by abundance eval generate; adapter " + opts.Adapter})
	if err != nil {
		return GenerateResult{}, err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, "origin.json"), append(originRaw, '\n'), 0o644); err != nil {
		return GenerateResult{}, err
	}
	for arm, lines := range perArm {
		if err := os.MkdirAll(filepath.Join(opts.OutDir, arm), 0o755); err != nil {
			return GenerateResult{}, err
		}
		if err := os.WriteFile(filepath.Join(opts.OutDir, arm, "results.jsonl"), lines, 0o644); err != nil {
			return GenerateResult{}, err
		}
	}
	for hexName, body := range artifacts {
		if err := os.WriteFile(filepath.Join(opts.OutDir, "artifacts", hexName), body, 0o644); err != nil {
			return GenerateResult{}, err
		}
	}
	doc := generationDoc{
		Schema: GenerationSchema, CampaignID: c.Manifest.CampaignID, ManifestDigest: c.ManifestDigest,
		EvaluationDigest: c.EvaluationDigest, Split: opts.Split, Adapter: opts.Adapter,
		ModelID: out.ModelID, Provider: out.Provider, MaxOutputTokens: out.MaxOutputTokens,
		Arms: arms, Tasks: len(sp.Tasks), BudgetTokens: out.Budget.BudgetTokens,
		SpentTokensEstimated: out.Budget.SpentTokensEstimated, Calls: out.Budget.Calls,
		Refused: out.Budget.Refused, TokensObserved: out.Budget.TokensObserved,
		MaxRuntimeSeconds: opts.MaxRuntimeSeconds, MaxAPICostMicros: opts.MaxAPICostMicros,
	}
	docRaw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return GenerateResult{}, err
	}
	if err := os.WriteFile(filepath.Join(opts.OutDir, GenerationFile), append(docRaw, '\n'), 0o644); err != nil {
		return GenerateResult{}, err
	}
	return GenerateResult{
		OutDir: opts.OutDir, Origin: origin, Attempts: count,
		Calls: out.Budget.Calls, Refused: out.Budget.Refused, SpentTokens: out.Budget.SpentTokensEstimated,
	}, nil
}

// checkOutDir refuses a non-empty output directory, so a generation never mixes with older attempts.
func checkOutDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("eval generate: reading %s: %w", dir, err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("eval generate: %s is not empty", dir)
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
