// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultsAreReadOnlyAndOptOut(t *testing.T) {
	c := Default()
	if c.ContributionEnabled || c.ExternalModel || c.PublishEvidence || c.Relay || c.Archive {
		t.Fatalf("default consent grants a scope: %+v", c)
	}
	if c.DailyAPIUSD != 0 || c.OperatorID != "" || c.MaxRelayKbps != 0 || c.MaxArchiveGB != 0 {
		t.Fatalf("default consent is not zero: %+v", c)
	}
	if c.MaxInputKB != DefaultMaxInputKB || c.MaxOutputKB != DefaultMaxOutputKB || c.MaxMemoryMB != DefaultMaxMemoryMB || c.MaxDiskMB != DefaultMaxDiskMB {
		t.Fatalf("default caps are not the documented ones: %+v", c)
	}
}

func TestOperatorIDIsValidatedAndPersisted(t *testing.T) {
	dir := t.TempDir()
	c := Default()
	c.OperatorID = "operator-b"
	if err := Save(dir, c); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(dir)
	if err != nil || loaded.OperatorID != "operator-b" {
		t.Fatalf("round trip: %+v, %v", loaded, err)
	}
	for _, bad := range []string{"has space", "new\nline", strings.Repeat("x", 65), "a/b"} {
		c.OperatorID = bad
		if err := c.Validate(); !errors.Is(err, ErrConsentInvalid) {
			t.Fatalf("operator_id %q accepted: %v", bad, err)
		}
	}
}

// A consent file written before the scope fields existed keeps their safe defaults.
func TestOlderConsentFileKeepsDefaultsForMissingScopes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(ConsentPath(dir), []byte(`{"contribution_enabled": true, "allowed_adapters": ["none"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ContributionEnabled || c.ExternalModel || c.Relay || c.Archive || c.MaxInputKB != DefaultMaxInputKB || c.MaxMinutes != defaultMaxMinutes {
		t.Fatalf("loaded = %+v", c)
	}
}

func TestResourceCapsOutOfRangeAreRefused(t *testing.T) {
	tests := map[string]func(*Consent){
		"zero output cap": func(c *Consent) { c.MaxOutputKB = 0 },
		"huge input cap":  func(c *Consent) { c.MaxInputKB = 1 << 30 },
		"tiny memory cap": func(c *Consent) { c.MaxMemoryMB = 1 },
		"zero disk cap":   func(c *Consent) { c.MaxDiskMB = 0 },
		"negative relay":  func(c *Consent) { c.MaxRelayKbps = -1 },
		"huge output tokens": func(c *Consent) {
			c.AllowedAdapters = []string{AdapterNone, AdapterOllama}
			c.Ollama = &OllamaConfig{BaseURL: "http://127.0.0.1:11434", Model: "m", MaxOutputTokens: 1 << 20}
		},
	}
	for name, mutate := range tests {
		c := Default()
		mutate(&c)
		if err := c.Validate(); !errors.Is(err, ErrConsentInvalid) {
			t.Errorf("%s accepted: %v", name, err)
		}
	}
}

func TestEffectiveLimitsCarryTheCapsAndNeverRaiseThem(t *testing.T) {
	c := Default()
	c.ContributionEnabled = true
	c.AllowedExecutors = []string{ExactMatchEvalID}
	c.MaxInputKB = 4
	c.MaxOutputKB = 8
	c.MaxMemoryMB = 128
	c.MaxDiskMB = 2
	spec, err := ValidateTask(goodPayload())
	if err != nil {
		t.Fatal(err)
	}
	lim, err := EffectiveLimits(c, spec)
	if err != nil {
		t.Fatal(err)
	}
	if lim.MaxInputBytes != 4096 || lim.MaxOutputBytes != 8192 || lim.MemoryMB != 128 || lim.DiskBytes != 2*1024*1024 {
		t.Fatalf("limits = %+v", lim)
	}
}

// A remote task may name only the fixed fields. Each of these asks for more and must be refused by name.
func TestRemoteTaskCannotAskForEnvironmentToolsPermissionsOrNetwork(t *testing.T) {
	extras := []string{
		"env", "environment", "env_vars", "api_key", "token", "secret", "headers",
		"endpoint", "base_url", "host", "url", "tools", "tool_calls", "functions",
		"permissions", "permission", "grant", "roles", "python", "interpreter",
		"binary", "executor_path", "entrypoint", "shell", "command",
	}
	for _, key := range extras {
		p := goodPayload()
		p[key] = "x"
		if _, err := ValidateTask(p); err == nil {
			t.Errorf("task with %q was accepted", key)
		}
	}
}

func TestOversizedTaskPayloadIsRefused(t *testing.T) {
	p := goodPayload()
	p["padding"] = strings.Repeat("a", maxTaskPayloadBytes)
	if _, err := ValidateTask(p); !errors.Is(err, ErrInvalidTask) {
		t.Fatalf("oversized payload: err = %v", err)
	}
}

func TestPaidAdapterNeedsTheExternalModelScopeAtRunTime(t *testing.T) {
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
	c.DailyAPIUSD = 1
	if _, err := EffectiveLimits(c, spec); !errors.Is(err, ErrExternalModelScope) {
		t.Fatalf("err = %v", err)
	}
}

// Key-file tests. A key file must be private to its owner on every OS.

func writeKeyFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "openai.key")
	if err := os.WriteFile(path, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestKeyFileWithMultipleLinesIsRefused(t *testing.T) {
	path := writeKeyFile(t, "line-one\nline-two")
	if err := os.Chmod(path, 0o600); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		restrictToOwnerWindows(t, path)
	}
	if _, err := ReadAPIKeyFile(path); !errors.Is(err, ErrKeyFile) {
		t.Fatalf("multi-line key file: err = %v", err)
	}
}

func TestKeyFileReadableByOthersIsRefusedOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode bits do not apply on Windows; covered by TestKeyFileSharedWithOthersIsRefusedOnWindows")
	}
	path := writeKeyFile(t, "test-only-key-0123456789")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadAPIKeyFile(path); !errors.Is(err, ErrKeyFilePerms) {
		t.Fatalf("0644 key file: err = %v", err)
	}
}

func TestOwnerOnlyKeyFileIsReadOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix mode bits do not apply on Windows; covered by TestOwnerOnlyKeyFileIsReadOnWindows")
	}
	path := writeKeyFile(t, "test-only-key-0123456789")
	key, err := ReadAPIKeyFile(path)
	if err != nil || key != "test-only-key-0123456789" {
		t.Fatalf("0600 key file: %q, %v", key, err)
	}
}

func TestKeyFileSharedWithOthersIsRefusedOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows ACL check; this OS is covered by the Unix mode test")
	}
	path := writeKeyFile(t, "test-only-key-0123456789")
	restrictToOwnerWindows(t, path)
	if _, err := ReadAPIKeyFile(path); err != nil {
		t.Fatalf("owner-only ACL refused: %v", err)
	}
	// Everyone (SID S-1-1-0) gets read access: the file must be refused.
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-1-0:R").CombinedOutput(); err != nil {
		t.Fatalf("icacls grant: %v: %s", err, out)
	}
	if _, err := ReadAPIKeyFile(path); !errors.Is(err, ErrKeyFilePerms) {
		t.Fatalf("shared key file: err = %v", err)
	}
}

func TestOwnerOnlyKeyFileIsReadOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows ACL check; this OS is covered by the Unix mode test")
	}
	path := writeKeyFile(t, "test-only-key-0123456789")
	restrictToOwnerWindows(t, path)
	if key, err := ReadAPIKeyFile(path); err != nil || key != "test-only-key-0123456789" {
		t.Fatalf("owner-only key file: %q, %v", key, err)
	}
}

// restrictToOwnerWindows removes inherited ACEs and leaves only the current user.
func restrictToOwnerWindows(t *testing.T, path string) {
	t.Helper()
	user := os.Getenv("USERNAME")
	if user == "" {
		t.Fatal("USERNAME is not set")
	}
	if out, err := exec.Command("icacls", path, "/inheritance:r", "/grant:r", user+":F").CombinedOutput(); err != nil {
		t.Fatalf("icacls restrict: %v: %s", err, out)
	}
}
