// SPDX-License-Identifier: Apache-2.0

// Package eval is the evaluation harness of the V07-06 limited collective
// evaluation (ASI.md §5). It compares answers that were submitted for a fixed,
// pre-registered campaign and computes the statistics of that comparison.
//
// The package does not call models, run tools, generate tasks or change its own
// evaluation. Answers come from submitted files only. Every number in a report
// is an integer: scores are parts per million (ppm) and costs are micros, so the
// report can be canonicalized with internal/protocol's integer-only rules.
//
// Outcome classes are correct, wrong, failed, timeout and incomplete. Every
// attempt stays in the denominator. Uncertain results are never counted as
// success.
package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/project-abundance/abundance/protocol"
)

// Schema and format identifiers. A change to any field set bumps the suffix.
const (
	ResultSchema   = "abundance-eval-result/1"
	ManifestSchema = "abundance-eval-manifest/1"
	PrereqSchema   = "abundance-eval-prereg/1"
	OriginSchema   = "abundance-eval-submission-set/1"
	ReportSchema   = "abundance-eval-report/1"
	BundleFormat   = "abundance-eval-bundle/1"

	// ScorerVersion names the scoring code. It is part of the evaluation digest,
	// so changing the scorer changes the digest that submissions must carry.
	ScorerVersion = "exact-match-eval-v1"

	// PPM is the integer scale used for every rate and score.
	PPM = 1_000_000

	// CommitmentFile is the public commitment to the held-out answers.
	CommitmentFile = "heldout_answers.sha256"
)

// ArmIDs are the four pre-registered arms, in report order.
var ArmIDs = []string{"S1", "S2", "S3", "S4"}

// ManualArm holds imported participant answers (one attempt per task). It is not
// pre-registered; its report row is marked manual-import.
const ManualArm = "manual"

// GenerationFile is written by `abundance eval generate` next to origin.json. It
// records the arms, the token budget and the calls made. It is not scored.
const GenerationFile = "generation.json"

// Outcome is the classification of one attempt or of one task in one arm.
type Outcome string

const (
	Correct    Outcome = "correct"
	Wrong      Outcome = "wrong"
	Failed     Outcome = "failed"
	Timeout    Outcome = "timeout"
	Incomplete Outcome = "incomplete"
)

// Submission statuses written by the answering side. The scorer turns a
// "submitted" status into correct or wrong; the others keep their name.
const (
	StatusSubmitted  = "submitted"
	StatusFailed     = "failed"
	StatusTimeout    = "timeout"
	StatusIncomplete = "incomplete"
)

// Errors returned by loading, checking and scoring. A rejection wraps one of
// these, so callers can test with errors.Is.
var (
	ErrSchema          = errors.New("eval: record or file schema is invalid")
	ErrFileDigest      = errors.New("eval: campaign file does not match its manifest digest")
	ErrManifestDigest  = errors.New("eval: record manifest digest does not match the campaign")
	ErrEvaluatorDigest = errors.New("eval: record evaluation digest does not match the scorer")
	ErrInputDigest     = errors.New("eval: record input digest does not match the task input")
	ErrLeakage         = errors.New("eval: submission contains the canary or held-out answers")
	ErrDuplicateTask   = errors.New("eval: a task appears more than once or in both splits")
	ErrUnequalInputs   = errors.New("eval: arm input set or attempt count differs from the split")
	ErrDuplicateAtt    = errors.New("eval: an attempt is recorded more than once")
	ErrUnknownTask     = errors.New("eval: record names a task that is not in the split")
	ErrSplit           = errors.New("eval: record belongs to another split")
	ErrLicense         = errors.New("eval: record license differs from the campaign license")
	ErrArtifact        = errors.New("eval: answer artifact is missing or does not hash to its name")
	ErrCommitment      = errors.New("eval: held-out answers do not match heldout_answers.sha256")
	ErrAnswers         = errors.New("eval: answers file is invalid or does not cover the split")
	ErrPreregistration = errors.New("eval: preregistration is invalid")
)

// sha256Digest returns "sha256:<hex>" for raw bytes.
func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// canonicalDigest returns the digest of the RFC 8785 form of a JSON document.
// Only integers are accepted inside the document, as protocol defines.
func canonicalDigest(raw []byte) (string, error) {
	v, err := decodeAny(raw)
	if err != nil {
		return "", err
	}
	return canonicalValueDigest(v)
}

func canonicalValueDigest(v any) (string, error) {
	h, err := protocol.SHA256Hex(v)
	if err != nil {
		return "", err
	}
	return "sha256:" + h, nil
}

// decodeAny decodes JSON keeping numbers as json.Number, so integers survive
// canonicalization without a float round trip.
func decodeAny(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// Normalize applies the declared exact-v1 normalization from
// preregistration.json: trim ASCII whitespace, remove one trailing '.', trim
// again, collapse ASCII whitespace runs to one space, lowercase ASCII letters.
func Normalize(s string) string {
	s = trimASCII(s)
	s = strings.TrimSuffix(s, ".")
	s = trimASCII(s)
	fields := strings.FieldsFunc(s, isASCIISpace)
	s = strings.Join(fields, " ")
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func isASCIISpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
}

func trimASCII(s string) string { return strings.TrimFunc(s, isASCIISpace) }

// digestHex is a small helper for error messages: it shortens a digest.
func digestHex(d string) string {
	if len(d) > 19 {
		return d[:19] + "..."
	}
	return d
}

func wrap(sentinel error, format string, args ...any) error {
	return fmt.Errorf("%w: %s", sentinel, fmt.Sprintf(format, args...))
}
