// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMcNemarExactKnownValues(t *testing.T) {
	cases := []struct {
		b, c    int64
		want    string // exact fraction
		wantPPM int64
	}{
		{0, 5, "1/16", 62500},     // 2 * (1/2)^5
		{1, 9, "11/512", 21484},   // 2 * (1 + 10) / 1024
		{0, 0, "1", 1000000},      // no discordant pairs
		{3, 3, "1", 1000000},      // 2 * 42/64 exceeds 1, capped
		{2, 10, "79/2048", 38574}, // 2 * (1 + 12 + 66) / 2^12
	}
	for _, c := range cases {
		p := McNemarExact(c.b, c.c)
		if p.RatString() != c.want {
			t.Errorf("McNemar(%d,%d)=%s, want %s", c.b, c.c, p.RatString(), c.want)
		}
		if got := RatPPM(p); got != c.wantPPM {
			t.Errorf("McNemar(%d,%d) ppm=%d, want %d", c.b, c.c, got, c.wantPPM)
		}
	}
}

func TestHolmAdjustKnownValues(t *testing.T) {
	ps := []*big.Rat{big.NewRat(1, 16), big.NewRat(1, 2), big.NewRat(1, 4)}
	adj := HolmAdjust(ps)
	// sorted: 1/16 (x3) = 3/16, 1/4 (x2) = 1/2, 1/2 (x1) = 1/2; running max keeps monotone.
	want := []string{"3/16", "1/2", "1/2"}
	for i := range want {
		if adj[i].RatString() != want[i] {
			t.Errorf("holm[%d]=%s, want %s", i, adj[i].RatString(), want[i])
		}
	}
}

func TestBootstrapIsDeterministicAndBounded(t *testing.T) {
	diffs := []int64{1, 0, 0, -1, 1, 1, 0, 0, -1, 0, 1, 0, 0, 0, 1, 0}
	lo1, hi1 := BootstrapCI95PPM(diffs, 20261206, 10000)
	lo2, hi2 := BootstrapCI95PPM(diffs, 20261206, 10000)
	if lo1 != lo2 || hi1 != hi2 {
		t.Fatalf("same seed gave [%d,%d] then [%d,%d]", lo1, hi1, lo2, hi2)
	}
	delta := DeltaPPM(diffs)
	if !(lo1 <= delta && delta <= hi1) {
		t.Errorf("delta %d outside CI [%d,%d]", delta, lo1, hi1)
	}
	all := []int64{1, 1, 1, 1}
	if lo, hi := BootstrapCI95PPM(all, 1, 1000); lo != PPM || hi != PPM {
		t.Errorf("constant +1 diffs gave [%d,%d]", lo, hi)
	}
}

func TestNearestRankPercentiles(t *testing.T) {
	var v []int64
	for i := int64(1); i <= 100; i++ {
		v = append(v, i)
	}
	if NearestRank(v, 50) != 50 || NearestRank(v, 95) != 95 {
		t.Fatalf("p50=%d p95=%d", NearestRank(v, 50), NearestRank(v, 95))
	}
}

// runDev scores the committed dev fixtures into a fresh directory.
func runDev(t *testing.T) (string, *Result) {
	t.Helper()
	out := t.TempDir()
	res, err := Run(Options{
		CampaignDir:    committedCampaign,
		SubmissionsDir: filepath.Join(committedCampaign, "submissions", "dev"),
		OutDir:         out,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out, res
}

func TestReportRegenerationIsByteIdentical(t *testing.T) {
	a, ra := runDev(t)
	b, rb := runDev(t)
	if ra.ReportSHA256 != rb.ReportSHA256 {
		t.Fatalf("report hashes differ: %s vs %s", ra.ReportSHA256, rb.ReportSHA256)
	}
	for _, f := range []string{"report.json", "report.md", "bundle.json"} {
		if !bytes.Equal(mustRead(t, filepath.Join(a, f)), mustRead(t, filepath.Join(b, f))) {
			t.Errorf("%s differs between two runs", f)
		}
	}
	if ra.Label != "fixture-only" {
		t.Errorf("label = %q, want fixture-only", ra.Label)
	}
}

func TestBundleRescoresOfflineToTheSameReport(t *testing.T) {
	a, ra := runDev(t)
	out := t.TempDir()
	rb, err := Run(Options{
		CampaignDir:    filepath.Join(a, "campaign"),
		SubmissionsDir: filepath.Join(a, "submissions"),
		OutDir:         out,
	})
	if err != nil {
		t.Fatalf("offline rescoring: %v", err)
	}
	if ra.ReportSHA256 != rb.ReportSHA256 {
		t.Fatalf("rescored report %s differs from %s", rb.ReportSHA256, ra.ReportSHA256)
	}
}

func TestBundleHoldsNoHeldoutAnswers(t *testing.T) {
	a, _ := runDev(t)
	err := filepath.Walk(a, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(filepath.ToSlash(p), "private") {
			t.Errorf("bundle contains %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBundleIndexMatchesFiles(t *testing.T) {
	a, _ := runDev(t)
	var idx struct {
		Format string `json:"format"`
		Files  map[string]struct {
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		} `json:"files"`
	}
	mustUnmarshal(t, mustRead(t, filepath.Join(a, "bundle.json")), &idx)
	if idx.Format != BundleFormat || len(idx.Files) == 0 {
		t.Fatalf("bundle index format %q with %d files", idx.Format, len(idx.Files))
	}
	for rel, e := range idx.Files {
		body := mustRead(t, filepath.Join(a, filepath.FromSlash(rel)))
		if sha256Digest(body) != e.SHA256 || int64(len(body)) != e.Size {
			t.Errorf("%s does not match its index entry", rel)
		}
	}
}

func TestReportCarriesIntegerUnitsAndArmDenominators(t *testing.T) {
	a, _ := runDev(t)
	var rep Report
	mustUnmarshal(t, mustRead(t, filepath.Join(a, "report.json")), &rep)
	if rep.Tasks != 24 {
		t.Fatalf("tasks = %d", rep.Tasks)
	}
	for _, arm := range rep.Arms {
		if arm.DenominatorTasks != 24 {
			t.Errorf("%s denominator %d, want 24 (failures included)", arm.Arm, arm.DenominatorTasks)
		}
		if arm.Arm == "S4" && (arm.Tokens.UnknownAttempts == 0 || arm.Latency.P50MS == nil) {
			t.Errorf("S4 should show unknown tokens and observed latency: %+v", arm.Tokens)
		}
	}
	found := false
	for _, c := range rep.Comparisons {
		if c.Subject == "S4" {
			found = true
			if c.BudgetStatus != "not_comparable_unknown_tokens" || c.BudgetDiffPPM != nil {
				t.Errorf("S4 comparison budget = %s", c.BudgetStatus)
			}
		}
	}
	if !found {
		t.Fatal("no S4 comparison")
	}
}

// TestHeldoutRevealAndVerify builds its own held-out answers in a temp campaign.
// The committed commitment is not used, and the real private file is never read.
func TestHeldoutRevealAndVerify(t *testing.T) {
	camp := campaignCopy(t)
	c0, err := LoadCampaign(camp)
	if err != nil {
		t.Fatal(err)
	}
	gold := map[string]string{}
	var lines []byte
	for _, tk := range c0.Splits["heldout"].Tasks {
		ans := "answer-" + tk.TaskID
		gold[tk.TaskID] = ans
		b, _ := json.Marshal(map[string]string{"answer": ans, "task_id": tk.TaskID})
		lines = append(lines, b...)
		lines = append(lines, '\n')
	}
	answers := filepath.Join(t.TempDir(), "heldout_answers.jsonl")
	mustWrite(t, answers, lines)
	sealCampaign(t, camp, answers)

	c, err := LoadCampaign(camp)
	if err != nil {
		t.Fatal(err)
	}
	sub := t.TempDir()
	buildFixtureSet(t, c, "heldout", sub, gold)

	out := t.TempDir()
	res, err := Run(Options{CampaignDir: camp, SubmissionsDir: sub, OutDir: out, Split: "heldout", HeldoutAnswers: answers})
	if err != nil {
		t.Fatalf("heldout run: %v", err)
	}
	if res.Label != "fixture-only" {
		t.Errorf("label %q", res.Label)
	}

	if _, err := Run(Options{CampaignDir: camp, SubmissionsDir: sub, OutDir: t.TempDir(), Split: "heldout"}); err == nil {
		t.Error("heldout scoring without revealed answers must fail")
	}

	devAnswers := filepath.Join(camp, "dev", "answers.jsonl")
	if _, err := Run(Options{CampaignDir: camp, SubmissionsDir: sub, OutDir: t.TempDir(), Split: "heldout", HeldoutAnswers: devAnswers}); !errors.Is(err, ErrCommitment) {
		t.Errorf("wrong answers: got %v, want ErrCommitment", err)
	}
	if err := VerifyCommitment(mustRead(t, filepath.Join(camp, CommitmentFile)), mustRead(t, answers)); err != nil {
		t.Errorf("reveal does not verify: %v", err)
	}
}

func TestOutputIsNotInsideInputs(t *testing.T) {
	sub := filepath.Join(committedCampaign, "submissions", "dev")
	_, err := Run(Options{CampaignDir: committedCampaign, SubmissionsDir: sub, OutDir: sub})
	if err == nil {
		t.Fatal("--out inside the submission set must be refused")
	}
}
