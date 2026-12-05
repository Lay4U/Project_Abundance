// SPDX-License-Identifier: Apache-2.0

package participate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/eval"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// ManualArm is the arm name of an answer produced outside this node. The
// pre-registered arms S1..S4 belong to the evaluation harness, not to participants.
const ManualArm = "manual"

// ErrRejected wraps every reason a result bundle is refused. Nothing is stored for a rejected bundle.
var ErrRejected = errors.New("participate: result rejected")

// ResultBundle is an abundance-eval-result/1 record plus two fields the record
// does not have: Provider (the adapter contract names one) and Answer (the
// record refers to the answer only by its digest, which must be checkable).
type ResultBundle struct {
	eval.Record
	Provider string `json:"provider"`
	Answer   string `json:"answer"`
}

// Checked is a bundle that passed every check, with the campaign it belongs to.
type Checked struct {
	Bundle   ResultBundle
	Raw      []byte
	Campaign *eval.Campaign
	Task     eval.Task
}

// CheckResult validates a bundle against its campaign. It makes no change. Every
// check that fails names the reason, so the operator can fix the bundle.
func CheckResult(c *eval.Campaign, raw []byte) (Checked, error) {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return Checked{}, reject("not a JSON object: %v", err)
	}
	if head.Schema != eval.ResultSchema {
		return Checked{}, reject("unknown schema %q, expected %s", head.Schema, eval.ResultSchema)
	}
	var b ResultBundle
	if err := strictDecode(raw, &b); err != nil {
		return Checked{}, reject("bundle fields: %v", err)
	}
	if err := checkMetadata(c, b); err != nil {
		return Checked{}, err
	}
	task, err := findTask(c, b)
	if err != nil {
		return Checked{}, err
	}
	if err := checkAnswer(c, b, raw); err != nil {
		return Checked{}, err
	}
	return Checked{Bundle: b, Raw: raw, Campaign: c, Task: task}, nil
}

// checkMetadata compares the bundle's digests and license with the campaign.
func checkMetadata(c *eval.Campaign, b ResultBundle) error {
	if b.CampaignID != c.Manifest.CampaignID {
		return reject("campaign_id %q is not %q", b.CampaignID, c.Manifest.CampaignID)
	}
	if strings.TrimSpace(b.License) == "" {
		return reject("license is missing")
	}
	if b.License != c.Manifest.License {
		return reject("license %q does not match the campaign license %q", b.License, c.Manifest.License)
	}
	if b.ManifestDigest != c.ManifestDigest {
		return reject("manifest_digest does not match the campaign manifest")
	}
	if b.EvaluationDigest != c.EvaluationDigest {
		return reject("evaluation_digest does not match the campaign preregistration")
	}
	if b.Arm != ManualArm {
		return reject("arm %q: manual results must use arm %q", b.Arm, ManualArm)
	}
	if b.Attempt < 1 {
		return reject("attempt must be at least 1")
	}
	if b.VerificationState != "" && b.VerificationState != "unverified" {
		return reject("verification_state %q: an import never sets a verification state", b.VerificationState)
	}
	if strings.TrimSpace(b.ModelID) == "" || strings.TrimSpace(b.Provider) == "" {
		return reject("model_id and provider must name what produced the answer")
	}
	if b.ResourceObserved.CostMicros != nil && *b.ResourceObserved.CostMicros < 0 {
		return reject("observed cost must not be negative")
	}
	return nil
}

// findTask looks the task up in the campaign and checks its input digest.
func findTask(c *eval.Campaign, b ResultBundle) (eval.Task, error) {
	for _, split := range []string{"dev", "heldout"} {
		t, ok := c.Splits[split].ByID[b.TaskID]
		if !ok {
			continue
		}
		if b.SplitID != split {
			return eval.Task{}, reject("task %s is in split %s, not %s", b.TaskID, split, b.SplitID)
		}
		if b.InputDigest != t.InputDigest {
			return eval.Task{}, reject("input_digest does not match task %s", b.TaskID)
		}
		return t, nil
	}
	return eval.Task{}, reject("task %q is not in campaign %s", b.TaskID, c.Manifest.CampaignID)
}

// checkAnswer checks the answer digest, the public-safety scrub and the canary.
func checkAnswer(c *eval.Campaign, b ResultBundle, raw []byte) error {
	if strings.TrimSpace(b.Answer) == "" {
		return reject("answer is empty")
	}
	if b.AnswerArtifactDigest == nil {
		return reject("answer_artifact_digest is missing")
	}
	if got := sha256Digest([]byte(b.Answer)); got != *b.AnswerArtifactDigest {
		return reject("answer hash %s does not match answer_artifact_digest", got)
	}
	// The scrubber refuses; it never rewrites, because a rewritten answer is not the one the participant gave.
	if contribute.HasSecretShape(string(raw)) {
		return reject("bundle contains secret-shaped or personal text (key, token, credential URL, or e-mail)")
	}
	if strings.Contains(string(raw), c.Manifest.Canary) {
		return reject("bundle contains the campaign canary")
	}
	return nil
}

// strictDecode rejects unknown fields, so a typo in a bundle is an error.
func strictDecode(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the bundle")
	}
	return nil
}

func reject(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRejected, fmt.Sprintf(format, args...))
}

// sha256Digest is the "sha256:<hex>" form the campaign files use.
func sha256Digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Signer signs an event with this node's author key. *p2p.Identity satisfies it.
type Signer interface {
	SignEvent(e *protocol.Event) (*protocol.Event, error)
}

// Record stores the checked bundle and writes one signed result.submitted event
// for it. The bundle bytes are kept as an artifact, so anyone holding them can
// recompute the hash the event names. The event's adapter is "manual", so
// `contribute verify` refuses to re-run it: the result is not reproduced by this node.
func Record(ctx context.Context, idx *store.Index, signer Signer, ch Checked) (*protocol.Event, error) {
	manifestRaw, err := os.ReadFile(filepath.Join(ch.Campaign.Dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("participate: reading manifest: %w", err)
	}
	manifestHash, err := idx.PutArtifact(ctx, manifestRaw)
	if err != nil {
		return nil, fmt.Errorf("participate: storing manifest: %w", err)
	}
	campaignID := protocol.Ref(manifestHash)
	taskID := protocol.Ref(sha256Hex(campaignID + "/task/" + ch.Task.TaskID))
	bundleHash, err := idx.PutArtifact(ctx, ch.Raw)
	if err != nil {
		return nil, fmt.Errorf("participate: storing bundle: %w", err)
	}
	b := ch.Bundle
	e := &protocol.Event{
		Kind:       protocol.KindResultSubmitted,
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: campaignID,
		TaskID:     taskID,
		Parents:    []string{},
		CreatedAt:  protocol.Timestamp(time.Now().UTC()),
		Payload: map[string]any{
			"source":               "manual-import",
			"adapter":              "manual",
			"status":               "submitted",
			"artifact_manifest":    protocol.Ref(bundleHash),
			"answer_sha256":        strings.TrimPrefix(*b.AnswerArtifactDigest, "sha256:"),
			"eval_task_id":         b.TaskID,
			"eval_split":           b.SplitID,
			"eval_arm":             b.Arm,
			"attempt":              b.Attempt,
			"model_id":             b.ModelID,
			"provider":             b.Provider,
			"provider_version":     optString(b.ProviderVersion),
			"license":              b.License,
			"manifest_digest":      b.ManifestDigest,
			"evaluation_digest":    b.EvaluationDigest,
			"input_digest":         b.InputDigest,
			"observed_cost_micros": optInt(b.ResourceObserved.CostMicros),
			"verification_state":   "unverified",
		},
	}
	signed, err := signer.SignEvent(e)
	if err != nil {
		return nil, fmt.Errorf("participate: signing result: %w", err)
	}
	if _, err := idx.Ingest(ctx, signed); err != nil {
		return nil, fmt.Errorf("participate: storing result event: %w", err)
	}
	return signed, nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func optString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func optInt(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}
