// SPDX-License-Identifier: Apache-2.0

package state

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"math/rand"
	"path/filepath"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

// author is one deterministic signer. Several distinct authors are needed
// because §7 treats distinct keys as the (insufficient but necessary) basis of
// independent reproduction.
type author struct {
	name string
	priv ed25519.PrivateKey
	key  string
}

func newAuthor(seed byte, name string) author {
	_, priv, hexKey := testkeys.Deterministic(seed)
	return author{name: name, priv: priv, key: hexKey}
}

var (
	alice = newAuthor(0x21, "alice")
	bob   = newAuthor(0x22, "bob")
	carol = newAuthor(0x23, "carol")
	dave  = newAuthor(0x24, "dave")
	erin  = newAuthor(0x41, "erin")
)

func refOf(label string) string {
	return protocol.Ref(store.Hash([]byte(label)))
}

func stamp(unix int64) string {
	return protocol.Timestamp(time.Unix(unix, 0).UTC())
}

func (a author) event(t *testing.T, kind, campaignID, taskID string, parents []string, unix int64, payload map[string]any) *protocol.Event {
	t.Helper()
	e, err := protocol.Sign(&protocol.Event{
		Kind:       kind,
		NetworkID:  protocol.DefaultNetworkID,
		AuthorKey:  a.key,
		CampaignID: campaignID,
		TaskID:     taskID,
		Parents:    parents,
		CreatedAt:  stamp(unix),
		Payload:    payload,
	}, a.priv)
	if err != nil {
		t.Fatalf("%s: sign %s: %v", a.name, kind, err)
	}
	return e
}

// resign re-hashes and re-signs a mutated event, so a test can change a signed
// member (network_id, campaign_id, a payload value) and still hand Derive an
// event that protocol.Verify accepts. Only the rule under test can then reject
// it.
func (a author) resign(t *testing.T, e *protocol.Event) *protocol.Event {
	t.Helper()
	id, err := protocol.EventID(e)
	if err != nil {
		t.Fatalf("%s: EventID: %v", a.name, err)
	}
	e.EventID = id
	e.Signature = hex.EncodeToString(ed25519.Sign(a.priv, protocol.SignatureInput(id)))
	return e
}

// flow is a campaign whose events cover the §6.3 branches: a reproduced task, a
// failed task, a disputed task, a retracted task, a contended task with two
// concurrent claims, and a task nobody has claimed.
type flow struct {
	campaignID string
	tasks      map[string]string // logical name -> task id
	events     []*protocol.Event
}

func newFlow(t *testing.T) flow {
	t.Helper()

	campaignID := refOf("campaign-state")
	taskRepro := refOf("task-reproduced")
	taskFail := refOf("task-failed")
	taskDispute := refOf("task-disputed")
	taskRetract := refOf("task-retracted")
	taskContend := refOf("task-contended")
	taskWaiting := refOf("task-waiting")

	var events []*protocol.Event

	manifest := alice.event(t, protocol.KindCampaignCreate, campaignID, "", nil, 1700000000, map[string]any{
		"title":          "state machine fixture campaign",
		"schema_version": 1,
	})
	events = append(events, manifest)

	create := func(a author, taskID string, unix int64) *protocol.Event {
		e := a.event(t, protocol.KindTaskCreate, campaignID, taskID, []string{manifest.EventID}, unix, createPayload("run the fixed benchmark"))
		events = append(events, e)
		return e
	}

	// A claimed task whose single result two independent verifiers reproduce. The
	// claim carries an expiry (§6.3 makes expiry part of a claim).
	reproTask := create(alice, taskRepro, 1700000001)
	reproClaim := bob.event(t, protocol.KindTaskClaim, campaignID, taskRepro, []string{reproTask.EventID}, 1700000002, map[string]any{
		"worker_key": bob.key,
		"expires_at": stamp(1700000600),
	})
	reproSubmit := bob.event(t, protocol.KindResultSubmitted, campaignID, taskRepro, []string{reproClaim.EventID}, 1700000003, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": store.Hash([]byte("reproduction output")),
		"runtime_seconds": 41,
	})
	reproPayload := evidencePayload("reproduced", store.Hash([]byte("reproduction output")), "op-carol")
	reproPayload["min_independent_reproductions"] = 2
	reproReport := carol.event(t, protocol.KindVerifyReport, campaignID, taskRepro, []string{reproSubmit.EventID}, 1700000004, reproPayload)
	reproReport2 := dave.event(t, protocol.KindVerifyReport, campaignID, taskRepro, []string{reproSubmit.EventID}, 1700000005,
		evidencePayload("independently_reproduced", store.Hash([]byte("reproduction output")), "op-dave"))
	events = append(events, reproClaim, reproSubmit, reproReport, reproReport2)

	// A task whose only result reports a failure.
	failTask := create(alice, taskFail, 1700000006)
	failClaim := bob.event(t, protocol.KindTaskClaim, campaignID, taskFail, []string{failTask.EventID}, 1700000007, map[string]any{"worker_key": bob.key})
	failSubmit := bob.event(t, protocol.KindResultSubmitted, campaignID, taskFail, []string{failClaim.EventID}, 1700000008, map[string]any{
		"status": "failed",
		"detail": "metric mismatch",
	})
	events = append(events, failClaim, failSubmit)

	// A task whose submitted result is disputed by a verifier.
	disputeTask := create(alice, taskDispute, 1700000009)
	disputeClaim := bob.event(t, protocol.KindTaskClaim, campaignID, taskDispute, []string{disputeTask.EventID}, 1700000010, map[string]any{"worker_key": bob.key})
	disputeSubmit := bob.event(t, protocol.KindResultSubmitted, campaignID, taskDispute, []string{disputeClaim.EventID}, 1700000011, map[string]any{"status": "succeeded"})
	disputeReport := carol.event(t, protocol.KindVerifyReport, campaignID, taskDispute, []string{disputeSubmit.EventID}, 1700000012, map[string]any{
		"verdict": "disputed",
		"detail":  "the reported metric is not reproducible from the artifact",
	})
	events = append(events, disputeClaim, disputeSubmit, disputeReport)

	// A retracted task: the retraction outranks its reproduction evidence.
	retractTask := create(alice, taskRetract, 1700000013)
	retractClaim := bob.event(t, protocol.KindTaskClaim, campaignID, taskRetract, []string{retractTask.EventID}, 1700000014, map[string]any{"worker_key": bob.key})
	retractSubmit := bob.event(t, protocol.KindResultSubmitted, campaignID, taskRetract, []string{retractClaim.EventID}, 1700000015, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": store.Hash([]byte("output to block")),
	})
	retractReport := carol.event(t, protocol.KindVerifyReport, campaignID, taskRetract, []string{retractSubmit.EventID}, 1700000016, map[string]any{"verdict": "reproduced"})
	retract := alice.event(t, protocol.KindArtifactRetracted, campaignID, taskRetract, []string{retractSubmit.EventID}, 1700000017, map[string]any{
		"reason":          "artifact contained a non-sensitive error",
		"artifact_sha256": store.Hash([]byte("output to block")),
	})
	events = append(events, retractClaim, retractSubmit, retractReport, retract)

	// A contended task: two workers claim it while partitioned and both submit.
	// §6.3 requires both claims and both results to survive.
	contendTask := create(alice, taskContend, 1700000018)
	claimB := bob.event(t, protocol.KindTaskClaim, campaignID, taskContend, []string{contendTask.EventID}, 1700000019, map[string]any{"worker_key": bob.key})
	claimC := carol.event(t, protocol.KindTaskClaim, campaignID, taskContend, []string{contendTask.EventID}, 1700000020, map[string]any{"worker_key": carol.key})
	submitB := bob.event(t, protocol.KindResultSubmitted, campaignID, taskContend, []string{claimB.EventID}, 1700000021, map[string]any{"status": "succeeded"})
	submitC := carol.event(t, protocol.KindResultSubmitted, campaignID, taskContend, []string{claimC.EventID}, 1700000022, map[string]any{"status": "succeeded"})
	events = append(events, claimB, claimC, submitB, submitC)

	// A task that is created but not claimed yet.
	create(alice, taskWaiting, 1700000023)

	return flow{
		campaignID: campaignID,
		tasks: map[string]string{
			"reproduced": taskRepro,
			"failed":     taskFail,
			"disputed":   taskDispute,
			"retracted":  taskRetract,
			"contended":  taskContend,
			"waiting":    taskWaiting,
		},
		events: events,
	}
}

func approved(campaignID string) func(string) bool {
	return func(id string) bool { return id == campaignID }
}

func withExtra(f flow, extra ...*protocol.Event) []*protocol.Event {
	out := append([]*protocol.Event{}, f.events...)
	return append(out, extra...)
}

func task(t *testing.T, v *View, id string) Task {
	t.Helper()
	for _, tk := range v.Tasks {
		if tk.TaskID == id {
			return tk
		}
	}
	t.Fatalf("view has no task %s", id)
	return Task{}
}

// TestDeriveFollowsTheDocumentedChain feeds the §6.3 chain one event at a time
// and asserts the state the view reports after each step, in both the
// policy-approved and the policy-unapproved case. A single independent report
// only scores the result; the default policy needs two operators to reproduce it.
func TestDeriveFollowsTheDocumentedChain(t *testing.T) {
	campaignID := refOf("campaign-chain")
	chainOutput := store.Hash([]byte("chain output"))

	manifest := alice.event(t, protocol.KindCampaignCreate, campaignID, "", nil, 1700001000, map[string]any{"title": "chain"})
	create := alice.event(t, protocol.KindTaskCreate, campaignID, refOf("task-chain"), []string{manifest.EventID}, 1700001001, createPayload("run"))
	claim := bob.event(t, protocol.KindTaskClaim, campaignID, refOf("task-chain"), []string{create.EventID}, 1700001002, map[string]any{"worker_key": bob.key})
	submit := bob.event(t, protocol.KindResultSubmitted, campaignID, refOf("task-chain"), []string{claim.EventID}, 1700001003, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": chainOutput,
	})
	report := carol.event(t, protocol.KindVerifyReport, campaignID, refOf("task-chain"), []string{submit.EventID}, 1700001004, evidencePayload("reproduced", chainOutput, "op-carol"))
	report2 := dave.event(t, protocol.KindVerifyReport, campaignID, refOf("task-chain"), []string{submit.EventID}, 1700001005, evidencePayload("reproduced", chainOutput, "op-dave"))
	retract := alice.event(t, protocol.KindArtifactRetracted, campaignID, refOf("task-chain"), []string{submit.EventID}, 1700001006, map[string]any{"reason": "policy_violation", "artifact_sha256": chainOutput})
	prefixes := []*protocol.Event{manifest, create, claim, submit, report, report2, retract}

	cases := []struct {
		name    string
		until   int
		approve bool
		want    TaskState
	}{
		{"a campaign manifest alone is PROPOSED", 1, false, StateProposed},
		{"a policy-approved campaign manifest is POLICY_APPROVED", 1, true, StatePolicyApproved},
		{"task.create without a policy decision is PROPOSED", 2, false, StateProposed},
		{"task.create on a policy-approved campaign is AVAILABLE", 2, true, StateAvailable},
		{"a claim on an approved campaign is CLAIMED", 3, true, StateClaimed},
		{"a claim on an unapproved campaign is still CLAIMED", 3, false, StateClaimed},
		{"a submitted result is SUBMITTED", 4, true, StateSubmitted},
		{"a submitted result is SUBMITTED without a policy decision", 4, false, StateSubmitted},
		{"one independent report only scores the result, so SUBMITTED", 5, true, StateSubmitted},
		{"two independent operators reproduce the result", 6, true, StateReproduced},
		{"a retraction outranks the reproduction evidence", 7, true, StateRetracted},
		{"a retraction outranks everything without a policy decision too", 7, false, StateRetracted},
	}

	for _, tc := range cases {
		events := append([]*protocol.Event{}, prefixes[:tc.until]...)
		var approve func(string) bool
		if tc.approve {
			approve = approved(campaignID)
		}
		v, err := Derive(campaignID, events, Options{TrustedVerifiers: trustReporters(events), ApproveCampaign: approve})
		if err != nil {
			t.Fatalf("%s: Derive: %v", tc.name, err)
		}
		if tc.until == 1 {
			if v.Campaign.State != tc.want || v.Campaign.Approved != tc.approve {
				t.Errorf("%s: campaign state = %s approved=%v, want %s approved=%v",
					tc.name, v.Campaign.State, v.Campaign.Approved, tc.want, tc.approve)
			}
			continue
		}
		got := v.StateOf(refOf("task-chain"))
		if got != tc.want {
			t.Errorf("%s: task state = %s, want %s", tc.name, got, tc.want)
		}
		if !got.Valid() {
			t.Errorf("%s: state %q is not in the §6.3 vocabulary", tc.name, got)
		}
	}
}

// TestDeriveReportsTheDocumentedStates covers the whole fixture at once: the
// alternative terminal states §6.3 lists, and the counters that make duplicate
// work and independent reproduction visible instead of hidden.
func TestDeriveReportsTheDocumentedStates(t *testing.T) {
	f := newFlow(t)
	v, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}

	want := map[string]TaskState{
		"reproduced": StateReproduced,
		"failed":     StateFailed,
		"disputed":   StateDisputed,
		"retracted":  StateRetracted,
		"contended":  StateSubmitted,
		"waiting":    StateAvailable,
	}
	for name, state := range want {
		if got := v.StateOf(f.tasks[name]); got != state {
			t.Errorf("task %s state = %s, want %s", name, got, state)
		}
	}
	if v.Campaign.State != StatePolicyApproved || !v.Campaign.Approved {
		t.Errorf("campaign state = %s approved=%v, want POLICY_APPROVED approved=true", v.Campaign.State, v.Campaign.Approved)
	}

	repro := task(t, v, f.tasks["reproduced"])
	if repro.IndependentReproductions != 2 {
		t.Errorf("independent reproductions = %d, want 2 distinct verifying authors", repro.IndependentReproductions)
	}
	if repro.ReproductionThreshold != 2 || !repro.ReproductionGoalMet {
		t.Errorf("reproduction goal = met:%v threshold:%d, want the authored threshold 2 reached", repro.ReproductionGoalMet, repro.ReproductionThreshold)
	}
	if repro.DuplicateExecution {
		t.Errorf("one claim and one result must not be reported as duplicate execution")
	}
	if len(repro.Results) != 1 || repro.Results[0].Status != StatusSucceeded {
		t.Errorf("result set = %+v, want one succeeded result", repro.Results)
	}
	if len(repro.Results[0].ArtifactHashes) != 1 {
		t.Errorf("artifact references = %v, want the submitted artifact", repro.Results[0].ArtifactHashes)
	}
	if repro.CreatedAt != stamp(1700000001) {
		t.Errorf("task created_at = %q, want the task.create timestamp", repro.CreatedAt)
	}
	if repro.Claims[0].EventID != reproClaimID(f) {
		t.Errorf("claim list is not the authored claim: %+v", repro.Claims)
	}

	failed := task(t, v, f.tasks["failed"])
	if len(failed.Results) != 1 || failed.Results[0].Status != StatusFailed {
		t.Errorf("failed task results = %+v, want one failed result", failed.Results)
	}
	if failed.IndependentReproductions != 0 || failed.ReproductionGoalMet {
		t.Errorf("failed task reproduction = %d goal_met=%v, want 0 reproducing authors", failed.IndependentReproductions, failed.ReproductionGoalMet)
	}

	disputed := task(t, v, f.tasks["disputed"])
	if len(disputed.Reports) != 1 || disputed.Reports[0].Verdict != VerdictDisputed {
		t.Errorf("disputed task reports = %+v, want one disputed report", disputed.Reports)
	}

	retracted := task(t, v, f.tasks["retracted"])
	if len(retracted.Retracted) != 1 || retracted.Retracted[0].Reason == "" {
		t.Errorf("retraction record = %+v, want the retraction with its reason", retracted.Retracted)
	}
	if len(retracted.Retracted[0].ArtifactHashes) != 1 {
		t.Errorf("retracted artifacts = %v, want the blocked artifact", retracted.Retracted[0].ArtifactHashes)
	}

	if v.Stats.Tasks != 6 || v.Stats.Claims != 6 || v.Stats.Results != 6 || v.Stats.Reports != 4 || v.Stats.Retracted != 1 {
		t.Errorf("stats = %+v, want 6 tasks, 6 claims, 6 results, 4 reports, 1 retraction", v.Stats)
	}
	if v.Stats.Duplicated != 1 {
		t.Errorf("duplicate execution count = %d, want exactly the contended task", v.Stats.Duplicated)
	}
	if len(v.Stats.MissingTaskCreate) != 0 {
		t.Errorf("missing task.create list = %v, want empty", v.Stats.MissingTaskCreate)
	}
	if v.Stats.ByState[string(StateRetracted)] != 1 || v.Stats.ByState[string(StateReproduced)] != 1 {
		t.Errorf("by_state = %v, want one RETRACTED and one REPRODUCED", v.Stats.ByState)
	}
	for _, tk := range v.Tasks {
		if !tk.State.Valid() {
			t.Errorf("task %s has state %q outside the §6.3 vocabulary", tk.TaskID, tk.State)
		}
	}
	for i := 1; i < len(v.Tasks); i++ {
		if v.Tasks[i-1].TaskID > v.Tasks[i].TaskID {
			t.Fatalf("tasks are not sorted by task id")
		}
	}
}

// reproClaimID finds the claim event of the reproduced task in the fixture.
func reproClaimID(f flow) string {
	for _, e := range f.events {
		if e.Kind == protocol.KindTaskClaim && e.TaskID == f.tasks["reproduced"] {
			return e.EventID
		}
	}
	return ""
}

// TestConcurrentClaimsAndDuplicateResultsAreKept is §6.3's duplicate-handling
// rule: a claim is a collision-avoidance hint, not an exclusive lock, so a
// partition or a race may run a task twice and both runs must stay visible.
func TestConcurrentClaimsAndDuplicateResultsAreKept(t *testing.T) {
	f := newFlow(t)
	v, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	contended := task(t, v, f.tasks["contended"])

	if contended.ClaimAuthors != 2 {
		t.Errorf("claim authors = %d, want 2 distinct keys", contended.ClaimAuthors)
	}
	if !contended.DuplicateExecution {
		t.Errorf("duplicate execution = false, want true for two claims and two results")
	}
	if len(contended.Claims) != 2 || len(contended.Results) != 2 {
		t.Fatalf("claims=%d results=%d, want both concurrent claims and both results retained",
			len(contended.Claims), len(contended.Results))
	}
	seen := map[string]bool{}
	for _, c := range contended.Claims {
		seen[c.AuthorKey] = true
	}
	if len(seen) != 2 {
		t.Errorf("retained claims come from %d authors, want two different keys", len(seen))
	}
	// No "winner" is chosen: each retained result keeps the claim it followed, so
	// the duplicate run is usable as independent reproduction evidence later.
	for _, r := range contended.Results {
		if r.ClaimEventID == "" {
			t.Errorf("result %s lost the claim it followed", r.EventID)
		}
	}
	if contended.State != StateSubmitted {
		t.Errorf("contended task state = %s, want SUBMITTED: duplicate work does not resolve a task", contended.State)
	}

	// A third claim from an author that already claimed is still retained, but it
	// adds no independence: distinct authors stay 2.
	again := bob.event(t, protocol.KindTaskClaim, f.campaignID, f.tasks["contended"], []string{reproClaimID(f)}, 1700000099, map[string]any{"worker_key": bob.key})
	v2, err := Derive(f.campaignID, withExtra(f, again), Options{TrustedVerifiers: trustReporters(withExtra(f, again)), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive with a repeated claim: %v", err)
	}
	tk := task(t, v2, f.tasks["contended"])
	if tk.ClaimAuthors != 2 {
		t.Errorf("claim authors = %d, want 2 distinct keys (bob, carol)", tk.ClaimAuthors)
	}
	if len(tk.Claims) != 3 {
		t.Errorf("claims = %d, want all three retained", len(tk.Claims))
	}
	if !tk.DuplicateExecution {
		t.Errorf("duplicate execution = false, want true")
	}
}

// TestDerivedViewIsIndependentOfEventArrivalOrder is the determinism requirement:
// the same event set in any arrival order yields a byte-identical view.
func TestDerivedViewIsIndependentOfEventArrivalOrder(t *testing.T) {
	f := newFlow(t)
	policy := approved(f.campaignID)

	reference, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: policy})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	want, err := reference.Canonical()
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}

	rng := rand.New(rand.NewSource(20251205))
	for trial := 0; trial < 200; trial++ {
		shuffled := append([]*protocol.Event{}, f.events...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		v, err := Derive(f.campaignID, shuffled, Options{TrustedVerifiers: trustReporters(shuffled), ApproveCampaign: policy})
		if err != nil {
			t.Fatalf("trial %d: Derive: %v", trial, err)
		}
		got, err := v.Canonical()
		if err != nil {
			t.Fatalf("trial %d: Canonical: %v", trial, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("trial %d: derived view differs from the reference view\nfirst difference at byte %d\nreference: %s\nshuffled:  %s",
				trial, firstDiff(got, want), truncate(want), truncate(got))
		}
	}

	// Reversed arrival order, spelled out: a naive "fold in arrival order"
	// implementation would let a retraction seen first, or a dispute seen last,
	// change which state a task reports.
	reversed := make([]*protocol.Event, len(f.events))
	for i := range f.events {
		reversed[i] = f.events[len(f.events)-1-i]
	}
	v, err := Derive(f.campaignID, reversed, Options{TrustedVerifiers: trustReporters(reversed), ApproveCampaign: policy})
	if err != nil {
		t.Fatalf("reversed Derive: %v", err)
	}
	got, err := v.Canonical()
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("reversed arrival order produced a different view")
	}

	// Duplicate deliveries of the same event, which is what repeated gossip
	// produces, must not change the view either.
	dup := withExtra(f, f.events[len(f.events)/2], f.events[0], f.events[len(f.events)/2])
	vDup, err := Derive(f.campaignID, dup, Options{TrustedVerifiers: trustReporters(dup), ApproveCampaign: policy})
	if err != nil {
		t.Fatalf("Derive with duplicate deliveries: %v", err)
	}
	gotDup, err := vDup.Canonical()
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}
	if !bytes.Equal(gotDup, want) {
		t.Errorf("duplicate deliveries changed the derived view")
	}
}

func firstDiff(a, b []byte) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) < len(b) {
		return len(a)
	}
	return len(b)
}

func truncate(b []byte) string {
	if len(b) > 400 {
		return string(b[:400]) + "..."
	}
	return string(b)
}

// TestClaimExpiryIsAHintNotALock covers §6.3's "a CLAIM is a collision-avoidance
// hint with an expiry, not an exclusive lock": once every claim on an
// unsubmitted task has expired, the task is back in the pool.
func TestClaimExpiryIsAHintNotALock(t *testing.T) {
	f := newFlow(t)
	repro := f.tasks["reproduced"]

	// The fixture's claim on the reproduced task expires at 1700000600.
	before, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events),
		ApproveCampaign: approved(f.campaignID),
		Now:             time.Unix(1700000500, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	reproTask := task(t, before, repro)
	if reproTask.Claims[0].ExpiresAt != stamp(1700000600) {
		t.Errorf("claim expires_at = %q, want the authored expiry", reproTask.Claims[0].ExpiresAt)
	}
	if reproTask.Claims[0].Expired {
		t.Errorf("claim is Expired before its expiry time")
	}

	after, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events),
		ApproveCampaign: approved(f.campaignID),
		Now:             time.Unix(1700000700, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if !task(t, after, repro).Claims[0].Expired {
		t.Errorf("claim is not Expired after its expiry time")
	}
	// Expiry only releases a task nobody submitted for; evidence-backed states
	// survive it.
	if got := task(t, after, repro).State; got != StateReproduced {
		t.Errorf("reproduced task after claim expiry = %s, want REPRODUCED", got)
	}

	expired := claimExpiryFlow(t)
	for _, tc := range []struct {
		name    string
		approve bool
		want    TaskState
	}{
		{"a policy-approved task returns to AVAILABLE", true, StateAvailable},
		{"an unapproved task returns to PROPOSED", false, StateProposed},
	} {
		var policy func(string) bool
		if tc.approve {
			policy = approved(expired.campaignID)
		}
		v, err := Derive(expired.campaignID, expired.events, Options{TrustedVerifiers: trustReporters(expired.events),
			ApproveCampaign: policy,
			Now:             time.Unix(1700003000, 0).UTC(),
		})
		if err != nil {
			t.Fatalf("%s: Derive: %v", tc.name, err)
		}
		if got := v.StateOf(expired.tasks["waiting"]); got != tc.want {
			t.Errorf("%s: task state = %s, want %s", tc.name, got, tc.want)
		}
	}

	// Still unexpired, still CLAIMED.
	v, err := Derive(expired.campaignID, expired.events, Options{TrustedVerifiers: trustReporters(expired.events),
		ApproveCampaign: approved(expired.campaignID),
		Now:             time.Unix(1700001500, 0).UTC(),
	})
	if err != nil {
		t.Fatalf("Derive before expiry: %v", err)
	}
	if got := v.StateOf(expired.tasks["waiting"]); got != StateClaimed {
		t.Errorf("task state before claim expiry = %s, want CLAIMED", got)
	}

	// With no Now the view is a pure function of the event set: an authored
	// expires_at never silently drops a task out of CLAIMED.
	v, err = Derive(expired.campaignID, expired.events, Options{TrustedVerifiers: trustReporters(expired.events), ApproveCampaign: approved(expired.campaignID)})
	if err != nil {
		t.Fatalf("Derive without Now: %v", err)
	}
	if got := v.StateOf(expired.tasks["waiting"]); got != StateClaimed {
		t.Errorf("task state with no Now = %s, want CLAIMED", got)
	}

	// An expires_at that is not a §5.2 timestamp is ignored, not guessed.
	if got := v.StateOf(expired.tasks["malformed-expiry"]); got != StateClaimed {
		t.Errorf("task with a malformed expires_at = %s, want CLAIMED", got)
	}
}

// claimExpiryFlow builds a campaign with one claimed-but-unsubmitted task whose
// claim expires at 1700002000, and one whose claim carries an unparseable
// expires_at.
func claimExpiryFlow(t *testing.T) flow {
	t.Helper()
	campaignID := refOf("campaign-expiry")
	waiting := refOf("task-expiring")
	malformed := refOf("task-malformed-expiry")

	manifest := alice.event(t, protocol.KindCampaignCreate, campaignID, "", nil, 1700001000, map[string]any{"title": "expiry"})
	taskA := alice.event(t, protocol.KindTaskCreate, campaignID, waiting, []string{manifest.EventID}, 1700001001, map[string]any{"step": "a"})
	taskB := alice.event(t, protocol.KindTaskCreate, campaignID, malformed, []string{manifest.EventID}, 1700001002, map[string]any{"step": "b"})
	claimA := bob.event(t, protocol.KindTaskClaim, campaignID, waiting, []string{taskA.EventID}, 1700001100, map[string]any{
		"worker_key": bob.key,
		"expires_at": stamp(1700002000),
	})
	claimB := bob.event(t, protocol.KindTaskClaim, campaignID, malformed, []string{taskB.EventID}, 1700001101, map[string]any{
		"worker_key": bob.key,
		"expires_at": "2023-11-14T22:16:40.500Z",
	})
	return flow{
		campaignID: campaignID,
		tasks:      map[string]string{"waiting": waiting, "malformed-expiry": malformed},
		events:     []*protocol.Event{manifest, taskA, taskB, claimA, claimB},
	}
}

// TestDeriveRefusesEventsItCannotTrust checks that a state is only ever moved by
// events the protocol itself accepts, and that a view never mixes networks or
// campaigns.
func TestDeriveRefusesEventsItCannotTrust(t *testing.T) {
	f := newFlow(t)

	tampered := *f.events[1]
	tampered.Signature = flipHex(tampered.Signature)

	foreignNetwork := alice.resign(t, copyEvent(f.events[1], func(e *protocol.Event) { e.NetworkID = "abundance-shadow-v1" }))
	foreignCampaign := alice.resign(t, copyEvent(f.events[1], func(e *protocol.Event) { e.CampaignID = refOf("another-campaign") }))

	cases := []struct {
		name   string
		events []*protocol.Event
		want   error
	}{
		{"no events at all", nil, ErrNoEvents},
		{"an event whose signature does not verify", withExtra(f, &tampered), ErrInvalidEvent},
		{"an event belonging to another network", withExtra(f, foreignNetwork), ErrNetworkMismatch},
		{"an event of another campaign", withExtra(f, foreignCampaign), ErrCampaignMismatch},
		{"a campaign with no campaign.create", without(f, protocol.KindCampaignCreate), ErrNoCampaignCreate},
		{"a nil event", withExtra(f, nil), ErrInvalidEvent},
	}
	for _, tc := range cases {
		_, err := Derive(f.campaignID, tc.events, Options{TrustedVerifiers: trustReporters(tc.events), ApproveCampaign: approved(f.campaignID)})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Derive error = %v, want an error wrapping %v", tc.name, err, tc.want)
		}
	}

	// A rejected event never moves a state: the trusted subset alone still
	// reproduces every documented state.
	v, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if v.StateOf(f.tasks["retracted"]) != StateRetracted || v.StateOf(f.tasks["disputed"]) != StateDisputed {
		t.Errorf("trusted subset lost a documented state after the rejection cases")
	}
}

func copyEvent(e *protocol.Event, mutate func(*protocol.Event)) *protocol.Event {
	out := *e
	mutate(&out)
	return &out
}

func without(f flow, kind string) []*protocol.Event {
	var out []*protocol.Event
	for _, e := range f.events {
		if e.Kind != kind {
			out = append(out, e)
		}
	}
	return out
}

func flipHex(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c == '0' {
			b[i] = '1'
			return string(b)
		}
		if c == '1' {
			b[i] = '0'
			return string(b)
		}
	}
	b[len(b)-1] ^= 1
	return string(b)
}

// TestTaskWithoutTaskCreateIsReportedNotInvented covers a partitioned node: it
// may hold claims, results and reports for a task whose task.create it has not
// received yet.
func TestTaskWithoutTaskCreateIsReportedNotInvented(t *testing.T) {
	f := newFlow(t)
	v, err := Derive(f.campaignID, without(f, protocol.KindTaskCreate), Options{TrustedVerifiers: trustReporters(without(f, protocol.KindTaskCreate)), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if len(v.Stats.MissingTaskCreate) != 5 {
		t.Errorf("missing task.create list = %v, want the five tasks that still have claim/result/report evidence", v.Stats.MissingTaskCreate)
	}
	// The task whose only event was task.create disappears: a view reports the
	// evidence a node holds, and this node now holds none of it.
	if v.StateOf(f.tasks["waiting"]) != "" {
		t.Errorf("view still reports the task whose only event was task.create")
	}
	repro := task(t, v, f.tasks["reproduced"])
	if repro.HasTaskCreate {
		t.Errorf("HasTaskCreate = true without a task.create event")
	}
	if repro.CreatedAt != "" {
		t.Errorf("created_at = %q without a task.create event, want empty", repro.CreatedAt)
	}
	// Without task.create the verify.report digests cannot be checked, so the
	// reports stay visible but count for nothing: the result is evidence_incomplete.
	if repro.State != StateSubmitted || repro.Results[0].Verification != VerificationEvidenceIncomplete {
		t.Errorf("state = %s / %s, want SUBMITTED / evidence_incomplete without task.create", repro.State, repro.Results[0].Verification)
	}

	// A claim whose task.create nobody has sent still reports CLAIMED, and is
	// listed as a gap rather than invented into a campaign task graph.
	lonely := erin.event(t, protocol.KindTaskClaim, f.campaignID, refOf("task-unknown"), nil, 1700000900, map[string]any{"worker_key": erin.key})
	v2, err := Derive(f.campaignID, withExtra(f, lonely), Options{TrustedVerifiers: trustReporters(withExtra(f, lonely)), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive with an orphan claim: %v", err)
	}
	orph := task(t, v2, refOf("task-unknown"))
	if orph.State != StateClaimed || orph.HasTaskCreate {
		t.Errorf("orphan claim = %s has_task_create=%v, want CLAIMED with no task.create", orph.State, orph.HasTaskCreate)
	}
	found := false
	for _, id := range v2.Stats.MissingTaskCreate {
		if id == refOf("task-unknown") {
			found = true
		}
	}
	if !found {
		t.Errorf("missing task.create list = %v, want the orphan task id", v2.Stats.MissingTaskCreate)
	}
}

// TestDeriveFromTheEventIndex proves the view a node actually computes: events
// read back out of the SQLite index, re-verified, then derived.
func TestDeriveFromTheEventIndex(t *testing.T) {
	f := newFlow(t)
	cas, err := store.NewCAS(filepath.Join(t.TempDir(), "cas"))
	if err != nil {
		t.Fatalf("NewCAS: %v", err)
	}
	ix, err := store.OpenIndex(context.Background(), filepath.Join(t.TempDir(), "index.db"), cas)
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	defer ix.Close()

	for _, e := range f.events {
		inserted, err := ix.Ingest(context.Background(), e)
		if err != nil {
			t.Fatalf("Ingest %s: %v", e.EventID, err)
		}
		if !inserted {
			t.Fatalf("Ingest %s reported a duplicate on first insert", e.EventID)
		}
	}

	v, err := FromIndex(context.Background(), ix, f.campaignID, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("FromIndex: %v", err)
	}
	if v.StateOf(f.tasks["reproduced"]) != StateReproduced || v.StateOf(f.tasks["contended"]) != StateSubmitted {
		t.Errorf("index-derived view = %s / %s, want REPRODUCED and SUBMITTED",
			v.StateOf(f.tasks["reproduced"]), v.StateOf(f.tasks["contended"]))
	}
	if v.Stats.Tasks != 6 {
		t.Errorf("index-derived view has %d tasks, want 6", v.Stats.Tasks)
	}

	// The index view and the in-memory view of the same event set agree byte for
	// byte, which is what makes a view comparable between two peers.
	fromEvents, err := Derive(f.campaignID, f.events, Options{TrustedVerifiers: trustReporters(f.events), ApproveCampaign: approved(f.campaignID)})
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	a, err := v.Canonical()
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}
	b, err := fromEvents.Canonical()
	if err != nil {
		t.Fatalf("Canonical: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("index-derived and event-derived views differ:\n%s\n%s", truncate(a), truncate(b))
	}

	// A campaign this node holds nothing for has no view.
	if _, err := FromIndex(context.Background(), ix, refOf("campaign-nobody-has"), Options{}); !errors.Is(err, ErrNoEvents) {
		t.Errorf("FromIndex for an unknown campaign error = %v, want ErrNoEvents", err)
	}
}
