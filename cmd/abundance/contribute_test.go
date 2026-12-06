// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/policy"
)

func runAbundance(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestConsentIsOffByDefaultAndSetPersists(t *testing.T) {
	dir := t.TempDir()
	code, out, _ := runAbundance(t, "consent", "show", "--data-dir", dir)
	if code != 0 || !strings.Contains(out, "contribution_enabled: false") || !strings.Contains(out, "daily_api_usd:        0") {
		t.Fatalf("default consent: code %d, out %q", code, out)
	}

	code, _, errOut := runAbundance(t, "consent", "set", "--data-dir", dir,
		"--contribute", "--executors", "exact-match-eval-v1", "--adapters", "none",
		"--approve-campaigns", "sha256:"+strings.Repeat("c", 64))
	if code != 0 {
		t.Fatalf("consent set failed: %d %s", code, errOut)
	}
	c, err := policy.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ContributionEnabled || c.DailyAPIUSD != 0 || len(c.AllowedExecutors) != 1 || !c.ApprovesCampaign("sha256:"+strings.Repeat("c", 64)) {
		t.Fatalf("saved consent = %+v", c)
	}

	// A flag that is not given must not reset what was saved earlier.
	if code, _, errOut := runAbundance(t, "consent", "set", "--data-dir", dir, "--max-minutes", "10"); code != 0 {
		t.Fatalf("second consent set: %d %s", code, errOut)
	}
	c, err = policy.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ContributionEnabled || c.MaxMinutes != 10 {
		t.Fatalf("partial update lost data: %+v", c)
	}
}

func TestConsentRefusesWideningOrUnknownValues(t *testing.T) {
	dir := t.TempDir()
	tests := [][]string{
		{"consent", "set", "--data-dir", dir, "--daily-api-usd", "1000"},
		{"consent", "set", "--data-dir", dir, "--executors", "shell-anything"},
		{"consent", "set", "--data-dir", dir, "--adapters", "shell"},
		{"consent", "set", "--data-dir", dir, "--adapters", "ollama", "--ollama-url", "http://10.0.0.9:11434"},
		{"consent", "set", "--data-dir", dir, "--contribute", "--no-contribute"},
	}
	for _, args := range tests {
		if code, _, _ := runAbundance(t, args...); code == 0 {
			t.Fatalf("%v was accepted", args)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, policy.ConsentFileName)); err == nil {
		t.Fatal("a refused consent change left a consent file behind")
	}
}

func TestContributeStartRefusesWhenConsentIsOff(t *testing.T) {
	dir := t.TempDir()
	code, _, errOut := runAbundance(t, "contribute", "start", "--data-dir", dir)
	if code == 0 || !strings.Contains(errOut, "consent set --contribute") {
		t.Fatalf("start with consent off: code %d, err %q", code, errOut)
	}
}

func TestContributeStopWritesARequestAndRejectsUnknownSubcommands(t *testing.T) {
	dir := t.TempDir()
	if code, out, errOut := runAbundance(t, "contribute", "stop", "--data-dir", dir); code != 0 {
		t.Fatalf("stop: %d %s", code, errOut)
	} else if !strings.Contains(out, "stop requested") {
		t.Fatalf("stop output = %q", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "contribute.stop")); err != nil {
		t.Fatalf("stop request not written: %v", err)
	}
	if code, _, _ := runAbundance(t, "contribute", "launch-missiles"); code != 2 {
		t.Fatalf("unknown contribute subcommand: code %d, want 2", code)
	}
	if code, _, _ := runAbundance(t, "contribute", "verify", "--data-dir", dir); code == 0 {
		t.Fatal("verify without --result must fail")
	}
}

func TestConsentTrustFlagsBindCreatorsAndVerifiers(t *testing.T) {
	dir := t.TempDir()
	cid := "sha256:" + strings.Repeat("c", 64)
	k1, k2 := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	code, _, errOut := runAbundance(t, "consent", "set", "--data-dir", dir,
		"--approve-creator", cid+"="+k1, "--trust-verifier", k1+"=lab-a,"+k2)
	if code != 0 {
		t.Fatalf("consent set: %d %s", code, errOut)
	}
	c, err := policy.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := c.ApprovedCreator(cid); !ok || got != k1 || !c.ApprovesCampaign(cid) {
		t.Fatalf("creator binding lost: %+v", c)
	}
	if ops := c.VerifierOperators(); len(ops) != 2 || ops[k1] != "lab-a" || ops[k2] != "" {
		t.Fatalf("trust list = %+v", c.TrustedVerifiers)
	}
	if code, _, _ := runAbundance(t, "consent", "set", "--data-dir", dir, "--untrust-verifier", k1); code != 0 {
		t.Fatalf("untrust failed")
	}
	if c, _ = policy.Load(dir); len(c.TrustedVerifiers) != 1 || c.TrustedVerifiers[0].Key != k2 {
		t.Fatalf("after untrust = %+v", c.TrustedVerifiers)
	}
	if code, _, _ := runAbundance(t, "consent", "set", "--data-dir", dir, "--trust-verifier", "nothex"); code == 0 {
		t.Fatalf("a malformed verifier key was accepted")
	}
}
