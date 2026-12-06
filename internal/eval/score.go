// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"fmt"
	"sort"
)

// Attempt is one validated, classified record.
type Attempt struct {
	Arm     string
	TaskID  string
	Attempt int64
	Status  string
	Outcome Outcome
	Answer  string
	Rec     Record
}

// TaskOutcome is the arm-level result of one task after aggregation.
type TaskOutcome struct {
	TaskID  string
	Family  string
	Outcome Outcome
	PassAt  bool // any attempt was correct (pass@k)
}

// ArmResult holds everything the report needs for one arm.
type ArmResult struct {
	Arm      string
	Spec     ArmSpec
	Attempts []Attempt
	Tasks    []TaskOutcome // in split order
}

// ScoreSubmissions validates every record of every arm against the campaign and
// split, classifies each attempt against gold, and aggregates per task. A single
// rejected record rejects the whole run.
func ScoreSubmissions(c *Campaign, split string, gold map[string]string, set *SubmissionSet) (map[string]ArmResult, error) {
	sp, ok := c.Splits[split]
	if !ok {
		return nil, wrap(ErrSplit, "campaign has no split %q", split)
	}
	out := map[string]ArmResult{}
	arms := ArmIDs
	if len(set.Records[ManualArm]) > 0 {
		arms = append(append([]string{}, ArmIDs...), ManualArm)
	}
	for _, arm := range arms {
		spec := c.Prereg.Arms[arm]
		if arm == ManualArm {
			// One participant answer per task, scored like a single attempt.
			spec = ArmSpec{Attempts: 1, Aggregation: "single"}
		}
		atts := make([]Attempt, 0, len(set.Records[arm]))
		for _, rec := range set.Records[arm] {
			a, err := validateRecord(c, sp, arm, rec, set.Artifacts, gold)
			if err != nil {
				return nil, fmt.Errorf("arm %s task %s attempt %d: %w", arm, rec.TaskID, rec.Attempt, err)
			}
			atts = append(atts, a)
		}
		byTask, err := checkCoverage(arm, spec, sp, atts)
		if err != nil {
			return nil, err
		}
		res := ArmResult{Arm: arm, Spec: spec, Attempts: atts}
		for _, t := range sp.Tasks {
			group := byTask[t.TaskID]
			sort.Slice(group, func(i, j int) bool { return group[i].Attempt < group[j].Attempt })
			o, err := aggregate(spec.Aggregation, gold[t.TaskID], group)
			if err != nil {
				return nil, fmt.Errorf("arm %s task %s: %w", arm, t.TaskID, err)
			}
			res.Tasks = append(res.Tasks, TaskOutcome{TaskID: t.TaskID, Family: t.Family, Outcome: o, PassAt: anyCorrect(group)})
		}
		out[arm] = res
	}
	return out, nil
}

// validateRecord applies the per-record rejection rules and classifies the attempt.
func validateRecord(c *Campaign, sp *Split, arm string, rec Record, artifacts map[string][]byte, gold map[string]string) (Attempt, error) {
	if rec.Schema != ResultSchema {
		return Attempt{}, wrap(ErrSchema, "schema %q", rec.Schema)
	}
	if rec.Arm != arm {
		return Attempt{}, wrap(ErrSchema, "record for arm %q in %s directory", rec.Arm, arm)
	}
	if rec.CampaignID != c.Manifest.CampaignID {
		return Attempt{}, wrap(ErrSchema, "campaign %q", rec.CampaignID)
	}
	if rec.ManifestDigest != c.ManifestDigest {
		return Attempt{}, wrap(ErrManifestDigest, "have %s", digestHex(rec.ManifestDigest))
	}
	if rec.EvaluationDigest != c.EvaluationDigest {
		return Attempt{}, wrap(ErrEvaluatorDigest, "have %s", digestHex(rec.EvaluationDigest))
	}
	if rec.SplitID != sp.ID {
		return Attempt{}, wrap(ErrSplit, "record split %q, scoring %q", rec.SplitID, sp.ID)
	}
	task, ok := sp.ByID[rec.TaskID]
	if !ok {
		return Attempt{}, wrap(ErrUnknownTask, "%s", rec.TaskID)
	}
	if rec.InputDigest != task.InputDigest {
		return Attempt{}, wrap(ErrInputDigest, "task %s", rec.TaskID)
	}
	if rec.License != c.Manifest.License {
		return Attempt{}, wrap(ErrLicense, "record %q, campaign %q", rec.License, c.Manifest.License)
	}
	if rec.Attempt < 1 {
		return Attempt{}, wrap(ErrSchema, "attempt %d", rec.Attempt)
	}
	if rec.VerificationState != "submitted" {
		return Attempt{}, wrap(ErrSchema, "verification_state %q at submission", rec.VerificationState)
	}
	a := Attempt{Arm: arm, TaskID: rec.TaskID, Attempt: rec.Attempt, Status: rec.Outcome, Rec: rec}
	if rec.Outcome == StatusSubmitted {
		if rec.AnswerArtifactDigest == nil {
			return Attempt{}, wrap(ErrArtifact, "submitted attempt has no answer artifact")
		}
		body, ok := artifacts[*rec.AnswerArtifactDigest]
		if !ok {
			return Attempt{}, wrap(ErrArtifact, "artifact %s missing", digestHex(*rec.AnswerArtifactDigest))
		}
		a.Answer = string(body)
	} else if rec.AnswerArtifactDigest != nil {
		return Attempt{}, wrap(ErrSchema, "status %q must not carry an answer artifact", rec.Outcome)
	}
	var err error
	a.Outcome, err = classify(rec.Outcome, a.Answer, gold[rec.TaskID])
	if err != nil {
		return Attempt{}, err
	}
	return a, nil
}

// classify maps a submitted status and the answer to the scorer's outcome.
func classify(status, answer, gold string) (Outcome, error) {
	switch status {
	case StatusSubmitted:
		if Normalize(answer) == Normalize(gold) {
			return Correct, nil
		}
		return Wrong, nil
	case StatusFailed:
		return Failed, nil
	case StatusTimeout:
		return Timeout, nil
	case StatusIncomplete:
		return Incomplete, nil
	}
	return "", wrap(ErrSchema, "status %q", status)
}

// checkCoverage requires every task of the split to have exactly the arm's
// declared attempts, numbered 1..n, with no duplicates. Anything else is an
// unequal input set.
func checkCoverage(arm string, spec ArmSpec, sp *Split, atts []Attempt) (map[string][]Attempt, error) {
	byTask := map[string][]Attempt{}
	seen := map[string]bool{}
	for _, a := range atts {
		key := fmt.Sprintf("%s#%d", a.TaskID, a.Attempt)
		if seen[key] {
			return nil, wrap(ErrDuplicateAtt, "arm %s %s", arm, key)
		}
		seen[key] = true
		byTask[a.TaskID] = append(byTask[a.TaskID], a)
	}
	for _, t := range sp.Tasks {
		group := byTask[t.TaskID]
		if int64(len(group)) != spec.Attempts {
			return nil, wrap(ErrUnequalInputs, "arm %s task %s has %d attempts, declared %d", arm, t.TaskID, len(group), spec.Attempts)
		}
		for _, a := range group {
			if a.Attempt > spec.Attempts {
				return nil, wrap(ErrUnequalInputs, "arm %s task %s attempt %d above declared %d", arm, t.TaskID, a.Attempt, spec.Attempts)
			}
		}
	}
	if len(byTask) != len(sp.Tasks) {
		return nil, wrap(ErrUnequalInputs, "arm %s covers %d tasks, split %s has %d", arm, len(byTask), sp.ID, len(sp.Tasks))
	}
	return byTask, nil
}

// aggregate turns one task's attempts into the arm's task outcome.
//   - single: the one attempt is the outcome.
//   - unique_plurality: submitted answers vote on their normalized value. The
//     value with a strictly largest count wins and is compared with gold. A tie
//     is wrong. If no attempt produced an answer, the precedence failure kind
//     (timeout, failed, incomplete) is the outcome.
func aggregate(rule, gold string, group []Attempt) (Outcome, error) {
	switch rule {
	case "single":
		if len(group) != 1 {
			return "", wrap(ErrPreregistration, "single aggregation needs one attempt, have %d", len(group))
		}
		return group[0].Outcome, nil
	case "unique_plurality":
		votes := map[string]int{}
		for _, a := range group {
			if a.Status == StatusSubmitted {
				votes[Normalize(a.Answer)]++
			}
		}
		if len(votes) == 0 {
			return precedenceFailure(group), nil
		}
		best, bestN, ties := "", 0, 0
		for ans, n := range votes {
			switch {
			case n > bestN:
				best, bestN, ties = ans, n, 1
			case n == bestN:
				ties++
			}
		}
		if ties > 1 {
			return Wrong, nil
		}
		if best == Normalize(gold) {
			return Correct, nil
		}
		return Wrong, nil
	}
	return "", wrap(ErrPreregistration, "aggregation %q", rule)
}

// precedenceFailure picks the most specific failure present among attempts:
// timeout, then failed, then incomplete. Callers guarantee at least one attempt.
func precedenceFailure(group []Attempt) Outcome {
	for _, want := range []Outcome{Timeout, Failed, Incomplete} {
		for _, a := range group {
			if a.Outcome == want {
				return want
			}
		}
	}
	return Incomplete
}

func anyCorrect(group []Attempt) bool {
	for _, a := range group {
		if a.Outcome == Correct {
			return true
		}
	}
	return false
}
