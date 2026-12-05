// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestRelayAndArchiveEnableWriteTheSettingsStatusReads checks the P1-b CLI
// commands end to end: each enable command writes the policy, and status shows
// it. A relay with no budget is refused before anything is written.
func TestRelayAndArchiveEnableWriteTheSettingsStatusReads(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	ctx := context.Background()
	if code, _, errOut := runCLI(ctx, "init", "--data-dir", dir); code != 0 {
		t.Fatalf("init: %s", errOut)
	}

	if code, _, errOut := runCLI(ctx, "relay", "enable", "--data-dir", dir); code == 0 {
		t.Fatalf("relay enable without --max-kbps succeeded; want it refused (%s)", errOut)
	}
	if code, _, errOut := runCLI(ctx, "relay", "enable", "--data-dir", dir, "--max-kbps", "512"); code != 0 {
		t.Fatalf("relay enable: %s", errOut)
	}
	if code, _, errOut := runCLI(ctx, "archive", "enable", "--data-dir", dir, "--max-gb", "2"); code != 0 {
		t.Fatalf("archive enable: %s", errOut)
	}

	s, err := loadSettings(filepath.Join(dir, settingsFileName))
	if err != nil {
		t.Fatalf("loading settings: %v", err)
	}
	if !s.RelayService || s.RelayMaxKbps != 512 || s.ArchiveMaxGB != 2 {
		t.Fatalf("settings = %+v; want relay 512 kbps and archive 2 GB", s)
	}

	code, out, errOut := runCLI(ctx, "status", "--data-dir", dir, "--no-probe")
	if code != 0 {
		t.Fatalf("status: %s", errOut)
	}
	for _, want := range []string{"relay     service on, 512 kbps", "archive   on, up to 2 GB", "replicas  not probed"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output lacks %q:\n%s", want, out)
		}
	}
}

// TestArchiveEnableRequiresAPositiveBudget refuses a zero or missing budget.
func TestArchiveEnableRequiresAPositiveBudget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	ctx := context.Background()
	if code, _, _ := runCLI(ctx, "archive", "enable", "--data-dir", dir); code == 0 {
		t.Fatal("archive enable with no --max-gb succeeded")
	}
	if code, _, _ := runCLI(ctx, "archive", "enable", "--data-dir", dir, "--max-gb", "0"); code == 0 {
		t.Fatal("archive enable with --max-gb 0 succeeded")
	}
}
