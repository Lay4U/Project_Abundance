// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/protocol"
)

// VerifierPolicy names the rule behind a verify.report: the verifier runs the
// same approved executor again on the same input and compares artifact bytes.
const VerifierPolicy = "deterministic-rerun-v1"

// ErrNotDeterministic means the result used an adapter that can give different
// answers on a second run, so a re-run cannot prove anything. Only `none` qualifies.
var ErrNotDeterministic = errors.New("contribute: only deterministic (adapter none) results can be re-run")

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
	job := workerJob{
		dataset: dataset,
		config:  map[string]any{"adapter": policy.AdapterNone, "budget_micros": 0, "spent_micros": 0},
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
		"verdict":           verdict,
		"verifier_policy":   VerifierPolicy,
		"reason":            reason,
		"artifact_manifest": protocol.Ref(origHash),
	}); err != nil {
		return "", err
	}
	return verdict, nil
}
