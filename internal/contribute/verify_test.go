// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"errors"
	"testing"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/state"
	"github.com/project-abundance/abundance/protocol"
)

// executedResult publishes the fixture campaign on author, lets worker run it
// and returns the worker with the campaign id, task id and result event.
func executedResult(t *testing.T) (*Node, string, string, *protocol.Event) {
	t.Helper()
	ctx := context.Background()
	author := newTestNode(t)
	worker := newTestNode(t)
	cid, tid := publishFixture(t, author, policy.AdapterNone, 0)
	syncFrom(t, worker, author)
	optIn(worker, cid)
	if _, err := worker.Contribute(ctx); err != nil {
		t.Fatalf("Contribute: %v", err)
	}
	return worker, cid, tid, resultPayloadOf(t, worker, cid, tid)
}

// resultVerificationOf reads the result-level verification state a node derives.
func resultVerificationOf(t *testing.T, n *Node, campaignID, taskID string) state.VerificationState {
	t.Helper()
	view, err := state.FromIndex(context.Background(), n.Index, campaignID, state.Options{
		ApproveCampaign:  func(string) bool { return true },
		TrustedVerifiers: trustedFromIndex(t, n, campaignID),
	})
	if err != nil {
		t.Fatalf("FromIndex: %v", err)
	}
	for _, tk := range view.Tasks {
		if tk.TaskID != taskID {
			continue
		}
		if len(tk.Results) != 1 {
			t.Fatalf("results = %d, want 1", len(tk.Results))
		}
		return tk.Results[0].Verification
	}
	t.Fatalf("view has no task %s", taskID)
	return ""
}

// TestVerifyRefusesTheExecutorsOwnResult: the node that ran a result cannot be
// the one that reproduces it, and nothing is written when it refuses.
func TestVerifyRefusesTheExecutorsOwnResult(t *testing.T) {
	worker, _, _, result := executedResult(t)
	verdict, err := worker.Verify(context.Background(), result.EventID)
	if !errors.Is(err, ErrSelfVerification) {
		t.Fatalf("self verify: verdict %q, err %v, want ErrSelfVerification", verdict, err)
	}
	events, err := worker.Index.EventsByCampaign(context.Background(), result.CampaignID)
	if err != nil {
		t.Fatalf("EventsByCampaign: %v", err)
	}
	for _, e := range events {
		if e.Kind == protocol.KindVerifyReport {
			t.Fatalf("a refused self verification still wrote a verify.report")
		}
	}
}

// TestVerifyOncePerKey: a second verify.report from the same key adds no
// independence and is refused before the re-run.
func TestVerifyOncePerKey(t *testing.T) {
	worker, cid, _, result := executedResult(t)
	ctx := context.Background()

	verifier := newTestNode(t)
	verifier.OperatorID = "operator-b"
	syncFrom(t, verifier, worker)
	optIn(verifier, cid)
	if _, err := verifier.Verify(ctx, result.EventID); err != nil {
		t.Fatalf("first Verify: %v", err)
	}
	if _, err := verifier.Verify(ctx, result.EventID); !errors.Is(err, ErrAlreadyVerified) {
		t.Fatalf("second Verify by the same key: err %v, want ErrAlreadyVerified", err)
	}
}

// TestVerifierWithoutOperatorLabelIsUnconfirmed: a verdict whose operator is not
// declared is kept, but it is independence_unconfirmed and never reproduces.
func TestVerifierWithoutOperatorLabelIsUnconfirmed(t *testing.T) {
	worker, cid, tid, result := executedResult(t)
	ctx := context.Background()

	verifier := newTestNode(t)
	syncFrom(t, verifier, worker)
	optIn(verifier, cid)
	verdict, err := verifier.Verify(ctx, result.EventID)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if verdict != "reproduced" {
		t.Fatalf("verdict = %q, want reproduced (the re-run itself matched)", verdict)
	}
	syncFrom(t, worker, verifier)
	if got := resultVerificationOf(t, worker, cid, tid); got != state.VerificationIndependenceUnconfirmed {
		t.Fatalf("result verification = %s, want independence_unconfirmed", got)
	}
	if got := stateOf(t, worker, cid, tid); got != state.StateSubmitted {
		t.Fatalf("task state = %s, want SUBMITTED", got)
	}
}
