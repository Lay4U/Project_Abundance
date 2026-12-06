// SPDX-License-Identifier: Apache-2.0

// Package state derives the DEVELOPMENT.md §6.3 task state machine from the set
// of events a node holds.
//
//	PROPOSED → POLICY_APPROVED → AVAILABLE → CLAIMED → SUBMITTED
//	       → REPRODUCED / DISPUTED / FAILED / RETRACTED
//
// §6.3 is explicit that this is a *view each node computes from its event set*,
// not a database state with global consistency, and that a claim is a
// collision-avoidance hint with an expiry, not an exclusive lock. Two
// consequences shape this package:
//
//  1. The derivation is a pure function of the event set. Events are sorted by
//     event id before anything is looked at and every list in the result is
//     sorted, so the view is byte-identical no matter what order events arrived
//     in — which is the property a partitioned network needs (§6.3: nodes may
//     have run a task twice after a partition or a concurrent claim).
//  2. Nothing is thrown away. Competing claims and duplicate results are all
//     kept and reported as duplicate execution rather than resolved by a "who
//     wins" rule, because §6.3 says duplicate work is either independent
//     reproduction evidence or a duplicate, and picking a winner locally would
//     destroy that information.
//
// The only inputs that are not events are the two §6.1/§6.3 local decisions:
// which campaigns this node's policy trusts, and the node's own notion of "now"
// used for claim expiry. Both are explicit parameters, never inferred from a
// peer's payload.
package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/project-abundance/abundance/protocol"
)

// TaskState is one state of the §6.3 machine.
type TaskState string

// The §6.3 vocabulary, spelled exactly as DEVELOPMENT.md §6.3 spells it.
const (
	StateProposed       TaskState = "PROPOSED"
	StatePolicyApproved TaskState = "POLICY_APPROVED"
	StateAvailable      TaskState = "AVAILABLE"
	StateClaimed        TaskState = "CLAIMED"
	StateSubmitted      TaskState = "SUBMITTED"
	StateReproduced     TaskState = "REPRODUCED"
	StateDisputed       TaskState = "DISPUTED"
	StateFailed         TaskState = "FAILED"
	StateRetracted      TaskState = "RETRACTED"
)

// Chain is the §6.3 transition chain in document order. The last four states are
// alternatives, not sequential steps.
var Chain = []TaskState{
	StateProposed,
	StatePolicyApproved,
	StateAvailable,
	StateClaimed,
	StateSubmitted,
	StateReproduced,
	StateDisputed,
	StateFailed,
	StateRetracted,
}

// Precedence orders the terminal and near-terminal states used to resolve a
// task's state from its whole event set instead of from arrival order.
//
// A retraction outranks everything because §5.3 and §11 make retraction an
// append-only local block, not a vote. A dispute outranks a reproduction: §7
// lists `disputed` as a trust level that must stay visible, and contested
// evidence is the more informative of the two. A reproduction outranks a failure
// because a task that somebody reproduced is not a failed task.
var precedence = map[TaskState]int{
	StateRetracted:      8,
	StateDisputed:       7,
	StateReproduced:     6,
	StateFailed:         5,
	StateSubmitted:      4,
	StateClaimed:        3,
	StateAvailable:      2,
	StatePolicyApproved: 1,
	StateProposed:       0,
}

// Status and verdict vocabulary. §5.2 names "status": "succeeded" in the
// result.submitted example and §11 names falsification_report /
// policy_violation as retraction reasons; nothing else in the documents fixes a
// spelling, so anything not listed here becomes "unknown" rather than a guess.
var (
	succeededStatuses = map[string]bool{"succeeded": true, "success": true, "ok": true, "completed": true}
	failedStatuses    = map[string]bool{"failed": true, "failure": true, "error": true, "errored": true}

	reproducedVerdicts = map[string]bool{
		"reproduced": true, "independently_reproduced": true, "verified": true, "checks_passed": true,
	}
	disputedVerdicts = map[string]bool{"disputed": true, "dispute": true, "contested": true, "falsified": true}
)

// Status is the normalized status of a result.submitted payload.
const (
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusUnknown   = "unknown"
)

// Verdict is the normalized verdict of a verify.report payload.
const (
	VerdictReproduced = "reproduced"
	VerdictDisputed   = "disputed"
	VerdictUnknown    = "unknown"
)

var (
	// ErrNoEvents means the caller handed Derive an empty event set.
	ErrNoEvents = errors.New("state: no events to derive a view from")
	// ErrInvalidEvent reports an event that protocol.Verify rejects: an
	// unverified event never influences a state.
	ErrInvalidEvent = errors.New("state: event does not verify")
	// ErrNetworkMismatch reports an event belonging to another network
	// namespace: §5.2 writes network_id into the signed body precisely so a view
	// never silently mixes networks.
	ErrNetworkMismatch = errors.New("state: event belongs to another network")
	// ErrCampaignMismatch reports events from more than one campaign, since the
	// view is per campaign (§10 indexes events by campaign).
	ErrCampaignMismatch = errors.New("state: events belong to more than one campaign")
	// ErrNoCampaignCreate means the set has no campaign.create for the campaign.
	ErrNoCampaignCreate = errors.New("state: campaign.create event is missing")
	// ErrDuplicateEvent reports the same event id twice in the input.
	ErrDuplicateEvent = errors.New("state: the same event id appears twice")
)

// Options are the two non-event inputs of a derivation.
type Options struct {
	// ApproveCampaign reports whether this node's §6.1 local policy trusts the
	// campaign enough to let its tasks become POLICY_APPROVED and AVAILABLE. A
	// nil function approves nothing, so tasks only rise from event evidence
	// (§6.1: anyone may propose; only a policy-approved campaign is auto-run).
	ApproveCampaign func(campaignID string) bool

	// Now, when non-zero, applies §6.3 claim expiry: a CLAIM is "a
	// collision-avoidance hint with an expiry, not an exclusive lock", so a task
	// whose every claim has expired is AVAILABLE again (or PROPOSED when the
	// campaign is not policy-approved). With a zero Now no claim is ever treated
	// as expired, which keeps a pure event-set view reproducible offline.
	Now time.Time

	// NetworkID is the network namespace the view is for; empty means
	// protocol.DefaultNetworkID.
	NetworkID string

	// MinIndependentReproductions is the campaign policy threshold: how many
	// distinct operators must each have a confirmed-independent reproduction. Zero
	// means DefaultMinIndependentReproductions.
	MinIndependentReproductions int

	// CampaignCreator is the key this node accepts as the campaign's creator
	// (from local consent). Empty means the author of the lowest-event-id
	// campaign.create. Only the creator's campaign.create and task.create count.
	CampaignCreator string

	// TrustedVerifiers maps verifier keys this node trusts to the operator label
	// it assigns them. A verify.report counts toward a verification state only
	// when signed by one of these keys; the operator label is the one here, never
	// the self-declared payload field. Nil or empty trusts nobody.
	TrustedVerifiers map[string]string
}

// IgnoredEvent is an event that verified but was not allowed to affect the view
// (wrong author for its kind). It is kept for display, never an error.
type IgnoredEvent struct {
	EventID   string `json:"event_id"`
	Kind      string `json:"kind"`
	AuthorKey string `json:"author_key"`
	Reason    string `json:"reason"`
}

// Claim limits: a claim cannot hold a task longer than the task's own runtime
// plus ClaimSlack, whatever expires_at it declares.
const (
	ClaimSlack           = 2 * time.Minute
	defaultClaimRuntimeS = 24 * 60 * 60
)

// Claim is one retained task.claim event.
type Claim struct {
	EventID   string `json:"event_id"`
	AuthorKey string `json:"author_key"`
	// WorkerKey is the payload's worker_key when present: §10's attempts table
	// records the worker that ran the task, and a claim may name a worker other
	// than its signer.
	WorkerKey string `json:"worker_key,omitempty"`
	// ExpiresAt is the payload's expires_at when present; §6.3 makes expiry part
	// of a claim, and §11 requires timestamp-like values to be validated.
	ExpiresAt string `json:"expires_at,omitempty"`
	// Expired reports whether this claim's expiry was already past at Options.Now.
	Expired bool `json:"expired,omitempty"`

	createdAt time.Time
}

// Result is one retained result.submitted event. §6.3 keeps duplicate results.
type Result struct {
	EventID        string   `json:"event_id"`
	AuthorKey      string   `json:"author_key"`
	Status         string   `json:"status"`
	ClaimEventID   string   `json:"claim_event_id,omitempty"`
	ArtifactHashes []string `json:"artifact_hashes,omitempty"`
	// OperatorID is the executor's self-declared operator label, when it declared one.
	OperatorID string `json:"operator_id,omitempty"`
	// Verification is the result-level state (see VerificationState).
	Verification VerificationState `json:"verification"`
	// Operators lists the distinct operator_id labels whose reproduction counted.
	Operators []string `json:"confirmed_operators,omitempty"`
}

// Report is one retained verify.report event. Fields after Verdict are
// optional in the payload: a report written before the V07-02 evidence fields
// keeps its verdict but is never counted as independent evidence.
type Report struct {
	EventID   string `json:"event_id"`
	AuthorKey string `json:"author_key"`
	Verdict   string `json:"verdict"`
	// ResultEventID is the result this report verifies (its sole parent). Empty
	// when the report does not name exactly one result.
	ResultEventID        string `json:"result_event_id,omitempty"`
	ResultHash           string `json:"result_hash,omitempty"`
	InputDigest          string `json:"input_digest,omitempty"`
	EvaluatorDigest      string `json:"evaluator_digest,omitempty"`
	PolicyVersion        string `json:"verification_policy_version,omitempty"`
	OperatorID           string `json:"operator_id,omitempty"`
	IndependenceEvidence string `json:"independence_evidence,omitempty"`
	ConflictOfInterest   string `json:"conflict_of_interest,omitempty"`
	// TrustedOperator is the operator label the local trust list assigns to the
	// signing key. Empty for an untrusted key or a trusted key with no label.
	TrustedOperator string `json:"trusted_operator,omitempty"`
	// Exclusion says why this report does not count toward acceptance; empty
	// when it counted. The report itself is always kept.
	Exclusion string `json:"exclusion,omitempty"`
}

// Retraction is one retained artifact.retracted event.
type Retraction struct {
	EventID        string   `json:"event_id"`
	AuthorKey      string   `json:"author_key"`
	Reason         string   `json:"reason,omitempty"`
	ArtifactHashes []string `json:"artifact_hashes,omitempty"`
}

// Task is the derived view of one task.
type Task struct {
	TaskID string    `json:"task_id"`
	State  TaskState `json:"state"`

	// HasTaskCreate is false when this node holds claim/result/report events for
	// a task whose task.create it has not received yet — the local DAG is
	// temporarily incomplete, exactly as a partitioned node's is.
	HasTaskCreate bool `json:"has_task_create"`
	// CreatedAt is task.create's created_at, empty when it is missing.
	CreatedAt string `json:"created_at,omitempty"`

	Claims    []Claim      `json:"claims,omitempty"`
	Results   []Result     `json:"results,omitempty"`
	Reports   []Report     `json:"reports,omitempty"`
	Retracted []Retraction `json:"retracted,omitempty"`

	// ClaimAuthors counts distinct claim author keys. More than one means §6.3's
	// concurrent claim situation: both claims are kept, neither is a lock.
	ClaimAuthors int `json:"claim_authors"`
	// DuplicateExecution is true when more than one claim or more than one result
	// exists for the task. §6.3 forbids hiding that: it is either independent
	// reproduction evidence or a duplicate.
	DuplicateExecution bool `json:"duplicate_execution"`
	// IndependentReproductions counts distinct confirmed-independent operators
	// (operator_id labels, never signing keys) whose reproduction counted. Keys
	// that share an operator_id count once. Unconfirmed reproductions are not counted.
	IndependentReproductions int `json:"independent_reproductions"`
	// ReproductionThreshold is the highest min_independent_reproductions a report
	// asked for. It is informational: the acceptance threshold is the campaign
	// policy (Options.MinIndependentReproductions).
	ReproductionThreshold int `json:"reproduction_threshold,omitempty"`
	// ReproductionGoalMet is true when IndependentReproductions reaches the
	// campaign policy threshold.
	ReproductionGoalMet bool `json:"reproduction_goal_met"`

	// InputDigest and EvaluatorDigest are the expectations from task.create that
	// every verify.report is checked against. Empty when task.create lacks them.
	InputDigest     string `json:"input_digest,omitempty"`
	EvaluatorDigest string `json:"evaluator_digest,omitempty"`

	// UntrustedReports counts verify.report events signed by keys not on the local
	// trust list. They are shown but never change a verification state.
	UntrustedReports int `json:"untrusted_reports"`

	maxRuntimeS int
	// unattributedDispute is set when a dispute names no result of this task; a
	// dispute always makes the task visible as DISPUTED.
	unattributedDispute bool
	// createAmbiguous is set when two task.create events disagree on the
	// expectations; both are then dropped so no report can be checked against them.
	createAmbiguous bool
}

// Campaign is the derived view of one campaign manifest event.
type Campaign struct {
	CampaignID string    `json:"campaign_id"`
	EventID    string    `json:"event_id"`
	State      TaskState `json:"state"` // PROPOSED or POLICY_APPROVED
	Approved   bool      `json:"approved"`
	CreatorKey string    `json:"creator_key,omitempty"`
}

// View is the derived state of one campaign.
type View struct {
	NetworkID  string   `json:"network_id"`
	CampaignID string   `json:"campaign_id"`
	Campaign   Campaign `json:"campaign"`
	Tasks      []Task   `json:"tasks,omitempty"`
	// Ignored lists verified events that were not allowed to act (R2-H #3).
	Ignored []IgnoredEvent `json:"ignored,omitempty"`
	Stats   ViewStats      `json:"stats"`
}

// ViewStats summarizes the view for `status`-style reporting.
type ViewStats struct {
	Tasks     int            `json:"tasks"`
	ByState   map[string]int `json:"by_state"`
	Claims    int            `json:"claims"`
	Results   int            `json:"results"`
	Reports   int            `json:"reports"`
	Retracted int            `json:"retracted"`
	// UntrustedReports totals verify.report events from keys outside the trust list.
	UntrustedReports int `json:"untrusted_reports"`
	Duplicated       int `json:"duplicate_execution"`
	// Accepted counts results whose verification is reproduced under the policy.
	Accepted int `json:"accepted_results"`
	// MissingTaskCreate lists tasks the view has evidence for whose task.create
	// event this node does not hold yet.
	MissingTaskCreate []string `json:"missing_task_create,omitempty"`
}

// EventSource is the read-only part of an event index this package needs.
// *store.Index satisfies it; keeping it an interface keeps the derivation a
// pure function that is testable without a database.
type EventSource interface {
	EventsByCampaign(ctx context.Context, campaignID string) ([]*protocol.Event, error)
}

// Derive computes the §6.3 view of one campaign from its whole event set.
//
// Every event is re-verified with protocol.Verify first: a signature that does
// not check never moves a state. Events are then folded in event-id order, so
// the result depends on the event set alone, not on the order the node received
// them in.
func Derive(campaignID string, events []*protocol.Event, opts Options) (*View, error) {
	if len(events) == 0 {
		return nil, fmt.Errorf("%w: campaign %s", ErrNoEvents, campaignID)
	}
	networkID := opts.NetworkID
	if networkID == "" {
		networkID = protocol.DefaultNetworkID
	}

	// Verification and de-duplication come first: an unverified or duplicated
	// event must not be able to change a state.
	byID := make(map[string]*protocol.Event, len(events))
	for _, e := range events {
		if e == nil {
			return nil, fmt.Errorf("%w: nil event", ErrInvalidEvent)
		}
		if err := protocol.Verify(e); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidEvent, e.EventID, err)
		}
		if e.NetworkID != networkID {
			return nil, fmt.Errorf("%w: event %s declares %s, view is for %s",
				ErrNetworkMismatch, e.EventID, e.NetworkID, networkID)
		}
		if e.CampaignID != campaignID {
			return nil, fmt.Errorf("%w: event %s belongs to %s", ErrCampaignMismatch, e.EventID, e.CampaignID)
		}
		if prev, ok := byID[e.EventID]; ok {
			a, errA := prev.CanonicalBodyBytes()
			b, errB := e.CanonicalBodyBytes()
			if errA != nil || errB != nil || !bytes.Equal(a, b) {
				return nil, fmt.Errorf("%w: %s appears twice with different bodies", ErrDuplicateEvent, e.EventID)
			}
			continue
		}
		byID[e.EventID] = e
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	creator := opts.CampaignCreator
	if creator == "" {
		for _, id := range ids {
			if e := byID[id]; e.Kind == protocol.KindCampaignCreate {
				creator = e.AuthorKey
				break
			}
		}
	}
	view := &View{NetworkID: networkID, CampaignID: campaignID}
	ignore := func(e *protocol.Event, reason string) {
		view.Ignored = append(view.Ignored, IgnoredEvent{EventID: e.EventID, Kind: e.Kind, AuthorKey: e.AuthorKey, Reason: reason})
	}
	tasks := make(map[string]*Task)
	taskOf := func(id string) *Task {
		t, ok := tasks[id]
		if !ok {
			t = &Task{TaskID: id}
			tasks[id] = t
		}
		return t
	}

	// One fold in canonical event-id order. Every effect is a property of the
	// event set (a claim exists, a result exists, a retraction exists), never of
	// position in the fold, so the state a task reaches is order-independent.
	for _, id := range ids {
		e := byID[id]
		switch e.Kind {
		case protocol.KindCampaignCreate:
			switch {
			case e.AuthorKey != creator:
				ignore(e, "campaign.create from a key that is not the campaign creator")
			case view.Campaign.EventID != "":
				ignore(e, "second campaign.create from the creator")
			default:
				view.Campaign = Campaign{CampaignID: campaignID, EventID: id, State: StateProposed, CreatorKey: creator}
			}
		case protocol.KindTaskCreate:
			if e.AuthorKey != creator {
				ignore(e, "task.create from a key that is not the campaign creator")
				continue
			}
			t := taskOf(e.TaskID)
			if n := intAt(e.Payload, "max_runtime_seconds"); n > t.maxRuntimeS {
				t.maxRuntimeS = n
			}
			setExpectations(t, e)
			t.HasTaskCreate = true
			t.CreatedAt = e.CreatedAt
		case protocol.KindTaskClaim:
			t := taskOf(e.TaskID)
			claim := Claim{EventID: id, AuthorKey: e.AuthorKey, WorkerKey: stringAt(e.Payload, "worker_key")}
			claim.ExpiresAt = expiresAt(e.Payload)
			if created, err := protocol.ParseTimestamp(e.CreatedAt); err == nil {
				claim.createdAt = created
			}
			t.Claims = append(t.Claims, claim)
		case protocol.KindResultSubmitted:
			t := taskOf(e.TaskID)
			res := Result{
				EventID:      id,
				AuthorKey:    e.AuthorKey,
				Status:       normalize(stringAt(e.Payload, "status"), succeededStatuses, failedStatuses, StatusSucceeded, StatusFailed, StatusUnknown),
				ClaimEventID: soleParent(e.Parents),
				OperatorID:   stringAt(e.Payload, "operator_id"),
			}
			res.ArtifactHashes = artifactHashes(e.Payload)
			t.Results = append(t.Results, res)
		case protocol.KindVerifyReport:
			t := taskOf(e.TaskID)
			rep := Report{
				EventID:              id,
				AuthorKey:            e.AuthorKey,
				Verdict:              normalize(stringAt(e.Payload, "verdict"), reproducedVerdicts, disputedVerdicts, VerdictReproduced, VerdictDisputed, VerdictUnknown),
				ResultEventID:        soleParent(e.Parents),
				ResultHash:           digestAt(e.Payload, "artifact_manifest"),
				InputDigest:          digestAt(e.Payload, "input_sha256"),
				EvaluatorDigest:      digestAt(e.Payload, "evaluator_sha256"),
				PolicyVersion:        stringAt(e.Payload, "verification_policy_version"),
				OperatorID:           stringAt(e.Payload, "operator_id"),
				IndependenceEvidence: stringAt(e.Payload, "independence_evidence"),
				ConflictOfInterest:   stringAt(e.Payload, "conflict_of_interest"),
			}
			t.Reports = append(t.Reports, rep)
			if n := intAt(e.Payload, "min_independent_reproductions"); n > t.ReproductionThreshold {
				t.ReproductionThreshold = n
			}
		case protocol.KindArtifactRetracted:
			t := taskOf(e.TaskID)
			t.Retracted = append(t.Retracted, Retraction{
				EventID:        id,
				AuthorKey:      e.AuthorKey,
				Reason:         stringAt(e.Payload, "reason"),
				ArtifactHashes: artifactHashes(e.Payload),
			})
		default:
			return nil, fmt.Errorf("%w: kind %s", protocol.ErrKindNotAllowed, e.Kind)
		}
	}

	if view.Campaign.EventID == "" {
		return nil, fmt.Errorf("%w: %s", ErrNoCampaignCreate, campaignID)
	}
	view.Campaign.Approved = opts.ApproveCampaign != nil && opts.ApproveCampaign(campaignID)
	if view.Campaign.Approved {
		view.Campaign.State = StatePolicyApproved
	}

	published := view.Campaign.Approved

	minimum := opts.MinIndependentReproductions
	if minimum <= 0 {
		minimum = DefaultMinIndependentReproductions
	}
	for _, t := range tasks {
		for i := range t.Claims {
			t.Claims[i].Expired = claimExpired(t, t.Claims[i], opts.Now)
		}
		t.Claims = sortClaims(t.Claims)
		t.Results = sortResults(t.Results)
		t.Reports = sortReports(t.Reports)
		t.Retracted = sortRetractions(t.Retracted)
		t.Retracted = acceptRetractions(t, creator, func(r Retraction, reason string) {
			view.Ignored = append(view.Ignored, IgnoredEvent{EventID: r.EventID, Kind: protocol.KindArtifactRetracted, AuthorKey: r.AuthorKey, Reason: reason})
		})
		assessResults(t, minimum, opts.TrustedVerifiers)
		t.State = resolve(t, published, opts)
		t.ClaimAuthors = distinctAuthors(t.Claims)
		t.DuplicateExecution = t.ClaimAuthors > 1 || len(t.Results) > 1
		t.ReproductionGoalMet = t.IndependentReproductions >= minimum
	}

	sort.Slice(view.Ignored, func(i, j int) bool { return view.Ignored[i].EventID < view.Ignored[j].EventID })

	// Task order is by task id, so the view is a function of the event set.
	for id := range tasks {
		view.Tasks = append(view.Tasks, *tasks[id])
	}
	sort.Slice(view.Tasks, func(i, j int) bool { return view.Tasks[i].TaskID < view.Tasks[j].TaskID })

	view.Stats = ViewStats{
		Tasks:   len(view.Tasks),
		ByState: map[string]int{},
	}
	for _, t := range view.Tasks {
		view.Stats.ByState[string(t.State)]++
		view.Stats.Claims += len(t.Claims)
		view.Stats.Results += len(t.Results)
		view.Stats.Accepted += acceptedResults(t)
		view.Stats.Reports += len(t.Reports)
		view.Stats.Retracted += len(t.Retracted)
		view.Stats.UntrustedReports += t.UntrustedReports
		if t.DuplicateExecution {
			view.Stats.Duplicated++
		}
		if !t.HasTaskCreate {
			view.Stats.MissingTaskCreate = append(view.Stats.MissingTaskCreate, t.TaskID)
		}
	}
	return view, nil
}

// claimExpired applies the claim cap: a claim never holds a task past its
// created_at plus the task's runtime plus ClaimSlack, whatever expires_at says
// (or omits). A claim dated more than ClaimSlack in the future holds nothing.
func claimExpired(t *Task, c Claim, now time.Time) bool {
	if now.IsZero() || c.createdAt.IsZero() {
		return false
	}
	now = now.UTC()
	if c.createdAt.After(now.Add(ClaimSlack)) {
		return true
	}
	runtime := t.maxRuntimeS
	if runtime <= 0 || runtime > defaultClaimRuntimeS {
		runtime = defaultClaimRuntimeS
	}
	exp := c.createdAt.Add(time.Duration(runtime)*time.Second + ClaimSlack)
	if c.ExpiresAt != "" {
		if declared, err := protocol.ParseTimestamp(c.ExpiresAt); err == nil && declared.Before(exp) {
			exp = declared
		}
	}
	return !now.Before(exp)
}

// acceptRetractions keeps only retractions that name artifacts and come from
// the campaign creator or from the author of a result holding one of them.
func acceptRetractions(t *Task, creator string, reject func(Retraction, string)) []Retraction {
	var kept []Retraction
	for _, ret := range t.Retracted {
		switch {
		case len(ret.ArtifactHashes) == 0:
			reject(ret, "retraction names no artifacts")
		case ret.AuthorKey == creator || retractsOwnResult(t, ret):
			kept = append(kept, ret)
		default:
			reject(ret, "retraction from a key that is neither the campaign creator nor the result author")
		}
	}
	return kept
}

func retractsOwnResult(t *Task, ret Retraction) bool {
	for _, r := range t.Results {
		if r.AuthorKey != ret.AuthorKey {
			continue
		}
		for _, h := range ret.ArtifactHashes {
			if slices.Contains(r.ArtifactHashes, h) {
				return true
			}
		}
	}
	return false
}

// resolve computes a task's state from the whole event evidence set, in fixed
// precedence order. No part of it depends on which event was seen first.
// Result-level verification (assessResults) decides retraction, dispute and
// reproduction; a result that is only scored or unconfirmed leaves the task
// SUBMITTED, with the reason visible on the result.
func resolve(t *Task, policyApproved bool, opts Options) TaskState {
	if anyResult(t, VerificationRetracted) || (len(t.Results) == 0 && len(t.Retracted) > 0) {
		return StateRetracted
	}
	if t.unattributedDispute || anyResult(t, VerificationDisputed) {
		return StateDisputed
	}
	if anyResult(t, VerificationReproduced) {
		return StateReproduced
	}
	if len(t.Results) > 0 {
		sawFailed := false
		for _, r := range t.Results {
			if r.Status == StatusSucceeded {
				return StateSubmitted
			}
			if r.Status == StatusFailed {
				sawFailed = true
			}
		}
		// A failed result is the §6.3 FAILED state. A result whose status the
		// node cannot read is still a submission: §6.3 forbids hiding results and
		// costs, so the task stays SUBMITTED with the unknown status visible.
		if sawFailed {
			return StateFailed
		}
		return StateSubmitted
	}
	if len(t.Claims) > 0 {
		// §6.3: a claim expires. When every claim on the task has expired and
		// nobody submitted anything, the hint no longer holds the task.
		allExpired := true
		for _, c := range t.Claims {
			if !c.Expired {
				allExpired = false
				break
			}
		}
		if allExpired && !opts.Now.IsZero() {
			if policyApproved {
				return StateAvailable
			}
			return StateProposed
		}
		return StateClaimed
	}
	if policyApproved {
		return StateAvailable
	}
	return StateProposed
}

// FromIndex derives the view of a campaign from an event index.
func FromIndex(ctx context.Context, src EventSource, campaignID string, opts Options) (*View, error) {
	if src == nil {
		return nil, errors.New("state: nil event source")
	}
	events, err := src.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	return Derive(campaignID, events, opts)
}

// Canonical renders the view as RFC 8785 canonical JSON. Two nodes holding the
// same event set get byte-identical bytes, which is what makes the view
// comparable between peers.
func (v View) Canonical() ([]byte, error) {
	body := map[string]any{
		"network_id":  v.NetworkID,
		"campaign_id": v.CampaignID,
		"campaign": map[string]any{
			"campaign_id": v.Campaign.CampaignID,
			"event_id":    v.Campaign.EventID,
			"state":       string(v.Campaign.State),
			"approved":    v.Campaign.Approved,
		},
		"tasks": taskMaps(v.Tasks),
		"stats": statsMap(v.Stats),
	}
	return protocol.CanonicalBytes(body)
}

// StateOf returns the derived state of one task, or "" when the view has no
// such task.
func (v View) StateOf(taskID string) TaskState {
	for _, t := range v.Tasks {
		if t.TaskID == taskID {
			return t.State
		}
	}
	return ""
}

// Valid reports whether s is one of the §6.3 states.
func (s TaskState) Valid() bool {
	for _, c := range Chain {
		if c == s {
			return true
		}
	}
	return false
}

// Rank returns the §6.3 precedence of a state; unknown states rank below all
// known ones.
func (s TaskState) Rank() int { return precedence[s] }

func taskMaps(ts []Task) []any {
	out := make([]any, 0, len(ts))
	for _, t := range ts {
		m := map[string]any{
			"task_id":                   t.TaskID,
			"state":                     string(t.State),
			"has_task_create":           t.HasTaskCreate,
			"claim_authors":             t.ClaimAuthors,
			"duplicate_execution":       t.DuplicateExecution,
			"independent_reproductions": t.IndependentReproductions,
			"reproduction_goal_met":     t.ReproductionGoalMet,
			"untrusted_reports":         t.UntrustedReports,
			"claims":                    claimMaps(t.Claims),
			"results":                   resultMaps(t.Results),
			"reports":                   reportMaps(t.Reports),
			"retracted":                 retractionMaps(t.Retracted),
		}
		if t.CreatedAt != "" {
			m["created_at"] = t.CreatedAt
		}
		if t.ReproductionThreshold > 0 {
			m["reproduction_threshold"] = t.ReproductionThreshold
		}
		out = append(out, m)
	}
	return out
}

func claimMaps(cs []Claim) []any {
	out := make([]any, 0, len(cs))
	for _, c := range cs {
		m := map[string]any{"event_id": c.EventID, "author_key": c.AuthorKey, "expired": c.Expired}
		if c.WorkerKey != "" {
			m["worker_key"] = c.WorkerKey
		}
		if c.ExpiresAt != "" {
			m["expires_at"] = c.ExpiresAt
		}
		out = append(out, m)
	}
	return out
}

func resultMaps(rs []Result) []any {
	out := make([]any, 0, len(rs))
	for _, r := range rs {
		m := map[string]any{"event_id": r.EventID, "author_key": r.AuthorKey, "status": r.Status, "verification": string(r.Verification)}
		if len(r.Operators) > 0 {
			m["confirmed_operators"] = stringsToAny(r.Operators)
		}
		if r.ClaimEventID != "" {
			m["claim_event_id"] = r.ClaimEventID
		}
		if len(r.ArtifactHashes) > 0 {
			m["artifact_hashes"] = stringsToAny(r.ArtifactHashes)
		}
		out = append(out, m)
	}
	return out
}

func reportMaps(rs []Report) []any {
	out := make([]any, 0, len(rs))
	for _, r := range rs {
		m := map[string]any{"event_id": r.EventID, "author_key": r.AuthorKey, "verdict": r.Verdict}
		for k, v := range map[string]string{
			"result_event_id":             r.ResultEventID,
			"result_hash":                 r.ResultHash,
			"input_digest":                r.InputDigest,
			"evaluator_digest":            r.EvaluatorDigest,
			"verification_policy_version": r.PolicyVersion,
			"operator_id":                 r.OperatorID,
			"independence_evidence":       r.IndependenceEvidence,
			"conflict_of_interest":        r.ConflictOfInterest,
			"exclusion":                   r.Exclusion,
			"trusted_operator":            r.TrustedOperator,
		} {
			if v != "" {
				m[k] = v
			}
		}
		out = append(out, m)
	}
	return out
}

// setExpectations records the input and evaluator digests a task.create names.
// Two task.create events that disagree make the expectations ambiguous, so both
// are dropped; the result is the same whichever arrives first.
func setExpectations(t *Task, e *protocol.Event) {
	if t.createAmbiguous {
		return
	}
	hashes := artifactHashes(e.Payload)
	input := ""
	if len(hashes) == 1 {
		input = hashes[0]
	}
	evaluator := digestAt(e.Payload, "executor_sha256")
	if t.HasTaskCreate && (t.InputDigest != input || t.EvaluatorDigest != evaluator) {
		t.InputDigest, t.EvaluatorDigest = "", ""
		t.createAmbiguous = true
		return
	}
	t.InputDigest, t.EvaluatorDigest = input, evaluator
}

func anyResult(t *Task, want VerificationState) bool {
	for _, r := range t.Results {
		if r.Verification == want {
			return true
		}
	}
	return false
}

func retractionMaps(rs []Retraction) []any {
	out := make([]any, 0, len(rs))
	for _, r := range rs {
		m := map[string]any{"event_id": r.EventID, "author_key": r.AuthorKey}
		if r.Reason != "" {
			m["reason"] = r.Reason
		}
		if len(r.ArtifactHashes) > 0 {
			m["artifact_hashes"] = stringsToAny(r.ArtifactHashes)
		}
		out = append(out, m)
	}
	return out
}

func statsMap(s ViewStats) map[string]any {
	byState := map[string]any{}
	for k, v := range s.ByState {
		byState[k] = v
	}
	m := map[string]any{
		"tasks":               s.Tasks,
		"by_state":            byState,
		"claims":              s.Claims,
		"results":             s.Results,
		"reports":             s.Reports,
		"retracted":           s.Retracted,
		"duplicate_execution": s.Duplicated,
		"accepted_results":    s.Accepted,
		"untrusted_reports":   s.UntrustedReports,
	}
	if len(s.MissingTaskCreate) > 0 {
		m["missing_task_create"] = stringsToAny(s.MissingTaskCreate)
	}
	return m
}

func stringsToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		out = append(out, s)
	}
	return out
}

func sortClaims(cs []Claim) []Claim {
	sort.Slice(cs, func(i, j int) bool { return cs[i].EventID < cs[j].EventID })
	return cs
}

func sortResults(rs []Result) []Result {
	sort.Slice(rs, func(i, j int) bool { return rs[i].EventID < rs[j].EventID })
	return rs
}

func sortReports(rs []Report) []Report {
	sort.Slice(rs, func(i, j int) bool { return rs[i].EventID < rs[j].EventID })
	return rs
}

func sortRetractions(rs []Retraction) []Retraction {
	sort.Slice(rs, func(i, j int) bool { return rs[i].EventID < rs[j].EventID })
	return rs
}

func distinctAuthors(cs []Claim) int {
	seen := map[string]bool{}
	for _, c := range cs {
		seen[c.AuthorKey] = true
	}
	return len(seen)
}

// soleParent reports the single parent of an event when it has exactly one, so a
// result can be attributed to the claim it followed. Two or more parents means
// the link is not a single claim and is left unattributed rather than guessed.
func soleParent(parents []string) string {
	if len(parents) == 1 {
		return parents[0]
	}
	return ""
}

func normalize(value string, yes, no map[string]bool, yesName, noName, other string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	switch {
	case yes[v]:
		return yesName
	case no[v]:
		return noName
	default:
		return other
	}
}

func stringAt(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	if s, ok := payload[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func intAt(payload map[string]any, key string) int {
	if payload == nil {
		return 0
	}
	switch v := payload[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0
		}
		return int(n)
	}
	return 0
}

// expiresAt validates expires_at against the §5.2 timestamp grammar; a bad
// timestamp is treated as "no expiry" rather than as a parsed date, because the
// protocol rejects that spelling everywhere else.
func expiresAt(payload map[string]any) string {
	s := stringAt(payload, "expires_at")
	if s == "" {
		return ""
	}
	if _, err := protocol.ParseTimestamp(s); err != nil {
		return ""
	}
	return s
}

// artifactHashes collects the artifact references of a payload using the
// protocol's reference convention (protocol.ArtifactPayloadKeys), normalized to
// the bare hex form a CAS address uses, so a reference written as
// "sha256:<hex>" (§5.2) and one written as bare hex name the same bytes.
func artifactHashes(payload map[string]any) []string {
	if payload == nil {
		return nil
	}
	out := []string{}
	for _, key := range protocol.ArtifactPayloadKeys {
		switch v := payload[key].(type) {
		case string:
			if addr, ok := protocol.ArtifactAddress(v); ok {
				out = append(out, addr)
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					if addr, ok := protocol.ArtifactAddress(s); ok {
						out = append(out, addr)
					}
				}
			}
		case []string:
			for _, s := range v {
				if addr, ok := protocol.ArtifactAddress(s); ok {
					out = append(out, addr)
				}
			}
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}
