// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"fmt"
	"math/big"
	"sort"
	"strings"
)

// Report is report.json. It holds integers only and no paths or timestamps, so
// the same inputs always give the same bytes.
type Report struct {
	Schema             string        `json:"schema"`
	CampaignID         string        `json:"campaign_id"`
	ManifestDigest     string        `json:"manifest_digest"`
	EvaluationDigest   string        `json:"evaluation_digest"`
	SplitID            string        `json:"split_id"`
	Label              string        `json:"label"`
	Origin             string        `json:"origin"`
	Tasks              int64         `json:"tasks"`
	Bootstrap          BootstrapInfo `json:"bootstrap"`
	ToleranceBudgetPPM int64         `json:"compute_tolerance_ppm"`
	Arms               []ArmReport   `json:"arms"`
	Comparisons        []Comparison  `json:"comparisons"`
	Notes              []string      `json:"notes"`
}

// BootstrapInfo records the fixed resampling inputs used for every interval.
type BootstrapInfo struct {
	Resamples int64  `json:"resamples"`
	Seed      uint64 `json:"seed"`
}

// Counts is a histogram over the five outcome classes.
type Counts struct {
	Correct    int64 `json:"correct"`
	Wrong      int64 `json:"wrong"`
	Failed     int64 `json:"failed"`
	Timeout    int64 `json:"timeout"`
	Incomplete int64 `json:"incomplete"`
}

// ArmReport is the per-arm summary.
type ArmReport struct {
	// Provenance is fixture, generated, manual-import, or the origin of the submission set.
	Provenance       string        `json:"provenance"`
	Arm              string        `json:"arm"`
	Aggregation      string        `json:"aggregation"`
	AttemptsPerTask  int64         `json:"attempts_per_task"`
	ModelIDs         []string      `json:"model_ids"`
	TaskOutcomes     Counts        `json:"task_outcomes"`
	AttemptOutcomes  Counts        `json:"attempt_outcomes"`
	DenominatorTasks int64         `json:"denominator_tasks"`
	AccuracyPPM      int64         `json:"accuracy_ppm"`
	PassAtKPPM       int64         `json:"pass_at_k_ppm"`
	PerFamily        []FamilyScore `json:"per_family"`
	MinFamilyPPM     int64         `json:"min_family_ppm"`
	Tokens           TokenStats    `json:"tokens"`
	Cost             CostStats     `json:"cost"`
	Latency          LatencyStats  `json:"latency"`
}

// FamilyScore is the accuracy of one task family.
type FamilyScore struct {
	Family      string `json:"family"`
	Tasks       int64  `json:"tasks"`
	AccuracyPPM int64  `json:"accuracy_ppm"`
}

// TokenStats sums observed tokens over attempts. Attempts with an unknown count
// are counted separately and make the total incomplete.
type TokenStats struct {
	ObservedTotal   int64 `json:"observed_total"`
	UnknownAttempts int64 `json:"unknown_attempts"`
}

// CostStats sums observed cost in micros. Unknown cost is counted separately.
type CostStats struct {
	ObservedTotalMicros int64 `json:"observed_total_micros"`
	UnknownAttempts     int64 `json:"unknown_attempts"`
}

// LatencyStats are nearest-rank percentiles over observed elapsed_ms values.
type LatencyStats struct {
	Observed int64  `json:"observed"`
	Unknown  int64  `json:"unknown"`
	P50MS    *int64 `json:"p50_ms"`
	P95MS    *int64 `json:"p95_ms"`
}

// Comparison is one pre-registered paired comparison, subject minus baseline.
type Comparison struct {
	Subject       string `json:"subject"`
	Baseline      string `json:"baseline"`
	Tasks         int64  `json:"tasks"`
	SubjectOnly   int64  `json:"subject_only_correct"`
	BaselineOnly  int64  `json:"baseline_only_correct"`
	DeltaPPM      int64  `json:"delta_ppm"`
	CI95LowPPM    int64  `json:"ci95_low_ppm"`
	CI95HighPPM   int64  `json:"ci95_high_ppm"`
	McNemarExact  string `json:"mcnemar_exact_fraction"`
	McNemarPPM    int64  `json:"mcnemar_p_ppm"`
	HolmPPM       int64  `json:"holm_p_ppm"`
	BudgetDiffPPM *int64 `json:"budget_diff_ppm"`
	BudgetStatus  string `json:"budget_status"`
}

// provenanceOf names where an arm's answers came from. The manual arm is always
// a participant import; the pre-registered arms follow the submission set's origin.
func provenanceOf(arm, origin string) string {
	if arm == ManualArm {
		return "manual-import"
	}
	switch origin {
	case "fixture":
		return "fixture"
	case "model":
		return "generated"
	}
	return origin
}

// BuildReport computes every statistic from the scored arms.
func BuildReport(c *Campaign, split string, set *SubmissionSet, arms map[string]ArmResult) Report {
	_, hasManual := arms[ManualArm]
	label := "model-or-manual-outputs"
	switch {
	case hasManual && set.Origin != "manual":
		label = "mixed-provenance"
	case hasManual:
		label = "manual-import"
	case set.Origin == "fixture":
		label = "fixture-only"
	}
	r := Report{
		Schema:             ReportSchema,
		CampaignID:         c.Manifest.CampaignID,
		ManifestDigest:     c.ManifestDigest,
		EvaluationDigest:   c.EvaluationDigest,
		SplitID:            split,
		Label:              label,
		Origin:             set.Origin,
		Tasks:              int64(len(c.Splits[split].Tasks)),
		Bootstrap:          BootstrapInfo{Resamples: c.Prereg.Statistics.PairedBootstrap.Resamples, Seed: c.Prereg.Statistics.PairedBootstrap.Seed},
		ToleranceBudgetPPM: c.Prereg.Statistics.ComputeMatching.TolerancePPM,
	}
	for _, arm := range ArmIDs {
		r.Arms = append(r.Arms, buildArm(arm, arms[arm]))
	}
	if hasManual {
		r.Arms = append(r.Arms, buildArm(ManualArm, arms[ManualArm]))
	}
	for i := range r.Arms {
		r.Arms[i].Provenance = provenanceOf(r.Arms[i].Arm, set.Origin)
	}
	r.Comparisons = buildComparisons(c, arms, r.ToleranceBudgetPPM)
	r.Notes = notes(set.Origin, split, r.Tasks)
	return r
}

func buildArm(arm string, res ArmResult) ArmReport {
	a := ArmReport{Arm: arm, Aggregation: res.Spec.Aggregation, AttemptsPerTask: res.Spec.Attempts}
	n := int64(len(res.Tasks))
	a.DenominatorTasks = n
	var passN int64
	fam := map[string]*FamilyScore{}
	for _, t := range res.Tasks {
		addOutcome(&a.TaskOutcomes, t.Outcome)
		if t.PassAt {
			passN++
		}
		f, ok := fam[t.Family]
		if !ok {
			f = &FamilyScore{Family: t.Family}
			fam[t.Family] = f
		}
		f.Tasks++
		if t.Outcome == Correct {
			f.AccuracyPPM++ // holds the correct count until the division below
		}
	}
	a.AccuracyPPM = a.TaskOutcomes.Correct * PPM / n
	a.PassAtKPPM = passN * PPM / n

	names := make([]string, 0, len(fam))
	for name := range fam {
		names = append(names, name)
	}
	sort.Strings(names)
	for i, name := range names {
		f := fam[name]
		f.AccuracyPPM = f.AccuracyPPM * PPM / f.Tasks
		a.PerFamily = append(a.PerFamily, *f)
		if i == 0 || f.AccuracyPPM < a.MinFamilyPPM {
			a.MinFamilyPPM = f.AccuracyPPM
		}
	}
	a.ModelIDs = modelIDs(res.Attempts)
	var elapsed []int64
	for _, at := range res.Attempts {
		addOutcome(&a.AttemptOutcomes, at.Outcome)
		o := at.Rec.ResourceObserved
		if o.InputTokens != nil && o.OutputTokens != nil {
			a.Tokens.ObservedTotal += *o.InputTokens + *o.OutputTokens
		} else {
			a.Tokens.UnknownAttempts++
		}
		if o.CostMicros != nil {
			a.Cost.ObservedTotalMicros += *o.CostMicros
		} else {
			a.Cost.UnknownAttempts++
		}
		if o.ElapsedMS != nil {
			elapsed = append(elapsed, *o.ElapsedMS)
			a.Latency.Observed++
		} else {
			a.Latency.Unknown++
		}
	}
	if len(elapsed) > 0 {
		p50, p95 := NearestRank(elapsed, 50), NearestRank(elapsed, 95)
		a.Latency.P50MS, a.Latency.P95MS = &p50, &p95
	}
	return a
}

func addOutcome(c *Counts, o Outcome) {
	switch o {
	case Correct:
		c.Correct++
	case Wrong:
		c.Wrong++
	case Failed:
		c.Failed++
	case Timeout:
		c.Timeout++
	case Incomplete:
		c.Incomplete++
	}
}

func modelIDs(atts []Attempt) []string {
	seen := map[string]bool{}
	var out []string
	for _, a := range atts {
		if !seen[a.Rec.ModelID] {
			seen[a.Rec.ModelID] = true
			out = append(out, a.Rec.ModelID)
		}
	}
	sort.Strings(out)
	return out
}

// buildComparisons computes the pre-registered pairs in declaration order, then
// applies Holm across all of them.
func buildComparisons(c *Campaign, arms map[string]ArmResult, tolerance int64) []Comparison {
	type pending struct {
		cmp Comparison
		p   *big.Rat
	}
	var list []pending
	bs := c.Prereg.Statistics.PairedBootstrap
	for _, pair := range c.Prereg.Comparisons {
		subj, base := arms[pair[0]], arms[pair[1]]
		diffs := PairedDiffs(outcomesOf(subj), outcomesOf(base))
		var up, down int64
		for _, d := range diffs {
			if d > 0 {
				up++
			} else if d < 0 {
				down++
			}
		}
		lo, hi := BootstrapCI95PPM(diffs, bs.Seed, bs.Resamples)
		p := McNemarExact(up, down)
		cmp := Comparison{
			Subject:      pair[0],
			Baseline:     pair[1],
			Tasks:        int64(len(diffs)),
			SubjectOnly:  up,
			BaselineOnly: down,
			DeltaPPM:     DeltaPPM(diffs),
			CI95LowPPM:   lo,
			CI95HighPPM:  hi,
			McNemarExact: p.RatString(),
			McNemarPPM:   RatPPM(p),
		}
		cmp.BudgetStatus, cmp.BudgetDiffPPM = budgetStatus(subj, base, tolerance)
		list = append(list, pending{cmp: cmp, p: p})
	}
	ps := make([]*big.Rat, len(list))
	for i, l := range list {
		ps[i] = l.p
	}
	adj := HolmAdjust(ps)
	out := make([]Comparison, len(list))
	for i, l := range list {
		l.cmp.HolmPPM = RatPPM(adj[i])
		out[i] = l.cmp
	}
	return out
}

func outcomesOf(res ArmResult) []TaskOutcome { return res.Tasks }

// budgetStatus compares total observed tokens of two arms against the declared
// tolerance. Unknown token counts make a comparison not comparable.
func budgetStatus(subj, base ArmResult, tolerance int64) (string, *int64) {
	ts, us := tokenTotal(subj)
	tb, ub := tokenTotal(base)
	if us > 0 || ub > 0 {
		return "not_comparable_unknown_tokens", nil
	}
	hi, lo := ts, tb
	if tb > ts {
		hi, lo = tb, ts
	}
	var diff int64
	if hi > 0 {
		diff = (hi - lo) * PPM / hi
	}
	if diff > tolerance {
		return "exceeds_tolerance", &diff
	}
	return "within_tolerance", &diff
}

func tokenTotal(res ArmResult) (total, unknown int64) {
	for _, a := range res.Attempts {
		o := a.Rec.ResourceObserved
		if o.InputTokens == nil || o.OutputTokens == nil {
			unknown++
			continue
		}
		total += *o.InputTokens + *o.OutputTokens
	}
	return total, unknown
}

func notes(origin, split string, tasks int64) []string {
	var out []string
	if origin == "fixture" {
		out = append(out, "fixture-only: every submission is a deterministic synthetic fixture; no real model outputs exist. Real model runs: NOT RUN.")
	}
	out = append(out, fmt.Sprintf("exploratory: %d tasks in split %s. Intervals and p-values from so few tasks are not evidence of general capability.", tasks, split))
	out = append(out, "every attempt is in the denominator; failed, timeout and incomplete outcomes count as not correct")
	if split == "heldout" {
		out = append(out, "held-out scoring used answers that matched heldout_answers.sha256")
	}
	return out
}

// Markdown renders report.md from the same struct as report.json.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s evaluation report\n\n", r.CampaignID)
	fmt.Fprintf(&b, "**Label: %s**\n\n", r.Label)
	fmt.Fprintf(&b, "- split: %s (%d tasks)\n", r.SplitID, r.Tasks)
	fmt.Fprintf(&b, "- manifest digest: `%s`\n", r.ManifestDigest)
	fmt.Fprintf(&b, "- evaluation digest: `%s`\n", r.EvaluationDigest)
	fmt.Fprintf(&b, "- bootstrap: %d resamples, seed %d\n\n", r.Bootstrap.Resamples, r.Bootstrap.Seed)
	b.WriteString("## Arms\n\n| arm | aggregation | attempts/task | accuracy | pass@k | min family | correct/wrong/failed/timeout/incomplete (tasks) | observed tokens | unknown tokens | unknown cost | p50/p95 ms |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, a := range r.Arms {
		c := a.TaskOutcomes
		lat := "n/a"
		if a.Latency.P50MS != nil {
			lat = fmt.Sprintf("%d / %d", *a.Latency.P50MS, *a.Latency.P95MS)
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %d/%d/%d/%d/%d | %d | %d | %d | %s |\n",
			a.Arm, a.Aggregation, a.AttemptsPerTask, pct(a.AccuracyPPM), pct(a.PassAtKPPM), pct(a.MinFamilyPPM),
			c.Correct, c.Wrong, c.Failed, c.Timeout, c.Incomplete, a.Tokens.ObservedTotal, a.Tokens.UnknownAttempts, a.Cost.UnknownAttempts, lat)
	}
	b.WriteString("\n## Per family\n\n| arm | family | tasks | accuracy |\n|---|---|---|---|\n")
	for _, a := range r.Arms {
		for _, f := range a.PerFamily {
			fmt.Fprintf(&b, "| %s | %s | %d | %s |\n", a.Arm, f.Family, f.Tasks, pct(f.AccuracyPPM))
		}
	}
	b.WriteString("\n## Paired comparisons (subject minus baseline)\n\n| subject | baseline | delta | 95% CI (bootstrap) | subject-only / baseline-only | McNemar exact p | Holm p | budget |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, c := range r.Comparisons {
		budget := c.BudgetStatus
		if c.BudgetDiffPPM != nil {
			budget += " (diff " + pct(*c.BudgetDiffPPM) + ")"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | [%s, %s] | %d / %d | %s (%s) | %s | %s |\n",
			c.Subject, c.Baseline, signedPct(c.DeltaPPM), signedPct(c.CI95LowPPM), signedPct(c.CI95HighPPM),
			c.SubjectOnly, c.BaselineOnly, c.McNemarExact, pct(c.McNemarPPM), pct(c.HolmPPM), budget)
	}
	b.WriteString("\n## Notes\n\n")
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "- %s\n", n)
	}
	return b.String()
}

// pct formats ppm as a percentage with four decimals, using integer arithmetic.
func pct(ppm int64) string {
	return fmt.Sprintf("%d.%04d%%", ppm/10000, ppm%10000/1)
}

func signedPct(ppm int64) string {
	if ppm < 0 {
		return "-" + pct(-ppm)
	}
	return "+" + pct(ppm)
}
