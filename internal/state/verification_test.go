// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"math/rand"
	"testing"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

var (
	fixtureInput     = store.Hash([]byte("verification fixture input"))
	fixtureEvaluator = store.Hash([]byte("verification fixture evaluator"))
	fixtureOutput    = store.Hash([]byte("verification fixture output"))
)

// createPayload is a task.create body that names the input and evaluator digests
// every verify.report is checked against.
func createPayload(step string) map[string]any {
	return map[string]any{
		"step":            step,
		"executor_sha256": fixtureEvaluator,
		"artifact_hashes": []any{protocol.Ref(fixtureInput)},
	}
}

// evidencePayload is a complete verify.report body from one operator. An empty
// operator yields a report whose independence is not evidenced.
func evidencePayload(verdict, resultHash, operator string) map[string]any {
	return map[string]any{
		"verdict":                     verdict,
		"artifact_manifest":           protocol.Ref(resultHash),
		"input_sha256":                protocol.Ref(fixtureInput),
		"evaluator_sha256":            protocol.Ref(fixtureEvaluator),
		"verification_policy_version": "deterministic-rerun-v1",
		"conflict_of_interest":        NoConflictOfInterest,
		"operator_id":                 operator,
		"independence_evidence":       "self_declared_operator_id",
	}
}

// withoutKeys returns a copy of payload with the named keys removed.
func withoutKeys(payload map[string]any, keys ...string) map[string]any {
	out := map[string]any{}
	for k, v := range payload {
		out[k] = v
	}
	for _, k := range keys {
		delete(out, k)
	}
	return out
}

// verifyFixture is one campaign with one task whose single result was produced
// by bob. Tests add verify.report and related events on top of it.
type verifyFixture struct {
	campaign string
	task     string
	submit   *protocol.Event
	base     []*protocol.Event
}

func newVerifyFixture(t *testing.T) verifyFixture {
	t.Helper()
	f := verifyFixture{campaign: refOf("campaign-verify"), task: refOf("task-verify")}
	manifest := alice.event(t, protocol.KindCampaignCreate, f.campaign, "", nil, 1700002000, map[string]any{"title": "verify"})
	create := alice.event(t, protocol.KindTaskCreate, f.campaign, f.task, []string{manifest.EventID}, 1700002001, createPayload("verify"))
	claim := bob.event(t, protocol.KindTaskClaim, f.campaign, f.task, []string{create.EventID}, 1700002002, map[string]any{"worker_key": bob.key})
	f.submit = bob.event(t, protocol.KindResultSubmitted, f.campaign, f.task, []string{claim.EventID}, 1700002003, map[string]any{
		"status":          "succeeded",
		"artifact_sha256": fixtureOutput,
		"operator_id":     "op-alice",
	})
	f.base = []*protocol.Event{manifest, create, claim, f.submit}
	return f
}

// report is a verify.report from author a on the fixture's result.
func (f verifyFixture) report(t *testing.T, a author, unix int64, payload map[string]any) *protocol.Event {
	t.Helper()
	return a.event(t, protocol.KindVerifyReport, f.campaign, f.task, []string{f.submit.EventID}, unix, payload)
}

// viewWith derives the fixture's view with the base events, the extra events and
// the given policy threshold (0 keeps the default).
func (f verifyFixture) viewWith(t *testing.T, minimum int, extra ...*protocol.Event) (*View, error) {
	t.Helper()
	events := append(append([]*protocol.Event{}, f.base...), extra...)
	return Derive(f.campaign, events, Options{TrustedVerifiers: trustReporters(events), ApproveCampaign: approved(f.campaign), MinIndependentReproductions: minimum})
}

// TestResultVerificationStates is the table of the V07-02 acceptance rules. Each
// row adds events to the same result and asserts its verification state, the
// task state, and the exclusion reasons that must be visible on its reports.
func TestResultVerificationStates(t *testing.T) {
	cases := []struct {
		name       string
		minimum    int
		extra      func(t *testing.T, f verifyFixture) []*protocol.Event
		want       VerificationState
		wantTask   TaskState
		exclusions []string
	}{
		{
			name: "self verification by the executor key does not count",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, bob, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-bob"))}
			},
			want: VerificationSubmitted, wantTask: StateSubmitted, exclusions: []string{ExclusionSelf},
		},
		{
			name: "the same key verifying twice counts once",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, carol, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-carol")),
				}
			},
			want: VerificationScored, wantTask: StateSubmitted, exclusions: []string{ExclusionDuplicateKey},
		},
		{
			name: "keys that declare the same operator count as one operator",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "lab-x")),
					f.report(t, erin, 1700002011, evidencePayload("reproduced", fixtureOutput, "lab-x")),
				}
			},
			want: VerificationScored, wantTask: StateSubmitted, exclusions: []string{ExclusionSameOperator},
		},
		{
			name: "two independent operators reach the default threshold",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, dave, 1700002011, evidencePayload("independently_reproduced", fixtureOutput, "op-dave")),
				}
			},
			want: VerificationReproduced, wantTask: StateReproduced,
		},
		{
			name:    "one operator is enough when the policy threshold is one",
			minimum: 1,
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol"))}
			},
			want: VerificationReproduced, wantTask: StateReproduced,
		},
		{
			name:    "two operators do not reach a policy threshold of three",
			minimum: 3,
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, dave, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-dave")),
				}
			},
			want: VerificationScored, wantTask: StateSubmitted,
		},
		{
			name: "independence that is not evidenced is independence_unconfirmed",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, ""))}
			},
			want: VerificationIndependenceUnconfirmed, wantTask: StateSubmitted, exclusions: []string{ExclusionIndependence},
		},
		{
			name: "a declared conflict of interest is independence_unconfirmed",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				p := evidencePayload("reproduced", fixtureOutput, "op-carol")
				p["conflict_of_interest"] = "employment"
				return []*protocol.Event{f.report(t, carol, 1700002010, p)}
			},
			want: VerificationIndependenceUnconfirmed, wantTask: StateSubmitted, exclusions: []string{ExclusionConflict},
		},
		{
			name: "a conflict value outside the closed set is refused as invalid, never read as none",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				p := evidencePayload("reproduced", fixtureOutput, "op-carol")
				p["conflict_of_interest"] = "shares a lab with the executor"
				return []*protocol.Event{f.report(t, carol, 1700002010, p)}
			},
			want: VerificationIndependenceUnconfirmed, wantTask: StateSubmitted, exclusions: []string{ExclusionInvalidConflict},
		},
		{
			name: "a verifier with the executor's operator_id is same_operator and does not count",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-alice"))}
			},
			want: VerificationSubmitted, wantTask: StateSubmitted, exclusions: []string{ExclusionSameOperator},
		},
		{
			name: "an input digest that differs from task.create is disputed",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				p := evidencePayload("reproduced", fixtureOutput, "op-carol")
				p["input_sha256"] = protocol.Ref(store.Hash([]byte("another input")))
				return []*protocol.Event{f.report(t, carol, 1700002010, p)}
			},
			want: VerificationDisputed, wantTask: StateDisputed, exclusions: []string{ExclusionDigest},
		},
		{
			name: "an evaluator digest that differs from task.create is disputed",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				p := evidencePayload("reproduced", fixtureOutput, "op-carol")
				p["evaluator_sha256"] = protocol.Ref(store.Hash([]byte("another evaluator")))
				return []*protocol.Event{f.report(t, carol, 1700002010, p)}
			},
			want: VerificationDisputed, wantTask: StateDisputed, exclusions: []string{ExclusionDigest},
		},
		{
			name: "a result hash that is not the submitted artifact is disputed",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, carol, 1700002010, evidencePayload("reproduced", store.Hash([]byte("other output")), "op-carol"))}
			},
			want: VerificationDisputed, wantTask: StateDisputed, exclusions: []string{ExclusionDigest},
		},
		{
			name: "conflicting verdicts from independent operators are disputed and both are kept",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, dave, 1700002011, evidencePayload("disputed", fixtureOutput, "op-dave")),
				}
			},
			want: VerificationDisputed, wantTask: StateDisputed, exclusions: []string{ExclusionDispute},
		},
		{
			name: "a retraction after two reproductions retracts the task and keeps the evidence",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, dave, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-dave")),
					alice.event(t, protocol.KindArtifactRetracted, f.campaign, f.task, []string{f.submit.EventID}, 1700002020, map[string]any{"reason": "policy_violation", "artifact_sha256": fixtureOutput}),
				}
			},
			want: VerificationRetracted, wantTask: StateRetracted,
		},
		{
			name: "a missing evidence field excludes that report from acceptance",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, withoutKeys(evidencePayload("reproduced", fixtureOutput, "op-carol"), "conflict_of_interest")),
					f.report(t, dave, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-dave")),
				}
			},
			want: VerificationScored, wantTask: StateSubmitted, exclusions: []string{ExclusionMissingEvidence},
		},
		{
			name: "only incomplete evidence leaves the result evidence_incomplete",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{f.report(t, carol, 1700002010, withoutKeys(evidencePayload("reproduced", fixtureOutput, "op-carol"), "input_sha256"))}
			},
			want: VerificationEvidenceIncomplete, wantTask: StateSubmitted, exclusions: []string{ExclusionMissingEvidence},
		},
		{
			name: "a legacy report without evidence fields is never promoted to reproduced",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				return []*protocol.Event{
					f.report(t, carol, 1700002010, map[string]any{"verdict": "reproduced"}),
					f.report(t, dave, 1700002011, map[string]any{"verdict": "reproduced"}),
				}
			},
			want: VerificationEvidenceIncomplete, wantTask: StateSubmitted, exclusions: []string{ExclusionMissingEvidence},
		},
		{
			name: "task.create events that disagree make the expectations ambiguous",
			extra: func(t *testing.T, f verifyFixture) []*protocol.Event {
				p := createPayload("another step")
				p["executor_sha256"] = protocol.Ref(store.Hash([]byte("another evaluator")))
				other := alice.event(t, protocol.KindTaskCreate, f.campaign, f.task, []string{f.base[0].EventID}, 1700002004, p)
				return []*protocol.Event{
					other,
					f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
					f.report(t, dave, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-dave")),
				}
			},
			want: VerificationEvidenceIncomplete, wantTask: StateSubmitted, exclusions: []string{ExclusionMissingEvidence},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newVerifyFixture(t)
			v, err := f.viewWith(t, tc.minimum, tc.extra(t, f)...)
			if err != nil {
				t.Fatalf("Derive: %v", err)
			}
			tk := task(t, v, f.task)
			if len(tk.Results) != 1 {
				t.Fatalf("results = %d, want the one submitted result", len(tk.Results))
			}
			if got := tk.Results[0].Verification; got != tc.want {
				t.Errorf("result verification = %s, want %s", got, tc.want)
			}
			if tk.State != tc.wantTask {
				t.Errorf("task state = %s, want %s", tk.State, tc.wantTask)
			}
			for _, want := range tc.exclusions {
				if !hasExclusion(tk.Reports, want) {
					t.Errorf("no report carries exclusion %q: %+v", want, tk.Reports)
				}
			}
		})
	}
}

func hasExclusion(reports []Report, want string) bool {
	for _, r := range reports {
		if r.Exclusion == want {
			return true
		}
	}
	return false
}

// TestUnverifiedOrDuplicatedEventsNeverMoveAState covers the envelope rules: a
// bad signature is refused, and the same report delivered twice is one report.
func TestUnverifiedOrDuplicatedEventsNeverMoveAState(t *testing.T) {
	f := newVerifyFixture(t)
	good := f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol"))
	tampered := *good
	tampered.Signature = flipHex(tampered.Signature)

	if _, err := f.viewWith(t, 0, &tampered); !errors.Is(err, ErrInvalidEvent) {
		t.Errorf("bad signature: Derive error = %v, want %v", err, ErrInvalidEvent)
	}

	v, err := f.viewWith(t, 0, good, good)
	if err != nil {
		t.Fatalf("duplicate delivery: Derive: %v", err)
	}
	if n := len(task(t, v, f.task).Reports); n != 1 {
		t.Errorf("reports after duplicate delivery = %d, want 1", n)
	}
}

// TestVerificationViewIsOrderIndependent shuffles one contested event set and
// checks that every arrival order yields the same canonical view bytes.
func TestVerificationViewIsOrderIndependent(t *testing.T) {
	f := newVerifyFixture(t)
	events := append(append([]*protocol.Event{}, f.base...),
		f.report(t, carol, 1700002010, evidencePayload("reproduced", fixtureOutput, "op-carol")),
		f.report(t, carol, 1700002011, evidencePayload("reproduced", fixtureOutput, "op-carol")),
		f.report(t, dave, 1700002012, evidencePayload("reproduced", fixtureOutput, "op-dave")),
		f.report(t, erin, 1700002013, evidencePayload("disputed", fixtureOutput, "op-erin")),
	)

	want, err := viewBytes(f.campaign, events)
	if err != nil {
		t.Fatalf("canonical view: %v", err)
	}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 30; i++ {
		shuffled := append([]*protocol.Event{}, events...)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		got, err := viewBytes(f.campaign, shuffled)
		if err != nil {
			t.Fatalf("shuffle %d: canonical view: %v", i, err)
		}
		if string(got) != string(want) {
			t.Fatalf("shuffle %d produced a different view", i)
		}
	}
}

func viewBytes(campaign string, events []*protocol.Event) ([]byte, error) {
	v, err := Derive(campaign, events, Options{TrustedVerifiers: trustReporters(events), ApproveCampaign: approved(campaign)})
	if err != nil {
		return nil, err
	}
	return v.Canonical()
}

// trustReporters simulates a node that trusts every verify.report signer and
// labels it with the operator_id the report declared. Tests that are about the
// independence rules use it; the trust-list tests pass explicit lists instead.
func trustReporters(events []*protocol.Event) map[string]string {
	trust := map[string]string{}
	for _, e := range events {
		if e != nil && e.Kind == protocol.KindVerifyReport {
			op, _ := e.Payload["operator_id"].(string)
			if prev, seen := trust[e.AuthorKey]; !seen || prev == "" {
				trust[e.AuthorKey] = op
			}
		}
	}
	return trust
}
