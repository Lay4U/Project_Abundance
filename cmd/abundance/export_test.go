// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExportRefusesUnsupportedFormatAndUnsafeCampaignIDs(t *testing.T) {
	dir := t.TempDir()
	cases := [][]string{
		{"camp", "--format", "tar", "--data-dir", dir},
		{"../etc", "--data-dir", dir},
		{"a/b", "--data-dir", dir},
		{"--format", "zip"},
	}
	for _, args := range cases {
		code, _, _ := runCLI(context.Background(), append([]string{"export"}, args...)...)
		if code == 0 {
			t.Errorf("export %v succeeded, want refusal", args)
		}
	}
}

func TestExportOfAnEmptyCampaignWritesNoZip(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "empty.zip")
	code, _, stderr := runCLI(context.Background(), "export", "missing", "--format", "zip", "--data-dir", dir, "--out", out)
	if code == 0 {
		t.Fatal("export of a campaign with no events succeeded")
	}
	if !strings.Contains(stderr, "no events") && !strings.Contains(stderr, "campaign") {
		t.Fatalf("unexpected error text: %q", stderr)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("an empty export wrote a zip")
	}
}

func TestSiteBuildNeedsBundleAndOut(t *testing.T) {
	if code, _, _ := runCLI(context.Background(), "site", "build"); code == 0 {
		t.Fatal("site build without flags succeeded")
	}
	if code, _, _ := runCLI(context.Background(), "site", "publish"); code == 0 {
		t.Fatal("unknown site subcommand succeeded")
	}
}
