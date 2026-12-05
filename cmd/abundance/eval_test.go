// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestEvalRunIsDeterministicThroughCLI drives `abundance eval run` through the
// real dispatcher on the committed campaign and dev fixtures, twice.
func TestEvalRunIsDeterministicThroughCLI(t *testing.T) {
	campaign := filepath.Join("..", "..", "campaigns", "collective-eval-v1")
	sub := filepath.Join(campaign, "submissions", "dev")
	var outs [2]string
	for i := range outs {
		dir := t.TempDir()
		var out, errOut bytes.Buffer
		code := run(context.Background(), []string{"eval", "run",
			"--campaign", campaign, "--submissions", sub, "--out", dir}, &out, &errOut)
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut.String())
		}
		if !strings.Contains(out.String(), "fixture-only") && !strings.Contains(out.String(), "NOTE: fixture-only") {
			t.Errorf("output does not label fixture-only: %s", out.String())
		}
		// The bundle path is a temp directory; only the label and report hash are compared.
		outs[i] = reportLine(out.String())
	}
	if outs[0] == "" || outs[0] != outs[1] {
		t.Fatalf("report lines differ or are missing: %q vs %q", outs[0], outs[1])
	}
}

func reportLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "report:") {
			return l
		}
	}
	return ""
}

func TestEvalRequiresAllPaths(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"eval", "run", "--campaign", "x"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if code := run(context.Background(), []string{"eval", "score"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d for unknown verb, want 2", code)
	}
}
