// SPDX-License-Identifier: Apache-2.0

// Package policy holds the rules that decide whether this node may run work for
// others: the local consent file, the approved-executor allowlist, and the
// strict validation of a task payload (DEVELOPMENT.md sections 6.4, 8 and 9).
//
// Consent is a local file on this machine. No protocol event can write it, so a
// remote campaign can ask for work but can never widen what this node allows.
package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"regexp"
	"slices"
)

// ConsentFileName is the file, inside the node's data directory, that holds consent.
const ConsentFileName = "consent.json"

// Adapter names. `none` is the deterministic cost-0 baseline; the other two are opt-in.
const (
	AdapterNone                   = "none"
	AdapterOllama                 = "ollama"
	AdapterOpenAICompatible       = "openai-compatible"
	defaultMaxMinutes             = 30
	maxMinutesLimit               = 24 * 60
	maxDailyAPIUSDLimit           = 100.0
	maxTokensLimit                = 8192
	microsPerUSD            int64 = 1_000_000
)

// Default caps. Each one is an upper bound a task can never raise.
const (
	DefaultMaxInputKB  = 1024
	DefaultMaxOutputKB = 256
	DefaultMaxMemoryMB = 512
	DefaultMaxDiskMB   = 64
)

var knownAdapters = []string{AdapterNone, AdapterOllama, AdapterOpenAICompatible}

var operatorIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{0,64}$`)

var (
	ErrUnknownAdapter       = errors.New("policy: adapter is not known")
	ErrAdapterNotAllowed    = errors.New("policy: adapter is not enabled by local consent")
	ErrExecutorNotAllowed   = errors.New("policy: executor is not enabled by local consent")
	ErrNonLoopbackOllama    = errors.New("policy: ollama must point at a loopback host over http")
	ErrInsecureAPIURL       = errors.New("policy: a paid API URL must be https (http only for loopback)")
	ErrConsentInvalid       = errors.New("policy: consent value is out of range")
	ErrPaidAdapterNoBudget  = errors.New("policy: a paid adapter needs a daily_api_usd above zero")
	ErrExternalModelScope   = errors.New("policy: a paid external model needs the external_model consent scope")
	ErrContributionDisabled = errors.New("policy: contribution is disabled in local consent")
	ErrPublishEvidenceOff   = errors.New("policy: publishing verification evidence is not enabled in local consent")
)

// Consent is this node's standing permission. Default returns the policy a node
// has before anyone opts in; Load starts from Default, so a consent file written
// before a field existed keeps that field's safe default.
type Consent struct {
	// OperatorID labels this node's operator in verify.report events. Independence
	// is counted per operator label, so two keys with one label count once.
	// It is a self-declaration. Empty means the report stays independence_unconfirmed.
	OperatorID string `json:"operator_id"`

	// Execute scope. ContributionEnabled must be true before `contribute start`
	// runs any work or any result is submitted.
	ContributionEnabled bool `json:"contribution_enabled"`
	// AllowedExecutors lists approved executor ids this node will run.
	AllowedExecutors []string `json:"allowed_executors"`
	// AllowedAdapters lists the adapters this node may use.
	AllowedAdapters []string `json:"allowed_adapters"`
	// ApprovedCampaigns lists campaign ids this node's policy trusts (DEVELOPMENT.md section 6.1).
	// A bare id is legacy: it is bound to a creator key by the node at load time
	// (see CampaignApproval) and never trusted on the id alone.
	ApprovedCampaigns []string `json:"approved_campaigns"`
	// CampaignApprovals binds each approved campaign id to the key that created
	// it. Authority comes from the signing key, not the id (R2-H #3).
	CampaignApprovals []CampaignApproval `json:"campaign_approvals,omitempty"`
	// TrustedVerifiers is the local list of verifier keys whose verify.report
	// events may count toward a verification state, each with the operator label
	// this node assigns. The label comes from here, never from the report.
	TrustedVerifiers []TrustedVerifier `json:"trusted_verifiers,omitempty"`

	// External model scope. Permits a paid, network-reaching model (openai-compatible).
	// It is separate from the budget: a budget without this scope still spends nothing.
	ExternalModel bool `json:"external_model"`
	// DailyAPIUSD caps paid spend per UTC day. Zero means no paid call at all.
	DailyAPIUSD float64 `json:"daily_api_usd"`

	// PublishEvidence permits `contribute verify` to publish a verify.report.
	PublishEvidence bool `json:"publish_evidence"`

	// Relay and archive are opt-out roles. Both are off by default. Their operational
	// settings (settings.json) are owned by the network layer; these scopes record consent.
	Relay        bool `json:"relay"`
	Archive      bool `json:"archive"`
	MaxRelayKbps int  `json:"max_relay_kbps"`
	MaxArchiveGB int  `json:"max_archive_gb"`

	// MaxMinutes caps one `contribute start` session in minutes.
	MaxMinutes int `json:"max_minutes"`
	// Resource caps applied to every run before it starts.
	MaxInputKB  int `json:"max_input_kb"`
	MaxOutputKB int `json:"max_output_kb"`
	MaxMemoryMB int `json:"max_memory_mb"`
	MaxDiskMB   int `json:"max_disk_mb"`

	OpenAI *OpenAIConfig `json:"openai,omitempty"`
	Ollama *OllamaConfig `json:"ollama,omitempty"`
}

// CampaignApproval approves one campaign id as created by one key.
type CampaignApproval struct {
	CampaignID string `json:"campaign_id"`
	CreatorKey string `json:"creator_key"`
}

// TrustedVerifier is a verifier key this node trusts, with its operator label.
// An empty Operator is trusted for signing but its independence stays unconfirmed.
type TrustedVerifier struct {
	Key      string `json:"key"`
	Operator string `json:"operator,omitempty"`
}

// OpenAIConfig describes a paid chat-completions endpoint. It names where the key
// comes from: an environment variable (APIKeyEnv) or a local file (APIKeyFile).
// The key itself is never stored in consent.
type OpenAIConfig struct {
	BaseURL            string  `json:"base_url"`
	Model              string  `json:"model"`
	APIKeyEnv          string  `json:"api_key_env,omitempty"`
	APIKeyFile         string  `json:"api_key_file,omitempty"`
	PriceInUSDPerMTok  float64 `json:"price_in_usd_per_mtok"`
	PriceOutUSDPerMTok float64 `json:"price_out_usd_per_mtok"`
	MaxOutputTokens    int     `json:"max_output_tokens"`
}

// OllamaConfig describes a local Ollama server. It must be on loopback.
type OllamaConfig struct {
	BaseURL         string `json:"base_url"`
	Model           string `json:"model"`
	MaxOutputTokens int    `json:"max_output_tokens"`
}

// Default is the policy of a node that has not opted in: read-only, no
// contribution, no paid call, no executor, relay and archive off, and only the
// free baseline adapter.
func Default() Consent {
	return Consent{
		ContributionEnabled: false,
		AllowedExecutors:    []string{},
		AllowedAdapters:     []string{AdapterNone},
		ApprovedCampaigns:   []string{},
		ExternalModel:       false,
		DailyAPIUSD:         0,
		PublishEvidence:     false,
		Relay:               false,
		Archive:             false,
		MaxRelayKbps:        0,
		MaxArchiveGB:        0,
		MaxMinutes:          defaultMaxMinutes,
		MaxInputKB:          DefaultMaxInputKB,
		MaxOutputKB:         DefaultMaxOutputKB,
		MaxMemoryMB:         DefaultMaxMemoryMB,
		MaxDiskMB:           DefaultMaxDiskMB,
	}
}

// Validate rejects values that would widen the policy beyond what the code supports.
func (c Consent) Validate() error {
	if math.IsNaN(c.DailyAPIUSD) || math.IsInf(c.DailyAPIUSD, 0) || c.DailyAPIUSD < 0 || c.DailyAPIUSD > maxDailyAPIUSDLimit {
		return fmt.Errorf("%w: daily_api_usd must be between 0 and %v", ErrConsentInvalid, maxDailyAPIUSDLimit)
	}
	if !operatorIDPattern.MatchString(c.OperatorID) {
		return fmt.Errorf("%w: operator_id must be 0-64 letters, digits, '.', '_', ':' or '-'", ErrConsentInvalid)
	}
	if err := inRange("max_minutes", c.MaxMinutes, 1, maxMinutesLimit); err != nil {
		return err
	}
	if err := inRange("max_input_kb", c.MaxInputKB, 1, 16*1024); err != nil {
		return err
	}
	if err := inRange("max_output_kb", c.MaxOutputKB, 1, 16*1024); err != nil {
		return err
	}
	if err := inRange("max_memory_mb", c.MaxMemoryMB, 64, 16*1024); err != nil {
		return err
	}
	if err := inRange("max_disk_mb", c.MaxDiskMB, 1, 4*1024); err != nil {
		return err
	}
	if err := inRange("max_relay_kbps", c.MaxRelayKbps, 0, 1_000_000); err != nil {
		return err
	}
	if err := inRange("max_archive_gb", c.MaxArchiveGB, 0, 10_000); err != nil {
		return err
	}
	for _, a := range c.CampaignApprovals {
		if a.CampaignID == "" || !isKeyHex(a.CreatorKey) {
			return fmt.Errorf("%w: campaign approval needs a campaign id and a 64-hex creator key", ErrConsentInvalid)
		}
	}
	seen := map[string]bool{}
	for _, v := range c.TrustedVerifiers {
		if !isKeyHex(v.Key) || !operatorIDPattern.MatchString(v.Operator) || seen[v.Key] {
			return fmt.Errorf("%w: trusted verifier needs a unique 64-hex key and a valid operator label", ErrConsentInvalid)
		}
		seen[v.Key] = true
	}
	for _, id := range c.AllowedExecutors {
		if _, ok := approvedByID(id); !ok {
			return fmt.Errorf("%w: %q", ErrUnknownExecutor, id)
		}
	}
	for _, adapter := range c.AllowedAdapters {
		if !slices.Contains(knownAdapters, adapter) {
			return fmt.Errorf("%w: %q", ErrUnknownAdapter, adapter)
		}
	}
	if slices.Contains(c.AllowedAdapters, AdapterOllama) {
		if c.Ollama == nil {
			return fmt.Errorf("%w: ollama is allowed but has no ollama section", ErrConsentInvalid)
		}
		if err := checkLoopbackHTTP(c.Ollama.BaseURL); err != nil {
			return err
		}
		if err := inRange("ollama.max_output_tokens", c.Ollama.MaxOutputTokens, 0, maxTokensLimit); err != nil {
			return err
		}
	}
	if slices.Contains(c.AllowedAdapters, AdapterOpenAICompatible) {
		if c.OpenAI == nil {
			return fmt.Errorf("%w: openai-compatible is allowed but has no openai section", ErrConsentInvalid)
		}
		if err := checkAPIURL(c.OpenAI.BaseURL); err != nil {
			return err
		}
		if err := inRange("openai.max_output_tokens", c.OpenAI.MaxOutputTokens, 0, maxTokensLimit); err != nil {
			return err
		}
	}
	return nil
}

func inRange(name string, v, lo, hi int) error {
	if v < lo || v > hi {
		return fmt.Errorf("%w: %s must be between %d and %d", ErrConsentInvalid, name, lo, hi)
	}
	return nil
}

func isKeyHex(k string) bool {
	if len(k) != 64 {
		return false
	}
	for _, r := range k {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

// ApprovesCampaign reports whether this node's policy lists a campaign id at all
// (bound or legacy). It does not say who may author its tasks; use
// ApprovedCreator for that.
func (c Consent) ApprovesCampaign(campaignID string) bool {
	if slices.Contains(c.ApprovedCampaigns, campaignID) {
		return true
	}
	_, ok := c.ApprovedCreator(campaignID)
	return ok
}

// ApprovedCreator returns the creator key bound to an approved campaign id.
func (c Consent) ApprovedCreator(campaignID string) (string, bool) {
	for _, a := range c.CampaignApprovals {
		if a.CampaignID == campaignID {
			return a.CreatorKey, true
		}
	}
	return "", false
}

// IsLegacyApproval reports whether an id is approved by id alone, with no creator bound yet.
func (c Consent) IsLegacyApproval(campaignID string) bool {
	if _, bound := c.ApprovedCreator(campaignID); bound {
		return false
	}
	return slices.Contains(c.ApprovedCampaigns, campaignID)
}

// WithCreator returns a copy that binds campaignID to creatorKey, replacing any
// earlier binding for the id.
func (c Consent) WithCreator(campaignID, creatorKey string) Consent {
	out := c
	out.CampaignApprovals = make([]CampaignApproval, 0, len(c.CampaignApprovals)+1)
	for _, a := range c.CampaignApprovals {
		if a.CampaignID != campaignID {
			out.CampaignApprovals = append(out.CampaignApprovals, a)
		}
	}
	out.CampaignApprovals = append(out.CampaignApprovals, CampaignApproval{CampaignID: campaignID, CreatorKey: creatorKey})
	return out
}

// VerifierOperators maps each trusted verifier key to its local operator label.
func (c Consent) VerifierOperators() map[string]string {
	m := make(map[string]string, len(c.TrustedVerifiers))
	for _, v := range c.TrustedVerifiers {
		m[v.Key] = v.Operator
	}
	return m
}

// Load reads consent from dir. A missing file is the default policy. Fields the
// file does not name keep their default values.
func Load(dir string) (Consent, error) {
	path := ConsentPath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Consent{}, fmt.Errorf("policy: reading %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	c := Default()
	if err := dec.Decode(&c); err != nil {
		return Consent{}, fmt.Errorf("policy: %s is not a consent file: %w", path, err)
	}
	if err := c.Validate(); err != nil {
		return Consent{}, err
	}
	return c, nil
}

// Save validates and writes consent to dir with owner-only permissions.
func Save(dir string, c Consent) error {
	if err := c.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("policy: encoding consent: %w", err)
	}
	if err := os.WriteFile(ConsentPath(dir), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("policy: writing consent: %w", err)
	}
	return nil
}

// ConsentPath is where consent lives inside a node's data directory.
func ConsentPath(dir string) string {
	return dir + string(os.PathSeparator) + ConsentFileName
}

// MicrosFromUSD converts a dollar amount to integer micro-USD, rounding to nearest.
func MicrosFromUSD(usd float64) int64 {
	return int64(math.Round(usd * float64(microsPerUSD)))
}

func checkLoopbackHTTP(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || !isLoopbackHost(u.Hostname()) {
		return ErrNonLoopbackOllama
	}
	return nil
}

func checkAPIURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ErrInsecureAPIURL
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return nil
	}
	return ErrInsecureAPIURL
}

func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}
