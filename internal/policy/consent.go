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
	microsPerUSD            int64 = 1_000_000
)

var knownAdapters = []string{AdapterNone, AdapterOllama, AdapterOpenAICompatible}

var (
	ErrUnknownAdapter       = errors.New("policy: adapter is not known")
	ErrAdapterNotAllowed    = errors.New("policy: adapter is not enabled by local consent")
	ErrExecutorNotAllowed   = errors.New("policy: executor is not enabled by local consent")
	ErrNonLoopbackOllama    = errors.New("policy: ollama must point at a loopback host over http")
	ErrInsecureAPIURL       = errors.New("policy: a paid API URL must be https (http only for loopback)")
	ErrConsentInvalid       = errors.New("policy: consent value is out of range")
	ErrPaidAdapterNoBudget  = errors.New("policy: a paid adapter needs a daily_api_usd above zero")
	ErrContributionDisabled = errors.New("policy: contribution is disabled in local consent")
)

// Consent is this node's standing permission. The zero value is not used:
// Default returns the policy a node has before anyone opts in.
type Consent struct {
	// ContributionEnabled must be true before `contribute start` runs any work.
	ContributionEnabled bool `json:"contribution_enabled"`
	// DailyAPIUSD caps paid spend per UTC day. Zero means no paid call at all.
	DailyAPIUSD float64 `json:"daily_api_usd"`
	// MaxMinutes caps one `contribute start` session in minutes.
	MaxMinutes int `json:"max_minutes"`
	// AllowedExecutors lists approved executor ids this node will run.
	AllowedExecutors []string `json:"allowed_executors"`
	// AllowedAdapters lists the adapters this node may use.
	AllowedAdapters []string `json:"allowed_adapters"`
	// ApprovedCampaigns lists campaign ids this node's policy trusts (DEVELOPMENT.md section 6.1).
	ApprovedCampaigns []string      `json:"approved_campaigns"`
	OpenAI            *OpenAIConfig `json:"openai,omitempty"`
	Ollama            *OllamaConfig `json:"ollama,omitempty"`
}

// OpenAIConfig describes a paid chat-completions endpoint. It holds the name of
// the environment variable that carries the key, never the key itself.
type OpenAIConfig struct {
	BaseURL            string  `json:"base_url"`
	Model              string  `json:"model"`
	APIKeyEnv          string  `json:"api_key_env"`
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

// Default is the policy of a node that has not opted in: no contribution,
// no paid call, no executor, and only the free baseline adapter.
func Default() Consent {
	return Consent{
		ContributionEnabled: false,
		DailyAPIUSD:         0,
		MaxMinutes:          defaultMaxMinutes,
		AllowedExecutors:    []string{},
		AllowedAdapters:     []string{AdapterNone},
		ApprovedCampaigns:   []string{},
	}
}

// Validate rejects values that would widen the policy beyond what the code supports.
func (c Consent) Validate() error {
	if math.IsNaN(c.DailyAPIUSD) || math.IsInf(c.DailyAPIUSD, 0) || c.DailyAPIUSD < 0 || c.DailyAPIUSD > maxDailyAPIUSDLimit {
		return fmt.Errorf("%w: daily_api_usd must be between 0 and %v", ErrConsentInvalid, maxDailyAPIUSDLimit)
	}
	if c.MaxMinutes < 1 || c.MaxMinutes > maxMinutesLimit {
		return fmt.Errorf("%w: max_minutes must be between 1 and %d", ErrConsentInvalid, maxMinutesLimit)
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
	}
	if slices.Contains(c.AllowedAdapters, AdapterOpenAICompatible) {
		if c.OpenAI == nil {
			return fmt.Errorf("%w: openai-compatible is allowed but has no openai section", ErrConsentInvalid)
		}
		if err := checkAPIURL(c.OpenAI.BaseURL); err != nil {
			return err
		}
	}
	return nil
}

// ApprovesCampaign reports whether this node's policy trusts a campaign.
func (c Consent) ApprovesCampaign(campaignID string) bool {
	return slices.Contains(c.ApprovedCampaigns, campaignID)
}

// Load reads consent from dir. A missing file is the default policy.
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
	var c Consent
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
