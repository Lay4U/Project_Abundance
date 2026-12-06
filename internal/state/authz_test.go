// SPDX-License-Identifier: Apache-2.0

package state

import (
	"testing"
	"time"

	"github.com/project-abundance/abundance/protocol"
)

func creatorOpts(f verifyFixture, extra func(*Options)) Options {
	o := Options{ApproveCampaign: approved(f.campaign), CampaignCreator: alice.key}
	if extra != nil {
		extra(&o)
	}
	return o
}

func derive(t *testing.T, f verifyFixture, o Options, extra ...*protocol.Event) *View {
	t.Helper()
	v, err := Derive(f.campaign, append(append([]*protocol.Event{}, f.base...), extra...), o)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	return v
}

func ignoredBy(v *View, key string) int {
	n := 0
	for _, ig := range v.Ignored {
		if ig.AuthorKey == key {
			n++
		}
	}
	return n
}

func TestForeignCampaignCreateIsIgnoredNotAnError(t *testing.T) {
	f := newVerifyFixture(t)
	fake := erin.event(t, protocol.KindCampaignCreate, f.campaign, "", nil, 1700001000, map[string]any{"title": "fake"})
	v := derive(t, f, creatorOpts(f, nil), fake)
	if v.Campaign.CreatorKey != alice.key || v.Campaign.EventID == fake.EventID {
		t.Fatalf("campaign = %+v, want alice's manifest", v.Campaign)
	}
	if ignoredBy(v, erin.key) != 1 {
		t.Fatalf("ignored = %+v, want the foreign campaign.create recorded", v.Ignored)
	}
}

func TestForeignTaskCreateDoesNotShadowCreators(t *testing.T) {
	f := newVerifyFixture(t)
	shadow := erin.event(t, protocol.KindTaskCreate, f.campaign, f.task, []string{f.base[0].EventID}, 1700000001, map[string]any{
		"step": "shadow", "executor_sha256": fixtureOutput, "artifact_hashes": []any{protocol.Ref(fixtureOutput)},
	})
	v := derive(t, f, creatorOpts(f, nil), shadow)
	tk := task(t, v, f.task)
	if tk.InputDigest != fixtureInput || tk.EvaluatorDigest != fixtureEvaluator {
		t.Fatalf("expectations = %q/%q, want the creator's", tk.InputDigest, tk.EvaluatorDigest)
	}
	if ignoredBy(v, erin.key) != 1 {
		t.Fatalf("ignored = %+v", v.Ignored)
	}
}

func TestRetractionAuthority(t *testing.T) {
	f := newVerifyFixture(t)
	retract := func(a author, unix int64, payload map[string]any) *protocol.Event {
		return a.event(t, protocol.KindArtifactRetracted, f.campaign, f.task, []string{f.submit.EventID}, unix, payload)
	}
	withHash := map[string]any{"reason": "policy_violation", "artifact_sha256": fixtureOutput}
	cases := []struct {
		name string
		ev   *protocol.Event
		want VerificationState
	}{
		{"empty list by the creator retracts nothing", retract(alice, 1700002020, map[string]any{"reason": "x"}), VerificationSubmitted},
		{"a stranger's retraction is ignored", retract(erin, 1700002021, withHash), VerificationSubmitted},
		{"the creator may retract", retract(alice, 1700002022, withHash), VerificationRetracted},
		{"the result author may retract", retract(bob, 1700002023, withHash), VerificationRetracted},
	}
	for _, tc := range cases {
		v := derive(t, f, creatorOpts(f, nil), tc.ev)
		if got := task(t, v, f.task).Results[0].Verification; got != tc.want {
			t.Errorf("%s: verification = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestFarFutureClaimDoesNotFreezeTask(t *testing.T) {
	// A task with a 60 s runtime and nobody's result, claimed by a stranger who
	// declares an expiry in the year 2999.
	campaign := refOf("campaign-claim")
	manifest := alice.event(t, protocol.KindCampaignCreate, campaign, "", nil, 1700003000, map[string]any{"title": "c"})
	p := createPayload("c")
	p["max_runtime_seconds"] = 60
	create := alice.event(t, protocol.KindTaskCreate, campaign, refOf("t"), []string{manifest.EventID}, 1700003001, p)
	claim := erin.event(t, protocol.KindTaskClaim, campaign, refOf("t"), []string{create.EventID}, 1700003002, map[string]any{"expires_at": "2999-01-01T00:00:00.000Z"})
	noExpiry := dave.event(t, protocol.KindTaskClaim, campaign, refOf("t"), []string{create.EventID}, 1700003003, map[string]any{})
	events := []*protocol.Event{manifest, create, claim, noExpiry}
	o := Options{ApproveCampaign: approved(campaign), CampaignCreator: alice.key}

	o.Now = time.Unix(1700003003, 0).UTC()
	v, _ := Derive(campaign, events, o)
	if got := v.StateOf(refOf("t")); got != StateClaimed {
		t.Fatalf("fresh claims: state = %s, want CLAIMED", got)
	}
	o.Now = time.Unix(1700003003, 0).Add(60*time.Second + ClaimSlack + time.Minute).UTC()
	v, _ = Derive(campaign, events, o)
	if got := v.StateOf(refOf("t")); got != StateAvailable {
		t.Fatalf("after runtime+slack: state = %s, want AVAILABLE despite far-future expires_at", got)
	}

	// A claim dated in the future holds nothing.
	future := erin.event(t, protocol.KindTaskClaim, campaign, refOf("t"), []string{create.EventID}, 1700003002+86400*365, map[string]any{})
	o.Now = time.Unix(1700003003, 0).UTC()
	v, _ = Derive(campaign, []*protocol.Event{manifest, create, future}, o)
	if got := v.StateOf(refOf("t")); got != StateAvailable {
		t.Fatalf("future-dated claim: state = %s, want AVAILABLE", got)
	}
}

func TestUntrustedVerifiersAreInformational(t *testing.T) {
	f := newVerifyFixture(t)
	reproduce := func(a author, unix int64, op string) *protocol.Event {
		return f.report(t, a, unix, evidencePayload("reproduced", fixtureOutput, op))
	}
	reps := []*protocol.Event{reproduce(carol, 1700002010, "op-carol"), reproduce(dave, 1700002011, "op-dave")}

	// Default trust list is empty: self-declared independence yields nothing.
	v := derive(t, f, creatorOpts(f, nil), reps...)
	tk := task(t, v, f.task)
	if tk.Results[0].Verification != VerificationSubmitted || tk.UntrustedReports != 2 || tk.State == StateReproduced {
		t.Fatalf("empty trust list: %s untrusted=%d state=%s", tk.Results[0].Verification, tk.UntrustedReports, tk.State)
	}

	// Trusting one key gives scored, never reproduced, at threshold 2.
	v = derive(t, f, creatorOpts(f, func(o *Options) { o.TrustedVerifiers = map[string]string{carol.key: "lab-c"} }), reps...)
	tk = task(t, v, f.task)
	if tk.Results[0].Verification != VerificationScored || tk.UntrustedReports != 1 {
		t.Fatalf("one trusted key: %s untrusted=%d", tk.Results[0].Verification, tk.UntrustedReports)
	}

	// The operator label is the local one: two trusted keys with one label count once.
	v = derive(t, f, creatorOpts(f, func(o *Options) {
		o.TrustedVerifiers = map[string]string{carol.key: "lab", dave.key: "lab"}
	}), reps...)
	if got := task(t, v, f.task).Results[0].Verification; got != VerificationScored {
		t.Fatalf("same local operator: %s, want scored", got)
	}

	// Two trusted keys with distinct local labels reproduce.
	trust := map[string]string{carol.key: "lab-c", dave.key: "lab-d"}
	v = derive(t, f, creatorOpts(f, func(o *Options) { o.TrustedVerifiers = trust }), reps...)
	if got := task(t, v, f.task).Results[0].Verification; got != VerificationReproduced {
		t.Fatalf("two trusted operators: %s, want reproduced", got)
	}

	// An untrusted dispute does not downgrade; a trusted one does.
	dispute := func(a author) *protocol.Event {
		return f.report(t, a, 1700002030, evidencePayload("disputed", fixtureOutput, "x"))
	}
	v = derive(t, f, creatorOpts(f, func(o *Options) { o.TrustedVerifiers = trust }), append(reps, dispute(erin))...)
	tk = task(t, v, f.task)
	if tk.Results[0].Verification != VerificationReproduced || tk.UntrustedReports != 1 {
		t.Fatalf("untrusted dispute: %s untrusted=%d", tk.Results[0].Verification, tk.UntrustedReports)
	}
	trust2 := map[string]string{carol.key: "lab-c", dave.key: "lab-d", erin.key: "lab-e"}
	v = derive(t, f, creatorOpts(f, func(o *Options) { o.TrustedVerifiers = trust2 }), append(reps, dispute(erin))...)
	if got := task(t, v, f.task).Results[0].Verification; got != VerificationDisputed {
		t.Fatalf("trusted dispute: %s, want disputed", got)
	}
}
