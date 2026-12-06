// SPDX-License-Identifier: Apache-2.0

package state

import (
	"sort"

	"github.com/project-abundance/abundance/protocol"
)

// DefaultMinIndependentReproductions is the campaign policy threshold used when
// Options.MinIndependentReproductions is zero: two operators, each with a
// confirmed-independent reproduction, before a result counts as accepted.
const DefaultMinIndependentReproductions = 2

// VerificationState is the verification state of one submitted result. It is a
// result-level view; the §6.3 task state is derived from these states.
//
// The rule that shapes all of them: a signature proves who authored an event,
// never that the result is correct or that the verifier is independent. A
// result is accepted only when enough distinct operators (operator_id labels,
// not signing keys) reproduce it with complete evidence.
type VerificationState string

const (
	// VerificationSubmitted: a result exists and nothing counted has verified it.
	VerificationSubmitted VerificationState = "submitted"
	// VerificationEvidenceIncomplete: a reproduction claim lacks required evidence
	// fields (hashes, policy version, conflict declaration), or the task lacks the
	// expectations those fields are checked against. Such a claim counts for nothing.
	VerificationEvidenceIncomplete VerificationState = "evidence_incomplete"
	// VerificationScored: at least one reproduction with confirmed independence,
	// but fewer distinct operators than the policy threshold.
	VerificationScored VerificationState = "scored"
	// VerificationReproduced: the policy threshold of confirmed-independent
	// operators is met and no counted reproduction has unconfirmed independence.
	VerificationReproduced VerificationState = "reproduced"
	// VerificationIndependenceUnconfirmed: a reproduction exists whose operator
	// independence is not evidenced (no operator_id, no evidence label, or a
	// declared conflict of interest).
	VerificationIndependenceUnconfirmed VerificationState = "independence_unconfirmed"
	// VerificationDisputed: a dispute, a digest mismatch, or conflicting verdicts.
	VerificationDisputed VerificationState = "disputed"
	// VerificationRetracted: an artifact.retracted event covers the result. The
	// earlier evidence stays in the view.
	VerificationRetracted VerificationState = "retracted"
)

// Exclusion reasons. Every verify.report stays in the view; the exclusion says
// why it does not count toward acceptance.
const (
	ExclusionUnattributed    = "unattributed"
	ExclusionUnknownVerdict  = "unknown_verdict"
	ExclusionDispute         = "dispute_recorded"
	ExclusionSelf            = "self_verification"
	ExclusionDuplicateKey    = "duplicate_key"
	ExclusionMissingEvidence = "missing_evidence"
	ExclusionDigest          = "digest_mismatch"
	ExclusionConflict        = "conflict_of_interest"
	ExclusionIndependence    = "independence_unconfirmed"
	ExclusionSameOperator    = "same_operator"
	ExclusionInvalidConflict = "invalid_conflict_declaration"
	ExclusionUntrusted       = "untrusted_verifier"
)

// NoConflictOfInterest is the only conflict declaration that lets a verifier count.
const NoConflictOfInterest = "none"

// conflictKinds is the closed set of conflict_of_interest values a verify.report
// may declare. A declared kind other than "none" excludes the verifier. A value
// outside this set is not understood, so it is never treated as "no conflict".
var conflictKinds = map[string]bool{
	NoConflictOfInterest: true,
	"shared_operator":    true,
	"shared_host":        true,
	"employment":         true,
	"financial":          true,
	"other":              true,
}

// resultTally is what one result's verify.report events add up to.
type resultTally struct {
	disputed  bool
	unlabeled bool
	missing   bool
	operators map[string]bool
}

// assessResults sets the verification state of every result of a task and the
// exclusion of every report. It reads the whole report set, never arrival order:
// reports are already sorted by event id, and each rule is a property of the set.
func assessResults(t *Task, minimum int, trusted map[string]string) {
	index := make(map[string]int, len(t.Results))
	for i, r := range t.Results {
		index[r.EventID] = i
	}
	attached := make([][]int, len(t.Results))
	t.UntrustedReports = 0
	t.unattributedDispute = false
	for ri := range t.Reports {
		rep := &t.Reports[ri]
		rep.Exclusion = ""
		rep.TrustedOperator = ""
		operator, isTrusted := trusted[rep.AuthorKey]
		if !isTrusted {
			// Informational only: neither a reproduction nor a dispute from an
			// untrusted key changes any state.
			rep.Exclusion = ExclusionUntrusted
			t.UntrustedReports++
			continue
		}
		rep.TrustedOperator = operator
		i, ok := index[rep.ResultEventID]
		if !ok {
			rep.Exclusion = ExclusionUnattributed
			if rep.Verdict == VerdictDisputed {
				t.unattributedDispute = true
			}
			continue
		}
		attached[i] = append(attached[i], ri)
	}

	union := map[string]bool{}
	for i := range t.Results {
		r := &t.Results[i]
		tally := tallyReports(t, r, attached[i])
		ops := tally.operators
		for op := range ops {
			union[op] = true
		}
		r.Operators = sortedKeys(ops)
		r.Verification = pickVerification(t, r, tally, minimum)
	}
	t.IndependentReproductions = len(union)
}

// tallyReports applies the independence rules to the reports of one result.
// A disputed verdict always counts as a dispute; a reproduced verdict counts
// only when it comes from a key other than the result's author, the first such
// verdict per key is the one considered, it has complete evidence, its digests
// match the task, and its operator and conflict declarations are confirmed.
func tallyReports(t *Task, r *Result, reports []int) resultTally {
	tally := resultTally{operators: map[string]bool{}}
	seen := map[string]bool{}
	for _, ri := range reports {
		rep := &t.Reports[ri]
		if rep.Verdict == VerdictDisputed {
			tally.disputed = true
			rep.Exclusion = ExclusionDispute
			continue
		}
		if rep.Verdict != VerdictReproduced {
			rep.Exclusion = ExclusionUnknownVerdict
			continue
		}
		if rep.AuthorKey == r.AuthorKey {
			rep.Exclusion = ExclusionSelf
			continue
		}
		if seen[rep.AuthorKey] {
			rep.Exclusion = ExclusionDuplicateKey
			continue
		}
		seen[rep.AuthorKey] = true
		switch {
		case !hasEvidence(t, rep):
			rep.Exclusion = ExclusionMissingEvidence
			tally.missing = true
		case digestMismatch(t, r, rep):
			rep.Exclusion = ExclusionDigest
			tally.disputed = true
		case !conflictKinds[rep.ConflictOfInterest]:
			rep.Exclusion = ExclusionInvalidConflict
			tally.unlabeled = true
		case rep.ConflictOfInterest != NoConflictOfInterest:
			rep.Exclusion = ExclusionConflict
			tally.unlabeled = true
		case rep.TrustedOperator == "" || rep.IndependenceEvidence == "":
			rep.Exclusion = ExclusionIndependence
			tally.unlabeled = true
		case r.OperatorID != "" && rep.TrustedOperator == r.OperatorID:
			// The executor's operator verifying its own work is not independent.
			rep.Exclusion = ExclusionSameOperator
		case tally.operators[rep.TrustedOperator]:
			rep.Exclusion = ExclusionSameOperator
		default:
			tally.operators[rep.TrustedOperator] = true
		}
	}
	return tally
}

// pickVerification applies the result precedence: retraction, then dispute, then
// unconfirmed independence, then the threshold, then partial evidence.
func pickVerification(t *Task, r *Result, tally resultTally, minimum int) VerificationState {
	switch {
	case retractedBy(t, r):
		return VerificationRetracted
	case tally.disputed:
		return VerificationDisputed
	case tally.unlabeled:
		return VerificationIndependenceUnconfirmed
	case len(tally.operators) >= minimum:
		return VerificationReproduced
	case len(tally.operators) > 0:
		return VerificationScored
	case tally.missing:
		return VerificationEvidenceIncomplete
	default:
		return VerificationSubmitted
	}
}

// hasEvidence reports whether a verify.report carries every required field and
// the task has the expectations those fields are checked against.
func hasEvidence(t *Task, rep *Report) bool {
	return rep.ResultHash != "" && rep.InputDigest != "" && rep.EvaluatorDigest != "" &&
		rep.PolicyVersion != "" && rep.ConflictOfInterest != "" &&
		t.InputDigest != "" && t.EvaluatorDigest != ""
}

// digestMismatch reports whether a verifier checked a different input, evaluator
// or result than the task and result name.
func digestMismatch(t *Task, r *Result, rep *Report) bool {
	if rep.InputDigest != t.InputDigest || rep.EvaluatorDigest != t.EvaluatorDigest {
		return true
	}
	for _, h := range r.ArtifactHashes {
		if h == rep.ResultHash {
			return false
		}
	}
	return true
}

// retractedBy reports whether an accepted retraction names an artifact of the
// result. A retraction with no artifact list retracts nothing (it is rejected earlier).
func retractedBy(t *Task, r *Result) bool {
	for _, ret := range t.Retracted {
		for _, h := range ret.ArtifactHashes {
			for _, own := range r.ArtifactHashes {
				if h == own {
					return true
				}
			}
		}
	}
	return false
}

// acceptedResults counts results whose verification is reproduced.
func acceptedResults(t Task) int {
	n := 0
	for _, r := range t.Results {
		if r.Verification == VerificationReproduced {
			n++
		}
	}
	return n
}

// digestAt reads a payload digest field and returns its bare hex form, or "" when
// the field is absent or is not a valid artifact address.
func digestAt(payload map[string]any, key string) string {
	addr, ok := protocol.ArtifactAddress(stringAt(payload, key))
	if !ok {
		return ""
	}
	return addr
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}
