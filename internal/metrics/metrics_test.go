// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

var (
	testCampaign = protocol.Ref(store.Hash([]byte("metrics-campaign")))
	testTask     = protocol.Ref(store.Hash([]byte("metrics-task")))

	inputDigest     = store.Hash([]byte("metrics input"))
	evaluatorDigest = store.Hash([]byte("metrics evaluator"))
	outputDigest    = store.Hash([]byte("metrics output"))
)

// ledger ingests signed events into a fresh index. Each seed is one author key.
type ledger struct {
	t   *testing.T
	ix  *store.Index
	seq int64
	// trust plays a node that trusts every verify.report signer, labelled with the
	// operator it declared. The tests here are about the independence rules.
	trust map[string]string
}

func openLedger(t *testing.T) *ledger {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	cas, err := store.NewCAS(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	ix, err := store.OpenIndex(ctx, filepath.Join(dir, "index.db"), cas)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ix.Close() })
	return &ledger{t: t, ix: ix, trust: map[string]string{}}
}

// add signs e with the key of seed and stores it. The campaign is fixed; the
// task is testTask unless taskID is empty (campaign.create).
func (l *ledger) add(seed byte, e *protocol.Event, taskID string, parents ...string) *protocol.Event {
	l.t.Helper()
	l.seq++
	e.NetworkID = protocol.DefaultNetworkID
	e.CampaignID = testCampaign
	e.TaskID = taskID
	e.Parents = parents
	if e.Parents == nil {
		e.Parents = []string{}
	}
	e.CreatedAt = protocol.Timestamp(time.Unix(1_700_000_000+l.seq, 0).UTC())
	_, priv, _ := testkeys.Deterministic(seed)
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		l.t.Fatal(err)
	}
	if _, err := l.ix.Ingest(context.Background(), signed); err != nil {
		l.t.Fatal(err)
	}
	if signed.Kind == protocol.KindVerifyReport {
		if _, seen := l.trust[signed.AuthorKey]; !seen {
			op, _ := signed.Payload["operator_id"].(string)
			l.trust[signed.AuthorKey] = op
		}
	}
	return signed
}

// campaignWithTask adds campaign.create and a task.create with the fixture digests.
func (l *ledger) campaignWithTask() *protocol.Event {
	l.t.Helper()
	campaign := l.add(1, &protocol.Event{Kind: protocol.KindCampaignCreate, Payload: map[string]any{"title": "metrics"}}, "")
	return l.add(1, &protocol.Event{Kind: protocol.KindTaskCreate, Payload: map[string]any{
		"executor_sha256": evaluatorDigest,
		"artifact_hashes": []any{protocol.Ref(inputDigest)},
	}}, testTask, campaign.EventID)
}

func resultEvent(status string, spent, unknown int64) *protocol.Event {
	return &protocol.Event{
		Kind: protocol.KindResultSubmitted,
		Payload: map[string]any{
			"attempt_id":          "a" + status,
			"status":              status,
			"cost_spent_micros":   spent,
			"cost_unknown_micros": unknown,
			"artifact_sha256":     outputDigest,
		},
	}
}

// evidence is a complete verify.report body from one operator.
func evidence(verdict, operator string) map[string]any {
	return map[string]any{
		"verdict":                     verdict,
		"artifact_manifest":           protocol.Ref(outputDigest),
		"input_sha256":                protocol.Ref(inputDigest),
		"evaluator_sha256":            protocol.Ref(evaluatorDigest),
		"verification_policy_version": "deterministic-rerun-v1",
		"conflict_of_interest":        "none",
		"operator_id":                 operator,
		"independence_evidence":       "self_declared_operator_id",
	}
}

func TestEmptyIndexHasNullForUnmeasuredValues(t *testing.T) {
	l := openLedger(t)
	d, err := Compute(context.Background(), l.ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.AttemptsTotal != 0 || d.FailedAttempts != 0 || d.ParticipantKeys != 0 || d.VerifyReportSignatures != 0 {
		t.Fatalf("observed counts on an empty index: %+v", d)
	}
	if d.AcceptedUniqueResults == nil || *d.AcceptedUniqueResults != 0 {
		t.Fatalf("accepted_unique_results on an empty index = %v, want an observed 0", d.AcceptedUniqueResults)
	}
	nulls := []struct {
		name  string
		isNil bool
	}{
		{"verifier_operators", d.VerifierOperators == nil},
		{"reproducibility_rate", d.ReproducibilityRate == nil},
		{"median_reproduction_seconds", d.MedianReproductionSeconds == nil},
		{"known_api_cost_usd", d.KnownAPICostUSD == nil},
		{"measured_energy_wh", d.MeasuredEnergyWh == nil},
		{"energy_measurement_coverage", d.EnergyMeasurementCoverage == nil},
		{"replica_availability", d.ReplicaAvailability == nil},
		{"mandatory_founder_cost_usd", d.MandatoryFounderCostUSD == nil},
	}
	for _, c := range nulls {
		if !c.isNil {
			t.Errorf("%s should be null on an empty index", c.name)
		}
	}
}

func TestMeasuredZeroIsZeroAndRatesAreComputed(t *testing.T) {
	l := openLedger(t)
	task := l.campaignWithTask()
	l.add(2, resultEvent("failed", 0, 0), testTask, task.EventID)
	l.add(2, resultEvent("succeeded", 0, 0), testTask, task.EventID)
	l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, task.EventID)
	l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("disputed", "op-b")}, testTask, task.EventID)

	d, err := Compute(context.Background(), l.ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.AttemptsTotal != 2 || d.FailedAttempts != 1 {
		t.Fatalf("attempts %d failed %d, want 2 and 1", d.AttemptsTotal, d.FailedAttempts)
	}
	if d.KnownAPICostUSD == nil || *d.KnownAPICostUSD != 0 {
		t.Fatalf("measured zero cost must be 0.0, not null: %v", d.KnownAPICostUSD)
	}
	if d.ReproducibilityRate == nil || *d.ReproducibilityRate != 0.5 {
		t.Fatalf("reproducibility rate = %v, want 0.5", d.ReproducibilityRate)
	}
	if d.AcceptedUniqueResults == nil || *d.AcceptedUniqueResults != 0 {
		t.Fatalf("accepted = %v, want measured 0: one scored reproduction is below the threshold of two", d.AcceptedUniqueResults)
	}
	if d.DuplicateAttempts != 1 {
		t.Fatalf("duplicates = %d, want 1 (two results for one task)", d.DuplicateAttempts)
	}
	if d.MedianReproductionSeconds != nil || d.MeasuredEnergyWh != nil {
		t.Fatal("durations and energy have no measurement and must stay null")
	}
}

// TestAcceptedCountsOnlyPolicySatisfyingResults is the V07-02 metric table: a
// result is accepted only with two operators whose reproductions are evidenced
// and independent. Every other row must leave the accepted count at 0.
func TestAcceptedCountsOnlyPolicySatisfyingResults(t *testing.T) {
	cases := []struct {
		name    string
		reports func(l *ledger, submitter byte, result *protocol.Event)
		want    int64
	}{
		{
			name: "two evidenced operators on two keys are accepted",
			reports: func(l *ledger, _ byte, r *protocol.Event) {
				l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-b")}, testTask, r.EventID)
			},
			want: 1,
		},
		{
			name: "the executor verifying its own result is excluded",
			reports: func(l *ledger, submitter byte, r *protocol.Event) {
				l.add(submitter, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-b")}, testTask, r.EventID)
			},
			want: 0,
		},
		{
			name: "two keys declaring the same operator count as one",
			reports: func(l *ledger, _ byte, r *protocol.Event) {
				l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "lab-x")}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "lab-x")}, testTask, r.EventID)
			},
			want: 0,
		},
		{
			name: "reports without operator labels are independence_unconfirmed",
			reports: func(l *ledger, _ byte, r *protocol.Event) {
				l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "")}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "")}, testTask, r.EventID)
			},
			want: 0,
		},
		{
			name: "legacy reports without evidence fields are never promoted",
			reports: func(l *ledger, _ byte, r *protocol.Event) {
				l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: map[string]any{"verdict": "reproduced"}}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: map[string]any{"verdict": "reproduced"}}, testTask, r.EventID)
			},
			want: 0,
		},
		{
			name: "a conflicting dispute from an independent operator blocks acceptance",
			reports: func(l *ledger, _ byte, r *protocol.Event) {
				l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, r.EventID)
				l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-b")}, testTask, r.EventID)
				l.add(5, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("disputed", "op-c")}, testTask, r.EventID)
			},
			want: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := openLedger(t)
			task := l.campaignWithTask()
			const submitter = byte(2)
			result := l.add(submitter, resultEvent("succeeded", 0, 0), testTask, task.EventID)
			tc.reports(l, submitter, result)

			d, err := ComputeWith(context.Background(), l.ix, Options{TrustedVerifiers: l.trust})
			if err != nil {
				t.Fatal(err)
			}
			if d.AcceptedUniqueResults == nil || *d.AcceptedUniqueResults != tc.want {
				t.Fatalf("accepted_unique_results = %v, want %d", d.AcceptedUniqueResults, tc.want)
			}
			// With no trusted verifiers nothing is accepted, whatever the reports say.
			untrusted, err := Compute(context.Background(), l.ix)
			if err != nil {
				t.Fatal(err)
			}
			if untrusted.AcceptedUniqueResults == nil || *untrusted.AcceptedUniqueResults != 0 {
				t.Fatalf("accepted with an empty trust list = %v, want 0", untrusted.AcceptedUniqueResults)
			}
		})
	}
}

// TestSeparateCountsAreNotAcceptance checks that signature, participant and
// operator counts are reported on their own and do not change acceptance.
func TestSeparateCountsAreNotAcceptance(t *testing.T) {
	l := openLedger(t)
	task := l.campaignWithTask()
	result := l.add(2, resultEvent("succeeded", 0, 0), testTask, task.EventID)
	l.add(3, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, result.EventID)
	l.add(4, &protocol.Event{Kind: protocol.KindVerifyReport, Payload: evidence("reproduced", "op-a")}, testTask, result.EventID)

	d, err := Compute(context.Background(), l.ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.VerifyReportSignatures != 2 {
		t.Errorf("verify_report_signatures = %d, want 2 signed reports", d.VerifyReportSignatures)
	}
	if d.ParticipantKeys != 4 {
		t.Errorf("participant_keys = %d, want 4 author keys (campaign, executor, two verifiers)", d.ParticipantKeys)
	}
	if d.VerifierOperators == nil || *d.VerifierOperators != 1 {
		t.Errorf("verifier_operators = %v, want 1 declared operator across two keys", d.VerifierOperators)
	}
	if d.AcceptedUniqueResults == nil || *d.AcceptedUniqueResults != 0 {
		t.Errorf("accepted = %v, want 0: two signatures from one operator are not two operators", d.AcceptedUniqueResults)
	}
}

// TestAcceptedIsNullWhenPolicyCannotBeEvaluated: a result whose campaign.create
// is not in the index cannot be judged against a policy, so the count is unmeasured.
func TestAcceptedIsNullWhenPolicyCannotBeEvaluated(t *testing.T) {
	l := openLedger(t)
	l.add(1, &protocol.Event{Kind: protocol.KindTaskCreate, Payload: map[string]any{
		"executor_sha256": evaluatorDigest,
		"artifact_hashes": []any{protocol.Ref(inputDigest)},
	}}, testTask)
	l.add(2, resultEvent("succeeded", 0, 0), testTask)

	d, err := Compute(context.Background(), l.ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.AcceptedUniqueResults != nil {
		t.Fatalf("accepted = %d, want null: the campaign policy is not in this index", *d.AcceptedUniqueResults)
	}
	if d.AttemptsTotal != 1 {
		t.Errorf("attempts_total = %d, want the observed 1 even when acceptance is unmeasured", d.AttemptsTotal)
	}
}

func TestUnknownCostIsCountedAndExcludedFromKnownCost(t *testing.T) {
	l := openLedger(t)
	l.add(2, resultEvent("failed", 250000, 250000), testTask)
	d, err := Compute(context.Background(), l.ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.UnknownCostAttempts != 1 {
		t.Fatalf("unknown_cost_attempts = %d, want 1", d.UnknownCostAttempts)
	}
	if d.KnownAPICostUSD == nil || *d.KnownAPICostUSD != 0.25 {
		t.Fatalf("known cost = %v, want 0.25 (spent includes the reserved unknown)", d.KnownAPICostUSD)
	}
}
