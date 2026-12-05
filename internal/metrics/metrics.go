// SPDX-License-Identifier: Apache-2.0

// Package metrics computes the cost and quality dashboard data contract of
// DEVELOPMENT.md section 21 from one node's local event index.
//
// Rule: a value is reported as null when this node has no measurement for it,
// never as 0. A count that was observed (for example attempts_total) is an
// integer, including 0. Ratios and sums are null when their denominator or
// their input events do not exist. Nothing here is a claim about the number of
// independent humans: the figures describe this node's local index only.
package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// StatusSucceeded is the result.submitted status of a result that ran to completion.
const StatusSucceeded = "succeeded"

// VerdictReproduced and VerdictDisputed are the verify.report verdicts.
const (
	VerdictReproduced = "reproduced"
	VerdictDisputed   = "disputed"
)

// Dashboard holds the fields named in DEVELOPMENT.md section 21. Pointer fields
// are null in JSON when unmeasured.
type Dashboard struct {
	// AcceptedUniqueResults counts tasks with a succeeded result that a
	// verify.report marked reproduced. Independence of verifiers is not checked.
	AcceptedUniqueResults int64 `json:"accepted_unique_results"`
	// AttemptsTotal counts result.submitted events in the local index.
	AttemptsTotal int64 `json:"attempts_total"`
	// FailedAttempts counts result.submitted events with status failed.
	FailedAttempts int64 `json:"failed_attempts"`
	// DuplicateAttempts counts results beyond the first one for the same task.
	DuplicateAttempts int64 `json:"duplicate_attempts"`
	// ReproducibilityRate is reproduced / (reproduced + disputed) over verify.report events.
	ReproducibilityRate *float64 `json:"reproducibility_rate"`
	// MedianReproductionSeconds is always null: no run duration is recorded in events.
	MedianReproductionSeconds *float64 `json:"median_reproduction_seconds"`
	// KnownAPICostUSD sums cost_spent_micros of all results. Null without results.
	// cost_spent_micros already includes any amount whose outcome is unknown; such
	// attempts are also counted in UnknownCostAttempts so the sum can be read as a floor.
	KnownAPICostUSD *float64 `json:"known_api_cost_usd"`
	// UnknownCostAttempts counts results whose cost_unknown_micros is positive.
	UnknownCostAttempts int64 `json:"unknown_cost_attempts"`
	// MeasuredEnergyWh is always null: no energy meter is implemented.
	MeasuredEnergyWh *float64 `json:"measured_energy_wh"`
	// EnergyMeasurementCoverage is always null for the same reason.
	EnergyMeasurementCoverage *float64 `json:"energy_measurement_coverage"`
	// AvailableArtifacts counts indexed artifacts whose bytes are present in the
	// local CAS. Null when the index has no CAS attached.
	AvailableArtifacts *int64 `json:"available_artifacts"`
	// ReplicaAvailability is null: it is only known after a peer probe, which the
	// dashboard does not run.
	ReplicaAvailability *float64 `json:"replica_availability"`
	// MandatoryFounderCostUSD is null: no founder cost accounting exists in code.
	MandatoryFounderCostUSD *float64 `json:"mandatory_founder_cost_usd"`
}

// Compute reads every event in ix and derives the dashboard. It is a full scan;
// that is acceptable for the prototype index and noted in docs/STATUS.md.
func Compute(ctx context.Context, ix *store.Index) (Dashboard, error) {
	ids, err := ix.HaveIDs(ctx)
	if err != nil {
		return Dashboard{}, fmt.Errorf("metrics: listing events: %w", err)
	}
	events, err := ix.Events(ctx, ids)
	if err != nil {
		return Dashboard{}, fmt.Errorf("metrics: reading events: %w", err)
	}

	var d Dashboard
	var (
		resultsPerTask = map[string]int64{}
		succeeded      = map[string]bool{}
		reproducedTask = map[string]bool{}
		reproduced     int64
		disputed       int64
		costMicros     int64
		results        int64
	)
	for _, e := range events {
		key := e.CampaignID + "\x00" + e.TaskID
		switch e.Kind {
		case protocol.KindResultSubmitted:
			results++
			resultsPerTask[key]++
			d.AttemptsTotal++
			if payloadString(e, "status") == StatusSucceeded {
				succeeded[key] = true
			} else {
				d.FailedAttempts++
			}
			costMicros += payloadInt(e, "cost_spent_micros")
			if payloadInt(e, "cost_unknown_micros") > 0 {
				d.UnknownCostAttempts++
			}
		case protocol.KindVerifyReport:
			switch payloadString(e, "verdict") {
			case VerdictReproduced:
				reproduced++
				reproducedTask[key] = true
			case VerdictDisputed:
				disputed++
			}
		}
	}

	for key, n := range resultsPerTask {
		if n > 1 {
			d.DuplicateAttempts += n - 1
		}
		if succeeded[key] && reproducedTask[key] {
			d.AcceptedUniqueResults++
		}
	}
	if reproduced+disputed > 0 {
		v := float64(reproduced) / float64(reproduced+disputed)
		d.ReproducibilityRate = &v
	}
	if results > 0 {
		v := float64(costMicros) / 1e6
		d.KnownAPICostUSD = &v
	}
	if ix.CAS() != nil {
		n, err := countAvailableArtifacts(ctx, ix)
		if err != nil {
			return Dashboard{}, err
		}
		d.AvailableArtifacts = &n
	}
	return d, nil
}

func countAvailableArtifacts(ctx context.Context, ix *store.Index) (int64, error) {
	rows, err := ix.DB().QueryContext(ctx, "SELECT hash FROM artifacts")
	if err != nil {
		return 0, fmt.Errorf("metrics: listing artifacts: %w", err)
	}
	defer rows.Close()
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return 0, fmt.Errorf("metrics: scanning artifact: %w", err)
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("metrics: reading artifacts: %w", err)
	}
	sort.Strings(hashes)
	var n int64
	for _, h := range hashes {
		if ix.CAS().Has(h) {
			n++
		}
	}
	return n, nil
}

func payloadString(e *protocol.Event, key string) string {
	s, _ := e.Payload[key].(string)
	return s
}

// payloadInt reads an integer payload field. Events carry integers only (the
// canonical form forbids fractions), but the decoder may yield several Go types.
// A missing or non-integer field reads as 0 here, so callers must only use this
// for fields that the protocol requires on the event kind they check.
func payloadInt(e *protocol.Event, key string) int64 {
	switch v := e.Payload[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return 0
}
