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
)

func openIndex(t *testing.T) (*store.Index, func(*protocol.Event)) {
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
	_, priv, _ := testkeys.Deterministic(9)
	seq := int64(0)
	ingest := func(e *protocol.Event) {
		t.Helper()
		seq++
		e.NetworkID = protocol.DefaultNetworkID
		e.CampaignID = testCampaign
		e.TaskID = testTask
		e.CreatedAt = protocol.Timestamp(time.Unix(1_700_000_000+seq, 0).UTC())
		signed, err := protocol.Sign(e, priv)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ix.Ingest(ctx, signed); err != nil {
			t.Fatal(err)
		}
	}
	return ix, ingest
}

func resultEvent(status string, spent, unknown int64) *protocol.Event {
	return &protocol.Event{
		Kind: protocol.KindResultSubmitted,
		Payload: map[string]any{
			"attempt_id":          "a" + status,
			"status":              status,
			"cost_spent_micros":   spent,
			"cost_unknown_micros": unknown,
		},
	}
}

func verifyEvent(verdict string) *protocol.Event {
	return &protocol.Event{
		Kind:    protocol.KindVerifyReport,
		Payload: map[string]any{"verdict": verdict},
	}
}

func TestEmptyIndexHasNullForUnmeasuredValues(t *testing.T) {
	ix, _ := openIndex(t)
	d, err := Compute(context.Background(), ix)
	if err != nil {
		t.Fatal(err)
	}
	if d.AttemptsTotal != 0 || d.FailedAttempts != 0 {
		t.Fatalf("observed counts on an empty index: %+v", d)
	}
	nulls := []struct {
		name  string
		isNil bool
	}{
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
	ix, ingest := openIndex(t)
	ingest(resultEvent("failed", 0, 0))
	ingest(resultEvent("succeeded", 0, 0))
	ingest(verifyEvent(VerdictReproduced))
	ingest(verifyEvent(VerdictDisputed))

	d, err := Compute(context.Background(), ix)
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
	if d.AcceptedUniqueResults != 1 {
		t.Fatalf("accepted = %d, want 1 (succeeded and reproduced)", d.AcceptedUniqueResults)
	}
	if d.DuplicateAttempts != 1 {
		t.Fatalf("duplicates = %d, want 1 (two results for one task)", d.DuplicateAttempts)
	}
	if d.MedianReproductionSeconds != nil || d.MeasuredEnergyWh != nil {
		t.Fatal("durations and energy have no measurement and must stay null")
	}
}

func TestUnknownCostIsCountedAndExcludedFromKnownCost(t *testing.T) {
	ix, ingest := openIndex(t)
	ingest(resultEvent("failed", 250000, 250000))
	d, err := Compute(context.Background(), ix)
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
