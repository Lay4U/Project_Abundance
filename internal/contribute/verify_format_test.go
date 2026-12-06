// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/project-abundance/abundance/protocol"
)

// withArtifact publishes a result.submitted event from n that names artifact
// bytes instead of the ones the worker wrote. It copies the original payload, so
// the only difference is the artifact. Used to build schema 1 and tampered results.
func withArtifact(t *testing.T, n *Node, original *protocol.Event, artifact []byte) *protocol.Event {
	t.Helper()
	ctx := context.Background()
	hash, err := n.Index.PutArtifact(ctx, artifact)
	if err != nil {
		t.Fatalf("PutArtifact: %v", err)
	}
	payload := make(map[string]any, len(original.Payload))
	for k, v := range original.Payload {
		payload[k] = v
	}
	payload["artifact_manifest"] = protocol.Ref(hash)
	ev, err := n.emit(ctx, kindResultSubmit, original.CampaignID, original.TaskID, original.Parents, payload)
	if err != nil {
		t.Fatalf("emit result: %v", err)
	}
	return ev
}

// legacyArtifact rewrites a schema 2 result into the schema 1 layout: run facts
// (timeout, cost, observed cost, failure cause) sit inside the hashed bytes.
func legacyArtifact(t *testing.T, current []byte, timeoutS float64, score int64) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(current, &doc); err != nil {
		t.Fatalf("decode current artifact: %v", err)
	}
	doc["schema"] = legacyResultSchema
	doc["timeout_s"] = timeoutS
	doc["provider_version"] = nil
	doc["observed_cost_micros"] = 0
	doc["failure_cause"] = "none"
	doc["output_schema_version"] = 1
	doc["cost"] = map[string]any{"spent_micros_this_run": 0, "unknown_micros_this_run": 0, "reserved_micros_open": 0}
	if score >= 0 {
		doc["score_ppm"] = score
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode legacy artifact: %v", err)
	}
	return out
}

// artifactOf returns the bytes a result's artifact_manifest names, read from n.
func artifactOf(t *testing.T, n *Node, result *protocol.Event) []byte {
	t.Helper()
	hash, ok := protocol.ArtifactAddress(payloadString(result, "artifact_manifest"))
	if !ok {
		t.Fatalf("result has no artifact address")
	}
	raw, err := n.Index.ArtifactBytes(context.Background(), hash)
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	return raw
}

// verifyAs makes a fresh verifier node that has synced from source and verifies resultID.
func verifyAs(t *testing.T, source *Node, campaignID, resultID string) (string, error) {
	t.Helper()
	verifier := newTestNode(t)
	verifier.OperatorID = "operator-verifier"
	syncFrom(t, verifier, source)
	optIn(verifier, campaignID)
	return verifier.Verify(context.Background(), resultID)
}

// TestSchemaTwoResultReproducesByteForByte: the current format verifies on its exact bytes.
func TestSchemaTwoResultReproducesByteForByte(t *testing.T) {
	worker, cid, _, result := executedResult(t)
	verdict, err := verifyAs(t, worker, cid, result.EventID)
	if err != nil || verdict != "reproduced" {
		t.Fatalf("verify schema 2: verdict %q, err %v, want reproduced", verdict, err)
	}
}

// TestSchemaOneResultStillVerifiesWithItsOwnTimeout: a result written before the
// move still verifies, even though its hashed bytes declare a timeout the verifier
// does not use. The old echo of the declared timeout is no longer needed.
func TestSchemaOneResultStillVerifiesWithItsOwnTimeout(t *testing.T) {
	worker, cid, _, result := executedResult(t)
	raw := artifactOf(t, worker, result)
	legacy := withArtifact(t, worker, result, legacyArtifact(t, raw, 25, -1))
	verdict, err := verifyAs(t, worker, cid, legacy.EventID)
	if err != nil || verdict != "reproduced" {
		t.Fatalf("verify schema 1: verdict %q, err %v, want reproduced", verdict, err)
	}
}

// TestSchemaOneResultWithAWrongScoreIsDisputed: the reproducible fields still count.
func TestSchemaOneResultWithAWrongScoreIsDisputed(t *testing.T) {
	worker, cid, _, result := executedResult(t)
	raw := artifactOf(t, worker, result)
	wrong := withArtifact(t, worker, result, legacyArtifact(t, raw, 25, 1))
	verdict, err := verifyAs(t, worker, cid, wrong.EventID)
	if err != nil || verdict != "disputed" {
		t.Fatalf("verify wrong schema 1 score: verdict %q, err %v, want disputed", verdict, err)
	}
}

// TestTamperedSchemaTwoResultIsDisputed: a changed byte in the current format is not reproduced.
func TestTamperedSchemaTwoResultIsDisputed(t *testing.T) {
	worker, cid, _, result := executedResult(t)
	raw := artifactOf(t, worker, result)
	tampered := bytes.Replace(raw, []byte(`"total":20`), []byte(`"total":21`), 1)
	if bytes.Equal(tampered, raw) {
		t.Fatal("fixture artifact has no total field to tamper with")
	}
	bad := withArtifact(t, worker, result, tampered)
	verdict, err := verifyAs(t, worker, cid, bad.EventID)
	if err != nil || verdict != "disputed" {
		t.Fatalf("verify tampered schema 2: verdict %q, err %v, want disputed", verdict, err)
	}
}

// TestRunEnvironmentFactsAreNotInTheHashedResult: the worker's hashed bytes carry
// no timeout, cost or observed-cost field, so two runs with different timeouts
// would hash the same.
func TestRunEnvironmentFactsAreNotInTheHashedResult(t *testing.T) {
	worker, _, _, result := executedResult(t)
	raw := artifactOf(t, worker, result)
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, k := range []string{"timeout_s", "cost", "observed_cost_micros", "provider_version", "output_schema_version"} {
		if _, ok := doc[k]; ok {
			t.Fatalf("hashed result contains run-environment field %q", k)
		}
	}
}
