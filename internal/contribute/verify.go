// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/state"
	"github.com/project-abundance/abundance/protocol"
)

// VerifierPolicy names the rule behind a verify.report: the verifier runs the
// same approved executor again on the same input and compares artifact bytes.
// It is also the verification_policy_version the report declares.
const VerifierPolicy = "deterministic-rerun-v1"

// evidenceSelfDeclared labels an operator_id the verifier declares about itself.
const evidenceSelfDeclared = "self_declared_operator_id"

// ErrNotDeterministic means the result used an adapter that can give different
// answers on a second run, so a re-run cannot prove anything. Only `none` qualifies.
var ErrNotDeterministic = errors.New("contribute: only deterministic (adapter none) results can be re-run")

// ErrSelfVerification means this node's key is the result's author key. A result
// cannot count as its own reproduction, so the node refuses before re-running.
var ErrSelfVerification = errors.New("contribute: a node cannot verify its own result")

// ErrAlreadyVerified means this key already published a verify.report for the
// result. A second report from the same key adds no independence.
var ErrAlreadyVerified = errors.New("contribute: this key already verified the result")

// Verify re-runs the approved executor for a submitted result on this node and
// writes verify.report. "reproduced" means the artifact bytes match exactly;
// any other outcome is "disputed". The report is signed by this node, so the
// verdict is attributable to this verifier and only to it.
func (n *Node) Verify(ctx context.Context, resultID string) (string, error) {
	if !n.Consent.ContributionEnabled {
		return "", policy.ErrContributionDisabled
	}
	res, err := n.Index.Event(ctx, resultID)
	if err != nil {
		return "", fmt.Errorf("contribute: reading result: %w", err)
	}
	if res.Kind != kindResultSubmit {
		return "", fmt.Errorf("contribute: %s is %s, not a result", resultID, res.Kind)
	}
	if payloadString(res, "adapter") != policy.AdapterNone {
		return "", ErrNotDeterministic
	}
	key := n.authorKey()
	if key != "" && key == res.AuthorKey {
		return "", ErrSelfVerification
	}
	if key != "" {
		done, err := n.hasReportFrom(ctx, res, key)
		if err != nil {
			return "", err
		}
		if done {
			return "", ErrAlreadyVerified
		}
	}
	origHash, ok := protocol.ArtifactAddress(payloadString(res, "artifact_manifest"))
	if !ok {
		return "", fmt.Errorf("contribute: result %s has no artifact reference", resultID)
	}
	original, err := n.Index.ArtifactBytes(ctx, origHash)
	if err != nil {
		return "", fmt.Errorf("contribute: result artifact not held locally: %w", err)
	}
	create, err := n.findTaskCreate(ctx, res.CampaignID, res.TaskID)
	if err != nil {
		return "", err
	}
	spec, err := policy.ValidateTask(create.Payload)
	if err != nil {
		return "", err
	}
	dataset, err := n.Index.ArtifactBytes(ctx, spec.ArtifactHashes[0])
	if err != nil {
		return "", fmt.Errorf("contribute: input artifact not held locally: %w", err)
	}

	// The verifier spends nothing: a deterministic adapter runs with a zero budget.
	// The re-run declares the timeout the submitted run declared, because the
	// result bytes record it; a different declared value would never reproduce.
	config := map[string]any{"adapter": policy.AdapterNone, "budget_micros": 0, "spent_micros": 0}
	if t, ok := declaredTimeout(original); ok {
		config["timeout_s"] = t
	}
	job := workerJob{
		dataset: dataset,
		config:  config,
		timeout: time.Duration(spec.MaxRuntimeSeconds) * time.Second,
	}
	rerun, raw, err := runWorker(ctx, n.Worker, job)
	if err != nil {
		return "", fmt.Errorf("contribute: re-run failed, no verdict written: %w", err)
	}
	if err := checkResult(rerun, spec.ExecutorSHA256, sha256Hex(dataset)); err != nil {
		return "", err
	}

	verdict, reason := "disputed", "re-run artifact differs from the submitted artifact"
	if sha256Hex(raw) == origHash && sha256Hex(original) == origHash {
		verdict, reason = "reproduced", "re-run artifact matches the submitted artifact byte for byte"
	}
	if _, err := n.emit(ctx, kindVerifyReport, res.CampaignID, res.TaskID, []string{res.EventID}, map[string]any{
		"verdict":                     verdict,
		"verifier_policy":             VerifierPolicy,
		"verification_policy_version": VerifierPolicy,
		"reason":                      reason,
		"artifact_manifest":           protocol.Ref(origHash),
		"input_sha256":                protocol.Ref(sha256Hex(dataset)),
		"evaluator_sha256":            protocol.Ref(spec.ExecutorSHA256),
		"operator_id":                 n.OperatorID,
		"independence_evidence":       independenceEvidence(n.OperatorID),
		"conflict_of_interest":        state.NoConflictOfInterest,
	}); err != nil {
		return "", err
	}
	return verdict, nil
}

// declaredTimeout reads the timeout_s a worker result recorded. Results written
// before the contract fields existed declare none, and the second return is false.
func declaredTimeout(artifact []byte) (float64, bool) {
	var doc struct {
		TimeoutS *float64 `json:"timeout_s"`
	}
	if err := json.Unmarshal(artifact, &doc); err != nil || doc.TimeoutS == nil {
		return 0, false
	}
	return *doc.TimeoutS, true
}

// authorKey is the hex author key this node signs with, or "" when the signer
// does not expose one (the self-verification check then cannot run early; the
// derived view still excludes a self-verification).
func (n *Node) authorKey() string {
	if id, ok := n.Signer.(*p2p.Identity); ok {
		return id.AuthorKey
	}
	return ""
}

// hasReportFrom reports whether key already published a verify.report that names
// the result as its parent.
func (n *Node) hasReportFrom(ctx context.Context, res *protocol.Event, key string) (bool, error) {
	events, err := n.Index.EventsByCampaign(ctx, res.CampaignID)
	if err != nil {
		return false, fmt.Errorf("contribute: reading verify reports: %w", err)
	}
	for _, e := range events {
		if e.Kind != kindVerifyReport || e.AuthorKey != key {
			continue
		}
		for _, p := range e.Parents {
			if p == res.EventID {
				return true, nil
			}
		}
	}
	return false, nil
}

// independenceEvidence labels the basis of an operator_id. With no operator_id
// there is no evidence, so the report stays independence_unconfirmed.
func independenceEvidence(operatorID string) string {
	if operatorID == "" {
		return ""
	}
	return evidenceSelfDeclared
}
