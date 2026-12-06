// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
	"github.com/project-abundance/abundance/internal/state"
	"github.com/project-abundance/abundance/protocol"
)

// trustedFromIndex simulates a node whose trust list holds every verifier that
// published a report, labelled with the operator it declared. Tests of the
// trust list itself build explicit lists instead.
func trustedFromIndex(t *testing.T, n *Node, campaignID string) map[string]string {
	t.Helper()
	events, err := n.Index.EventsByCampaign(context.Background(), campaignID)
	if err != nil {
		t.Fatalf("EventsByCampaign: %v", err)
	}
	trust := map[string]string{}
	for _, e := range events {
		if e.Kind == protocol.KindVerifyReport {
			op, _ := e.Payload["operator_id"].(string)
			trust[e.AuthorKey] = op
		}
	}
	return trust
}

// attackerFixture publishes the fixture campaign on author and returns a worker
// that holds it, plus an attacker node whose events the worker also receives.
func attackerFixture(t *testing.T) (worker, attacker *Node, cid, tid, creatorKey string) {
	t.Helper()
	author := newTestNode(t)
	worker = newTestNode(t)
	attacker = newTestNode(t)
	cid, tid = publishFixture(t, author, policy.AdapterNone, 0)
	syncFrom(t, worker, author)
	return worker, attacker, cid, tid, author.authorKey()
}

func optInBound(n *Node, cid, creator string) {
	optIn(n, cid)
	n.Consent = n.Consent.WithCreator(cid, creator)
}

func TestForeignCampaignCreateDoesNotHaltContribution(t *testing.T) {
	worker, attacker, cid, tid, creator := attackerFixture(t)
	ctx := context.Background()
	if _, err := attacker.emit(ctx, kindCampaignCreate, cid, "", nil, map[string]any{"title": "fake"}); err != nil {
		t.Fatalf("attacker campaign.create: %v", err)
	}
	syncFrom(t, worker, attacker)
	optInBound(worker, cid, creator)

	sum, err := worker.Contribute(ctx)
	if err != nil {
		t.Fatalf("Contribute halted: %v", err)
	}
	if sum.Succeeded != 1 {
		t.Fatalf("summary = %+v, want the creator's task to run", sum)
	}
	if got := stateOf(t, worker, cid, tid); got != state.StateSubmitted {
		t.Fatalf("task state = %s, want SUBMITTED", got)
	}
}

func TestForeignTaskCreateIsNeverRun(t *testing.T) {
	worker, attacker, cid, tid, creator := attackerFixture(t)
	ctx := context.Background()
	real, err := worker.findTaskCreate(ctx, cid, tid, creator)
	if err != nil {
		t.Fatalf("findTaskCreate: %v", err)
	}
	shadow := map[string]any{}
	for k, v := range real.Payload {
		shadow[k] = v
	}
	shadow["max_api_cost_micros"] = 1
	fake, err := attacker.emit(ctx, kindTaskCreate, cid, tid, real.Parents, shadow)
	if err != nil {
		t.Fatalf("attacker task.create: %v", err)
	}
	syncFrom(t, worker, attacker)

	got, err := worker.findTaskCreate(ctx, cid, tid, creator)
	if err != nil || got.EventID != real.EventID || got.EventID == fake.EventID {
		t.Fatalf("findTaskCreate = %v, %v; want the creator's event %s", got, err, real.EventID)
	}
	if _, err := worker.findTaskCreate(ctx, cid, tid, attacker.authorKey()); err != nil {
		t.Fatalf("sanity: attacker's own event should be findable by its own key: %v", err)
	}
	optInBound(worker, cid, creator)
	if sum, err := worker.Contribute(ctx); err != nil || sum.Succeeded != 1 {
		t.Fatalf("Contribute = %+v, %v", sum, err)
	}
}

func TestFarFutureClaimDoesNotFreezeContribution(t *testing.T) {
	worker, attacker, cid, tid, creator := attackerFixture(t)
	ctx := context.Background()
	real, err := worker.findTaskCreate(ctx, cid, tid, creator)
	if err != nil {
		t.Fatalf("findTaskCreate: %v", err)
	}
	if _, err := attacker.emit(ctx, kindTaskClaim, cid, tid, []string{real.EventID}, map[string]any{"expires_at": "2999-01-01T00:00:00.000Z"}); err != nil {
		t.Fatalf("attacker claim: %v", err)
	}
	syncFrom(t, worker, attacker)
	optInBound(worker, cid, creator)
	// The fixture task allows 60 s; ten minutes later the claim holds nothing.
	worker.Now = func() time.Time { return time.Date(2026, 12, 5, 12, 10, 0, 0, time.UTC) }
	sum, err := worker.Contribute(ctx)
	if err != nil || sum.Succeeded != 1 {
		t.Fatalf("Contribute = %+v, %v; want the task to run despite the far-future claim", sum, err)
	}
}

func TestLegacyApprovalBindsOnlyAnUnambiguousCreator(t *testing.T) {
	worker, attacker, cid, tid, creator := attackerFixture(t)
	ctx := context.Background()
	if _, err := attacker.emit(ctx, kindCampaignCreate, cid, "", nil, map[string]any{"title": "fake"}); err != nil {
		t.Fatalf("attacker campaign.create: %v", err)
	}
	syncFrom(t, worker, attacker)
	optIn(worker, cid) // id-only approval, two creators in the index
	sum, err := worker.Contribute(ctx)
	if err != nil {
		t.Fatalf("Contribute: %v", err)
	}
	if sum.Attempted != 0 || len(sum.Skipped) != 1 || !strings.Contains(sum.Skipped[0], "--approve-creator") {
		t.Fatalf("summary = %+v, want a refusal that names --approve-creator", sum)
	}
	if _, bound := worker.Consent.ApprovedCreator(cid); bound {
		t.Fatalf("an ambiguous legacy approval was bound")
	}

	// With one creator the id binds to it and the binding is persisted.
	clean, _, cid2, _, creator2 := attackerFixture(t)
	optIn(clean, cid2)
	if _, err := clean.Contribute(ctx); err != nil {
		t.Fatalf("Contribute: %v", err)
	}
	if got, ok := clean.Consent.ApprovedCreator(cid2); !ok || got != creator2 {
		t.Fatalf("bound creator = %q %v, want %q", got, ok, creator2)
	}
	saved, err := policy.Load(clean.DataDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, _ := saved.ApprovedCreator(cid2); got != creator2 {
		t.Fatalf("persisted creator = %q, want %q", got, creator2)
	}
	_, _ = tid, creator
}
