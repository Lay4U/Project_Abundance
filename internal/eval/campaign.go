// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Manifest is campaigns/<id>/manifest.json. Files maps each public campaign
// file to its "sha256:<hex>" digest, so a loader can check every input before
// scoring. The manifest digest is the RFC 8785 digest of the whole file.
type Manifest struct {
	Schema     string            `json:"schema"`
	CampaignID string            `json:"campaign_id"`
	Synthetic  bool              `json:"synthetic"`
	License    string            `json:"license"`
	Canary     string            `json:"canary"`
	Files      map[string]string `json:"files"`
}

// Task is one line of dev/tasks.jsonl or heldout/tasks.jsonl. Tasks carry only
// public inputs; the answer lives elsewhere.
type Task struct {
	TaskID      string         `json:"task_id"`
	Family      string         `json:"family"`
	Split       string         `json:"split"`
	Canary      string         `json:"canary"`
	Input       map[string]any `json:"input"`
	InputDigest string         `json:"-"`
}

// Split is one data split of a campaign.
type Split struct {
	ID    string
	Tasks []Task
	ByID  map[string]Task
}

// Campaign is a loaded, integrity-checked campaign directory.
type Campaign struct {
	Dir              string
	Manifest         Manifest
	ManifestDigest   string
	Prereg           Preregistration
	EvaluationDigest string
	Splits           map[string]*Split
	// DevAnswers is the public answer key of the dev split.
	DevAnswers map[string]string
	// Commitment is the digest in heldout_answers.sha256.
	Commitment string
}

// Preregistration is campaigns/<id>/preregistration.json. Only the fields the
// scorer and statistics use are typed; the whole document is part of the
// evaluation digest.
type Preregistration struct {
	Schema      string             `json:"schema"`
	CampaignID  string             `json:"campaign_id"`
	Arms        map[string]ArmSpec `json:"arms"`
	Scorer      ScorerSpec         `json:"scorer"`
	Comparisons [][2]string        `json:"comparisons"`
	Statistics  StatisticsSpec     `json:"statistics"`
}

// ArmSpec declares the attempts per task and the aggregation rule of one arm.
type ArmSpec struct {
	Attempts    int64  `json:"attempts"`
	Aggregation string `json:"aggregation"`
}

// ScorerSpec names the scorer and the normalization it applies.
type ScorerSpec struct {
	ID            string `json:"id"`
	Normalization string `json:"normalization"`
}

// StatisticsSpec holds the fixed inputs of the statistics: the bootstrap seed
// and resample count, and the compute-matching tolerance.
type StatisticsSpec struct {
	PairedBootstrap struct {
		Resamples int64  `json:"resamples"`
		Seed      uint64 `json:"seed"`
	} `json:"paired_bootstrap"`
	ComputeMatching struct {
		TolerancePPM int64 `json:"tolerance_ppm"`
	} `json:"compute_matching"`
}

// publicFiles are the campaign files that are listed in the manifest and
// copied into an export bundle. The held-out answers are never in this list.
var publicFiles = []string{
	"preregistration.json",
	"PROVENANCE.json",
	"LICENSE",
	"dev/tasks.jsonl",
	"dev/answers.jsonl",
	"heldout/tasks.jsonl",
	CommitmentFile,
}

// PrivateHeldoutPath is where the operator keeps the held-out answers until
// reveal. The path is gitignored.
const PrivateHeldoutPath = "private/heldout_answers.jsonl"

// LoadCampaign reads and verifies a campaign directory: manifest schema, every
// listed file's digest, preregistration shape, task splits, and the
// duplicate-task rule across splits.
func LoadCampaign(dir string) (*Campaign, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("eval: reading manifest: %w", err)
	}
	var m Manifest
	if err := strictDecode(raw, &m); err != nil {
		return nil, wrap(ErrSchema, "manifest.json: %v", err)
	}
	if m.Schema != ManifestSchema {
		return nil, wrap(ErrSchema, "manifest schema %q", m.Schema)
	}
	if m.Canary == "" || m.License == "" {
		return nil, wrap(ErrSchema, "manifest needs canary and license")
	}
	mDigest, err := canonicalDigest(raw)
	if err != nil {
		return nil, wrap(ErrSchema, "manifest canonical form: %v", err)
	}
	for _, rel := range publicFiles {
		if _, ok := m.Files[rel]; !ok {
			return nil, wrap(ErrSchema, "manifest does not list %s", rel)
		}
	}
	for rel, want := range m.Files {
		body, err := readCampaignFile(dir, rel)
		if err != nil {
			return nil, err
		}
		if got := sha256Digest(body); got != want {
			return nil, wrap(ErrFileDigest, "%s has %s, manifest says %s", rel, digestHex(got), digestHex(want))
		}
	}

	prRaw, err := readCampaignFile(dir, "preregistration.json")
	if err != nil {
		return nil, err
	}
	// The preregistration has descriptive fields this package does not type. It
	// is not decoded strictly; its whole content is covered by the evaluation digest.
	var pr Preregistration
	if err := json.Unmarshal(prRaw, &pr); err != nil {
		return nil, wrap(ErrPreregistration, "%v", err)
	}
	if err := checkPreregistration(&pr, m.CampaignID); err != nil {
		return nil, err
	}
	prAny, err := decodeAny(prRaw)
	if err != nil {
		return nil, wrap(ErrPreregistration, "%v", err)
	}
	evalDigest, err := canonicalValueDigest(map[string]any{"scorer_version": ScorerVersion, "preregistration": prAny})
	if err != nil {
		return nil, wrap(ErrPreregistration, "%v", err)
	}

	c := &Campaign{
		Dir:              dir,
		Manifest:         m,
		ManifestDigest:   mDigest,
		Prereg:           pr,
		EvaluationDigest: evalDigest,
		Splits:           map[string]*Split{},
	}
	if err := c.loadSplit("dev", "dev/tasks.jsonl"); err != nil {
		return nil, err
	}
	if err := c.loadSplit("heldout", "heldout/tasks.jsonl"); err != nil {
		return nil, err
	}
	if err := checkSplitOverlap(c.Splits); err != nil {
		return nil, err
	}
	if c.DevAnswers, err = c.loadAnswers("dev/answers.jsonl", "dev"); err != nil {
		return nil, err
	}
	commit, err := readCampaignFile(dir, CommitmentFile)
	if err != nil {
		return nil, err
	}
	if c.Commitment, err = parseCommitment(commit); err != nil {
		return nil, err
	}
	return c, nil
}

func checkPreregistration(pr *Preregistration, campaignID string) error {
	if pr.Schema != PrereqSchema {
		return wrap(ErrPreregistration, "schema %q", pr.Schema)
	}
	if pr.CampaignID != campaignID {
		return wrap(ErrPreregistration, "campaign %q does not match manifest %q", pr.CampaignID, campaignID)
	}
	if pr.Scorer.ID != ScorerVersion {
		return wrap(ErrPreregistration, "scorer %q is not %q", pr.Scorer.ID, ScorerVersion)
	}
	if len(pr.Arms) != len(ArmIDs) {
		return wrap(ErrPreregistration, "need exactly the arms %v", ArmIDs)
	}
	for _, arm := range ArmIDs {
		spec, ok := pr.Arms[arm]
		if !ok || spec.Attempts < 1 {
			return wrap(ErrPreregistration, "arm %s missing or has no attempts", arm)
		}
		if spec.Aggregation != "single" && spec.Aggregation != "unique_plurality" {
			return wrap(ErrPreregistration, "arm %s aggregation %q", arm, spec.Aggregation)
		}
	}
	if pr.Statistics.PairedBootstrap.Resamples < 1 {
		return wrap(ErrPreregistration, "bootstrap resamples must be positive")
	}
	return nil
}

func (c *Campaign) loadSplit(id, rel string) error {
	raw, err := readCampaignFile(c.Dir, rel)
	if err != nil {
		return err
	}
	s := &Split{ID: id, ByID: map[string]Task{}}
	for i, line := range nonEmptyLines(raw) {
		var t Task
		if err := strictDecode(line, &t); err != nil {
			return wrap(ErrSchema, "%s line %d: %v", rel, i+1, err)
		}
		if t.Split != id || t.TaskID == "" || t.Family == "" || t.Canary != c.Manifest.Canary {
			return wrap(ErrSchema, "%s line %d: split, task_id, family or canary is wrong", rel, i+1)
		}
		if _, dup := s.ByID[t.TaskID]; dup {
			return wrap(ErrDuplicateTask, "%s repeats %s", rel, t.TaskID)
		}
		input, err := decodeAny(line)
		if err != nil {
			return wrap(ErrSchema, "%s line %d: %v", rel, i+1, err)
		}
		t.InputDigest, err = canonicalValueDigest(input.(map[string]any)["input"])
		if err != nil {
			return wrap(ErrSchema, "%s line %d input: %v", rel, i+1, err)
		}
		s.Tasks = append(s.Tasks, t)
		s.ByID[t.TaskID] = t
	}
	if len(s.Tasks) == 0 {
		return wrap(ErrSchema, "%s has no tasks", rel)
	}
	c.Splits[id] = s
	return nil
}

// checkSplitOverlap rejects a task id or an input digest that appears in both
// splits. Training, development and held-out data must stay disjoint.
func checkSplitOverlap(splits map[string]*Split) error {
	seenID := map[string]string{}
	seenInput := map[string]string{}
	for _, id := range []string{"dev", "heldout"} {
		for _, t := range splits[id].Tasks {
			if other, ok := seenID[t.TaskID]; ok {
				return wrap(ErrDuplicateTask, "task %s in %s and %s", t.TaskID, other, id)
			}
			if other, ok := seenInput[t.InputDigest]; ok {
				return wrap(ErrDuplicateTask, "input of %s in %s and %s", t.TaskID, other, id)
			}
			seenID[t.TaskID] = id
			seenInput[t.InputDigest] = id
		}
	}
	return nil
}

func (c *Campaign) loadAnswers(rel, split string) (map[string]string, error) {
	raw, err := readCampaignFile(c.Dir, rel)
	if err != nil {
		return nil, err
	}
	return parseAnswers(raw, c.Splits[split])
}

// parseAnswers reads {"task_id","answer"} lines and requires exactly one answer
// for every task of the split.
func parseAnswers(raw []byte, s *Split) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range nonEmptyLines(raw) {
		var a struct {
			TaskID string `json:"task_id"`
			Answer string `json:"answer"`
		}
		if err := strictDecode(line, &a); err != nil {
			return nil, wrap(ErrAnswers, "line %d: %v", i+1, err)
		}
		if _, ok := s.ByID[a.TaskID]; !ok {
			return nil, wrap(ErrAnswers, "line %d names task %s outside %s", i+1, a.TaskID, s.ID)
		}
		if _, dup := out[a.TaskID]; dup {
			return nil, wrap(ErrAnswers, "task %s answered twice", a.TaskID)
		}
		out[a.TaskID] = a.Answer
	}
	if len(out) != len(s.Tasks) {
		return nil, wrap(ErrAnswers, "%d answers for %d tasks in %s", len(out), len(s.Tasks), s.ID)
	}
	return out, nil
}

// parseCommitment reads "sha256:<hex>" from the first line of the commitment.
func parseCommitment(raw []byte) (string, error) {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return "", wrap(ErrCommitment, "empty commitment file")
	}
	first := strings.Fields(string(lines[0]))
	if len(first) == 0 || len(first[0]) != len("sha256:")+64 || !strings.HasPrefix(first[0], "sha256:") {
		return "", wrap(ErrCommitment, "first field is not a sha256 digest")
	}
	return first[0], nil
}

// VerifyCommitment checks that answersBytes are the answers that were
// committed. It is the reveal check: the answers are published after scoring,
// and anyone can confirm they match the public digest.
func VerifyCommitment(commitmentRaw, answersBytes []byte) error {
	want, err := parseCommitment(commitmentRaw)
	if err != nil {
		return err
	}
	if got := sha256Digest(answersBytes); got != want {
		return wrap(ErrCommitment, "answers hash %s, commitment %s", digestHex(got), digestHex(want))
	}
	return nil
}

// LoadHeldoutAnswers reads the revealed held-out answers, verifies them against
// the commitment, and returns both the parsed key and the raw bytes (used by
// the leakage scan).
func (c *Campaign) LoadHeldoutAnswers(path string) (map[string]string, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("eval: reading held-out answers: %w", err)
	}
	commit, err := readCampaignFile(c.Dir, CommitmentFile)
	if err != nil {
		return nil, nil, err
	}
	if err := VerifyCommitment(commit, raw); err != nil {
		return nil, nil, err
	}
	ans, err := parseAnswers(raw, c.Splits["heldout"])
	if err != nil {
		return nil, nil, err
	}
	return ans, raw, nil
}

// readCampaignFile reads a manifest-relative path and refuses anything that
// is not local to the campaign directory.
func readCampaignFile(dir, rel string) ([]byte, error) {
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return nil, wrap(ErrSchema, "path %q is not local", rel)
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return nil, fmt.Errorf("eval: reading %s: %w", rel, err)
	}
	return b, nil
}

// strictDecode rejects unknown fields, so a typo in a submitted or committed
// document is an error and not silently ignored.
func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("trailing data after document")
	}
	return nil
}

// nonEmptyLines splits JSONL bytes into non-blank lines.
func nonEmptyLines(raw []byte) [][]byte {
	var out [][]byte
	for _, l := range bytes.Split(raw, []byte("\n")) {
		l = bytes.TrimRight(l, "\r")
		if len(bytes.TrimSpace(l)) > 0 {
			out = append(out, l)
		}
	}
	return out
}
