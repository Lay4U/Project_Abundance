// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/project-abundance/abundance/protocol"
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
	// Status records the standing of a split, for example that a held-out
	// split is compromised. It is informational and covered by the manifest digest.
	Status map[string]string `json:"status,omitempty"`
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
	// CommitmentScheme is CommitmentSalted or CommitmentUnsalted.
	CommitmentScheme string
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
// heldout-v1-compromised/ is kept for history and is not scored.
var publicFiles = []string{
	"preregistration.json",
	"PROVENANCE.json",
	"LICENSE",
	"README.md",
	"heldout-v1-compromised/tasks.jsonl",
	"heldout-v1-compromised/commitment.sha256",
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
	cm, err := parseCommitment(commit)
	if err != nil {
		return nil, err
	}
	c.Commitment, c.CommitmentScheme = cm.digest, cm.scheme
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

// Commitment schemes. The salted scheme is the only one a new campaign may
// use; the unsalted scheme is read only so an old campaign stays verifiable.
const (
	// CommitmentSalted is sha256(nonce || canonical answers) with a random
	// nonce of at least MinNonceBytes bytes kept private until reveal.
	CommitmentSalted = "salted-v2"
	// CommitmentUnsalted is sha256 of the raw answers file. Anyone who can
	// guess the answers can confirm the guess, so it is marked compromised.
	CommitmentUnsalted = "unsalted (compromised)"
	// MinNonceBytes is the shortest accepted commitment nonce.
	MinNonceBytes = 32

	saltedMarker = "commitment=" + CommitmentSalted
)

type commitment struct {
	digest string
	scheme string
}

// parseCommitment reads "sha256:<hex>" from the first line of the commitment.
// A second field "commitment=salted-v2" selects the salted scheme; without it
// the line is a v1 unsalted commitment.
func parseCommitment(raw []byte) (commitment, error) {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return commitment{}, wrap(ErrCommitment, "empty commitment file")
	}
	first := strings.Fields(string(lines[0]))
	if len(first) == 0 || len(first[0]) != len("sha256:")+64 || !strings.HasPrefix(first[0], "sha256:") {
		return commitment{}, wrap(ErrCommitment, "first field is not a sha256 digest")
	}
	scheme := CommitmentUnsalted
	if len(first) > 1 && first[1] == saltedMarker {
		scheme = CommitmentSalted
	}
	return commitment{digest: first[0], scheme: scheme}, nil
}

// splitReveal separates a salted reveal file into its nonce and its answer
// lines. The nonce is the first line, {"nonce":"<hex>"}.
func splitReveal(raw []byte) ([]byte, []byte, error) {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return nil, nil, wrap(ErrCommitment, "reveal file is empty")
	}
	var n struct {
		Nonce string `json:"nonce"`
	}
	if err := strictDecode(lines[0], &n); err != nil {
		return nil, nil, wrap(ErrCommitment, "first line of a salted reveal must be {\"nonce\":\"<hex>\"}: %v", err)
	}
	nonce, err := hex.DecodeString(n.Nonce)
	if err != nil || len(nonce) < MinNonceBytes {
		return nil, nil, wrap(ErrCommitment, "nonce must be at least %d bytes of hex", MinNonceBytes)
	}
	return nonce, bytes.Join(lines[1:], []byte("\n")), nil
}

// canonicalAnswers is the committed form of an answer set: one RFC 8785 line
// per answer, ordered by task id, each ending in a newline.
func canonicalAnswers(answers map[string]string) ([]byte, error) {
	ids := make([]string, 0, len(answers))
	for id := range answers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var out []byte
	for _, id := range ids {
		line, err := protocol.CanonicalBytes(map[string]any{"task_id": id, "answer": answers[id]})
		if err != nil {
			return nil, err
		}
		out = append(append(out, line...), '\n')
	}
	return out, nil
}

func saltedDigest(nonce, canonical []byte) string {
	h := sha256.New()
	h.Write(nonce)
	h.Write(canonical)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// CommitHeldout creates a salted commitment for a held-out answer set. It
// returns the reveal file (nonce line, then one answer line per task) and the
// content of heldout_answers.sha256. The caller keeps the reveal file private
// until after scoring and publishes only the commitment.
func CommitHeldout(answers map[string]string) (reveal, commitmentFile []byte, err error) {
	nonce := make([]byte, MinNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("eval: generating nonce: %w", err)
	}
	canon, err := canonicalAnswers(answers)
	if err != nil {
		return nil, nil, err
	}
	reveal = append([]byte(`{"nonce":"`+hex.EncodeToString(nonce)+`"}`), '\n')
	reveal = append(reveal, canon...)
	line := saltedDigest(nonce, canon) + "  " + saltedMarker + " held-out answers; nonce revealed with the answers\n"
	return reveal, []byte(line), nil
}

// VerifyCommitment checks that revealBytes are the answers that were
// committed. It is the reveal check: the answers (and, for the salted scheme,
// the nonce) are published after scoring, and anyone can confirm they match
// the public digest.
func VerifyCommitment(commitmentRaw, revealBytes []byte) error {
	cm, err := parseCommitment(commitmentRaw)
	if err != nil {
		return err
	}
	var got string
	if cm.scheme == CommitmentSalted {
		nonce, answerLines, err := splitReveal(revealBytes)
		if err != nil {
			return err
		}
		parsed := map[string]string{}
		for i, line := range nonEmptyLines(answerLines) {
			var a struct {
				TaskID string `json:"task_id"`
				Answer string `json:"answer"`
			}
			if err := strictDecode(line, &a); err != nil {
				return wrap(ErrAnswers, "line %d: %v", i+2, err)
			}
			if _, dup := parsed[a.TaskID]; dup {
				return wrap(ErrAnswers, "task %s answered twice", a.TaskID)
			}
			parsed[a.TaskID] = a.Answer
		}
		canon, err := canonicalAnswers(parsed)
		if err != nil {
			return wrap(ErrCommitment, "canonical answers: %v", err)
		}
		got = saltedDigest(nonce, canon)
	} else {
		got = sha256Digest(revealBytes)
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(cm.digest)) != 1 {
		return wrap(ErrCommitment, "reveal hashes to %s, commitment %s (%s)", digestHex(got), digestHex(cm.digest), cm.scheme)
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
	answerLines := raw
	if cm, err := parseCommitment(commit); err == nil && cm.scheme == CommitmentSalted {
		if _, answerLines, err = splitReveal(raw); err != nil {
			return nil, nil, err
		}
	}
	ans, err := parseAnswers(answerLines, c.Splits["heldout"])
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
