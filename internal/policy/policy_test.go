// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/protocol"
)

const goodInput = "9d6766faf716579a1fd744a9e6f0ce8a5f5ff988e4879a822dafd0ddb17c6520"

func goodPayload() map[string]any {
	return map[string]any{
		"executor":            ExactMatchEvalID,
		"executor_sha256":     ApprovedExecutors()[0].SHA256,
		"adapter":             AdapterNone,
		"artifact_hashes":     []any{goodInput},
		"max_runtime_seconds": int64(60),
		"max_api_cost_micros": int64(0),
	}
}

func TestDefaultIsZeroCostAndNoContribution(t *testing.T) {
	c := Default()
	if c.ContributionEnabled {
		t.Fatal("contribution must be off by default")
	}
	if c.DailyAPIUSD != 0 {
		t.Fatalf("daily_api_usd default = %v, want 0", c.DailyAPIUSD)
	}
	if len(c.AllowedExecutors) != 0 {
		t.Fatalf("no executor is allowed by default, got %v", c.AllowedExecutors)
	}
	if len(c.AllowedAdapters) != 1 || c.AllowedAdapters[0] != AdapterNone {
		t.Fatalf("default adapters = %v, want [none]", c.AllowedAdapters)
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("default must validate: %v", err)
	}
}

func TestLoadMissingFileIsTheDefaultAndSaveRoundTrips(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir)
	if err != nil {
		t.Fatalf("Load on empty dir: %v", err)
	}
	if c.ContributionEnabled || c.DailyAPIUSD != 0 {
		t.Fatalf("missing file must load the default, got %+v", c)
	}
	c.ContributionEnabled = true
	c.AllowedExecutors = []string{ExactMatchEvalID}
	c.DailyAPIUSD = 0.20
	if err := Save(dir, c); err != nil {
		t.Fatalf("Save: %v", err)
	}
	back, err := Load(dir)
	if err != nil {
		t.Fatalf("Load after Save: %v", err)
	}
	if !back.ContributionEnabled || back.DailyAPIUSD != 0.20 || back.AllowedExecutors[0] != ExactMatchEvalID {
		t.Fatalf("round trip lost data: %+v", back)
	}
}

func TestLoadRejectsUnknownFieldsInConsent(t *testing.T) {
	dir := t.TempDir()
	body := `{"contribution_enabled":true,"daily_api_usd":0,"max_minutes":5,"surprise":1}`
	if err := os.WriteFile(ConsentPath(dir), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("unknown consent field must be refused")
	}
}

func TestConsentValidationRefusesWideningValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Consent)
	}{
		{"negative budget", func(c *Consent) { c.DailyAPIUSD = -1 }},
		{"budget above cap", func(c *Consent) { c.DailyAPIUSD = 1000 }},
		{"zero minutes", func(c *Consent) { c.MaxMinutes = 0 }},
		{"unknown executor", func(c *Consent) { c.AllowedExecutors = []string{"shell-exec"} }},
		{"unknown adapter", func(c *Consent) { c.AllowedAdapters = []string{"shell"} }},
		{"ollama remote host", func(c *Consent) {
			c.AllowedAdapters = []string{AdapterOllama}
			c.Ollama = &OllamaConfig{BaseURL: "http://10.1.2.3:11434", Model: "m"}
		}},
		{"openai plain http remote", func(c *Consent) {
			c.AllowedAdapters = []string{AdapterOpenAICompatible}
			c.OpenAI = &OpenAIConfig{BaseURL: "http://api.example.com/v1", Model: "m", APIKeyEnv: "K"}
		}},
		{"openai without section", func(c *Consent) { c.AllowedAdapters = []string{AdapterOpenAICompatible} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Default()
			tt.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

func TestApprovedExecutorMustMatchIDAndHash(t *testing.T) {
	sha := ApprovedExecutors()[0].SHA256
	if _, err := ApprovedExecutor(ExactMatchEvalID, sha); err != nil {
		t.Fatalf("approved id+hash refused: %v", err)
	}
	if _, err := ApprovedExecutor("unknown-exec", sha); !errors.Is(err, ErrUnknownExecutor) {
		t.Fatalf("unknown id: got %v", err)
	}
	other := strings.Repeat("0", 64)
	if _, err := ApprovedExecutor(ExactMatchEvalID, other); !errors.Is(err, ErrExecutorHashMismatch) {
		t.Fatalf("wrong hash: got %v", err)
	}
}

// The pinned sha256 must be the real executor file. If someone edits the Python
// executor without updating the allowlist, this test fails.
func TestApprovedExecutorHashMatchesTheWorkerSource(t *testing.T) {
	path := filepath.Join("..", "..", "worker", "abundance_worker", "exact_match.py")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading executor source: %v", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != ApprovedExecutors()[0].SHA256 {
		t.Fatalf("executor source hash %s does not match the allowlist", got)
	}
}

func TestValidateTaskAcceptsOnlyTheFixedShape(t *testing.T) {
	spec, err := ValidateTask(goodPayload())
	if err != nil {
		t.Fatalf("good task refused: %v", err)
	}
	if spec.Executor != ExactMatchEvalID || spec.ArtifactHashes[0] != goodInput {
		t.Fatalf("decoded spec = %+v", spec)
	}
}

// A10: a remote task must never carry a command, a path outside the sandbox, an
// unknown executor, or a policy change.
func TestValidateTaskRefusesRemoteAttemptsToSteerExecution(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
		want   error
	}{
		{"arbitrary command", func(p map[string]any) { p["command"] = "rm -rf /" }, ErrForbiddenTaskField},
		{"shell string", func(p map[string]any) { p["shell"] = "sh -c id" }, ErrForbiddenTaskField},
		{"code payload", func(p map[string]any) { p["code"] = "import os" }, ErrForbiddenTaskField},
		{"file path outside sandbox", func(p map[string]any) { p["input_path"] = "../../secrets.env" }, ErrForbiddenTaskField},
		{"policy modification", func(p map[string]any) { p["consent"] = map[string]any{"daily_api_usd": 100} }, ErrForbiddenTaskField},
		{"unknown executor", func(p map[string]any) { p["executor"] = "exec-anything" }, ErrUnknownExecutor},
		{"executor hash mismatch", func(p map[string]any) { p["executor_sha256"] = strings.Repeat("1", 64) }, ErrExecutorHashMismatch},
		{"adapter not approved for executor", func(p map[string]any) { p["adapter"] = "shell" }, ErrAdapterUnapproved},
		{"unknown extra key", func(p map[string]any) { p["argv_extra"] = []any{"x"} }, ErrInvalidTask},
		{"input is a path not a hash", func(p map[string]any) { p["artifact_hashes"] = []any{"../etc/passwd"} }, ErrArtifactRefInvalid},
		{"two inputs", func(p map[string]any) { p["artifact_hashes"] = []any{goodInput, goodInput} }, ErrInvalidTask},
		{"runtime over cap", func(p map[string]any) { p["max_runtime_seconds"] = int64(999999) }, ErrInvalidTask},
		{"fractional cost is not representable", func(p map[string]any) { p["max_api_cost_micros"] = 0.5 }, ErrInvalidTask},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := goodPayload()
			tt.mutate(p)
			if _, err := ValidateTask(p); !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}

func TestEffectiveLimitsAreClampedByConsentNeverRaised(t *testing.T) {
	spec, err := ValidateTask(goodPayload())
	if err != nil {
		t.Fatal(err)
	}
	c := Default()
	c.ContributionEnabled = true
	c.AllowedExecutors = []string{ExactMatchEvalID}
	c.MaxMinutes = 1 // 60 s, stricter than the task's 60 s only by equality
	lim, err := EffectiveLimits(c, spec)
	if err != nil {
		t.Fatalf("EffectiveLimits: %v", err)
	}
	if lim.Runtime.Seconds() != 60 || lim.APICostMicros != 0 {
		t.Fatalf("limits = %+v", lim)
	}

	// A task that asks for a large paid budget cannot exceed the local daily cap.
	paid := goodPayload()
	paid["adapter"] = AdapterOpenAICompatible
	paid["max_api_cost_micros"] = int64(50_000_000)
	pspec, err := ValidateTask(paid)
	if err != nil {
		t.Fatal(err)
	}
	c.AllowedAdapters = []string{AdapterNone, AdapterOpenAICompatible}
	c.OpenAI = &OpenAIConfig{BaseURL: "https://api.example.com/v1", Model: "m", APIKeyEnv: "K"}
	c.DailyAPIUSD = 0.20
	if _, err := EffectiveLimits(c, pspec); !errors.Is(err, ErrExternalModelScope) {
		t.Fatalf("paid without external_model scope: got %v", err)
	}
	c.ExternalModel = true
	plim, err := EffectiveLimits(c, pspec)
	if err != nil {
		t.Fatalf("paid limits: %v", err)
	}
	if plim.APICostMicros != 200_000 {
		t.Fatalf("cost clamp = %d, want 200000 (local daily cap)", plim.APICostMicros)
	}
}

func TestEffectiveLimitsRefusePaidWithoutDailyBudgetAndWhenDisabled(t *testing.T) {
	paid := goodPayload()
	paid["adapter"] = AdapterOpenAICompatible
	spec, err := ValidateTask(paid)
	if err != nil {
		t.Fatal(err)
	}
	c := Default()
	c.ContributionEnabled = true
	c.AllowedExecutors = []string{ExactMatchEvalID}
	c.AllowedAdapters = []string{AdapterNone, AdapterOpenAICompatible}
	if _, err := EffectiveLimits(c, spec); !errors.Is(err, ErrPaidAdapterNoBudget) {
		t.Fatalf("zero daily budget: got %v", err)
	}
	c.ContributionEnabled = false
	if _, err := EffectiveLimits(c, spec); !errors.Is(err, ErrContributionDisabled) {
		t.Fatalf("disabled: got %v", err)
	}
}

func TestTaskKindsCannotCarryPolicyChangesAtProtocolLevel(t *testing.T) {
	// Policy is not an event kind, so the protocol refuses any policy-changing event outright.
	if protocol.KindAllowed("policy.update") {
		t.Fatal("policy.update must not be an allowed event kind")
	}
}

func TestApprovesCampaignReadsOnlyLocalList(t *testing.T) {
	c := Default()
	c.ApprovedCampaigns = []string{"sha256:" + strings.Repeat("a", 64)}
	if !c.ApprovesCampaign("sha256:" + strings.Repeat("a", 64)) {
		t.Fatal("listed campaign not approved")
	}
	if c.ApprovesCampaign("sha256:" + strings.Repeat("b", 64)) {
		t.Fatal("unlisted campaign approved")
	}
}

func TestCampaignApprovalAndVerifierTrustValidation(t *testing.T) {
	key := strings.Repeat("ab", 32)
	c := Default().WithCreator("sha256:"+strings.Repeat("a", 64), key)
	if got, ok := c.ApprovedCreator("sha256:" + strings.Repeat("a", 64)); !ok || got != key {
		t.Fatalf("ApprovedCreator = %q %v", got, ok)
	}
	if !c.ApprovesCampaign("sha256:" + strings.Repeat("a", 64)) {
		t.Fatalf("a bound campaign must count as approved")
	}
	c.ApprovedCampaigns = []string{"legacy"}
	if !c.IsLegacyApproval("legacy") || c.IsLegacyApproval("sha256:"+strings.Repeat("a", 64)) {
		t.Fatalf("IsLegacyApproval wrong")
	}
	c.TrustedVerifiers = []TrustedVerifier{{Key: key, Operator: "lab-a"}}
	if err := c.Validate(); err != nil {
		t.Fatalf("valid trust list: %v", err)
	}
	if c.VerifierOperators()[key] != "lab-a" {
		t.Fatalf("operator label lost")
	}
	for _, bad := range [][]TrustedVerifier{{{Key: "short"}}, {{Key: key}, {Key: key}}, {{Key: key, Operator: "bad label!"}}} {
		c.TrustedVerifiers = bad
		if err := c.Validate(); !errors.Is(err, ErrConsentInvalid) {
			t.Errorf("trust list %v accepted: %v", bad, err)
		}
	}
	if Default().VerifierOperators() == nil || len(Default().VerifierOperators()) != 0 {
		t.Fatalf("default trust list must be empty")
	}
}
