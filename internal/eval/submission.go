// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Record is one line of <arm>/results.jsonl: one attempt of one task in one arm.
// Attempt is an addition to the brief's field list; it is needed to tell the
// attempts of S2/S3 apart.
type Record struct {
	Schema               string           `json:"schema"`
	CampaignID           string           `json:"campaign_id"`
	ManifestDigest       string           `json:"manifest_digest"`
	TaskID               string           `json:"task_id"`
	SplitID              string           `json:"split_id"`
	InputDigest          string           `json:"input_digest"`
	EvaluationDigest     string           `json:"evaluation_digest"`
	Arm                  string           `json:"arm"`
	Attempt              int64            `json:"attempt"`
	ModelID              string           `json:"model_id"`
	ProviderVersion      *string          `json:"provider_version"`
	ResourceLimits       ResourceLimits   `json:"resource_limits"`
	ResourceObserved     ResourceObserved `json:"resource_observed"`
	Outcome              string           `json:"outcome"`
	AnswerArtifactDigest *string          `json:"answer_artifact_digest"`
	License              string           `json:"license"`
	VerificationState    string           `json:"verification_state"`
}

// ResourceLimits are the limits agreed before the run.
type ResourceLimits struct {
	MaxRuntimeSeconds int64 `json:"max_runtime_seconds"`
	MaxAPICostMicros  int64 `json:"max_api_cost_micros"`
}

// ResourceObserved holds measured resources. A nil field means "not measured"
// and is counted as unknown, never as zero.
type ResourceObserved struct {
	InputTokens  *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	ElapsedMS    *int64 `json:"elapsed_ms"`
	CostMicros   *int64 `json:"cost_micros"`
}

// SubmissionSet is a directory of submitted attempts:
//
//	<dir>/origin.json            origin of the set: fixture, model or manual
//	<dir>/<arm>/results.jsonl    one Record per attempt, for S1..S4
//	<dir>/artifacts/<hex>        answer bytes; file name is the sha256 of content
type SubmissionSet struct {
	Origin    string
	Records   map[string][]Record
	Artifacts map[string][]byte // keyed by "sha256:<hex>"
	// Files holds every file's raw bytes, keyed by slash path, for the leakage scan.
	Files map[string][]byte
}

// originFile is the decoded origin.json.
type originFile struct {
	Schema string `json:"schema"`
	Origin string `json:"origin"`
	Note   string `json:"note"`
}

// LoadSubmissions reads a submission set. It refuses unknown arms, artifacts
// whose bytes do not match their names, and missing arms. Count and coverage
// checks happen later, against the split.
func LoadSubmissions(dir string) (*SubmissionSet, error) {
	s := &SubmissionSet{Records: map[string][]Record{}, Artifacts: map[string][]byte{}, Files: map[string][]byte{}}
	raw, err := os.ReadFile(filepath.Join(dir, "origin.json"))
	if err != nil {
		return nil, fmt.Errorf("eval: reading origin.json: %w", err)
	}
	var o originFile
	if err := strictDecode(raw, &o); err != nil {
		return nil, wrap(ErrSchema, "origin.json: %v", err)
	}
	if o.Schema != OriginSchema || (o.Origin != "fixture" && o.Origin != "model" && o.Origin != "manual") {
		return nil, wrap(ErrSchema, "origin.json schema %q origin %q", o.Schema, o.Origin)
	}
	s.Origin = o.Origin
	s.Files["origin.json"] = raw

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("eval: opening submissions: %w", err)
	}
	defer root.Close()
	// The walk runs inside os.Root, so a path cannot leave dir. Entries that are
	// not regular files (symlinks included) are refused, never followed.
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return wrap(ErrSchema, "submissions entry %s is not a regular file", p)
		}
		if p == "origin.json" {
			return nil
		}
		body, err := fs.ReadFile(root.FS(), p)
		if err != nil {
			return err
		}
		s.Files[p] = body
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("eval: walking submissions: %w", err)
	}

	for name, body := range s.Files {
		if strings.HasPrefix(name, "artifacts/") {
			digest := sha256Digest(body)
			if filepath.Base(name) != strings.TrimPrefix(digest, "sha256:") {
				return nil, wrap(ErrArtifact, "%s does not hash to its name", name)
			}
			s.Artifacts[digest] = body
		}
	}
	for _, arm := range ArmIDs {
		body, ok := s.Files[arm+"/results.jsonl"]
		if !ok {
			return nil, wrap(ErrUnequalInputs, "arm %s has no results.jsonl", arm)
		}
		if s.Records[arm], err = decodeRecords(arm, body); err != nil {
			return nil, err
		}
	}
	// The manual arm is optional: it holds imported participant answers.
	if body, ok := s.Files[ManualArm+"/results.jsonl"]; ok {
		if s.Records[ManualArm], err = decodeRecords(ManualArm, body); err != nil {
			return nil, err
		}
	}
	for name := range s.Files {
		if !isKnownSubmissionFile(name) {
			return nil, wrap(ErrSchema, "unexpected file %s in submissions", name)
		}
	}
	return s, nil
}

// decodeRecords parses one arm's results.jsonl with strict field checks.
func decodeRecords(arm string, body []byte) ([]Record, error) {
	var out []Record
	for i, line := range nonEmptyLines(body) {
		var r Record
		if err := strictDecode(line, &r); err != nil {
			return nil, wrap(ErrSchema, "%s/results.jsonl line %d: %v", arm, i+1, err)
		}
		out = append(out, r)
	}
	return out, nil
}

func isKnownSubmissionFile(name string) bool {
	if name == "origin.json" || name == GenerationFile || strings.HasPrefix(name, "artifacts/") {
		return true
	}
	for _, arm := range append(append([]string{}, ArmIDs...), ManualArm) {
		if name == arm+"/results.jsonl" {
			return true
		}
	}
	return false
}

// CheckLeakage rejects a submission set that contains the campaign canary or any
// line of the held-out answer file. The scan is byte-level over every file,
// including answer artifacts. It cannot detect a correct answer that is guessed
// without the record format; that limit is stated in the verification report.
func (s *SubmissionSet) CheckLeakage(canary string, heldoutLines [][]byte) error {
	names := make([]string, 0, len(s.Files))
	for n := range s.Files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		body := s.Files[name]
		if canary != "" && bytes.Contains(body, []byte(canary)) {
			return wrap(ErrLeakage, "%s contains the campaign canary", name)
		}
		for _, line := range heldoutLines {
			if len(line) > 0 && bytes.Contains(body, line) {
				return wrap(ErrLeakage, "%s contains a held-out answer record", name)
			}
		}
	}
	return nil
}
