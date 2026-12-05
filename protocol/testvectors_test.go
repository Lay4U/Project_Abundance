// SPDX-License-Identifier: Apache-2.0

package protocol_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

// vectorsPath and fixturePath are relative to the protocol package directory,
// which is the working directory of a go test run in that package.
const (
	vectorsPath = "testvectors/vectors.json"
	fixturePath = "testvectors/signed_event.json"
)

// sourceVectors is the single source of truth for the canonical test vectors. The
// canonical text and SHA-256 digest are derived from it, never hand-written.
var sourceVectors = []struct {
	name    string
	comment string
	input   string
}{
	{
		name:    "key_order_utf16",
		comment: "Object keys sort by UTF-16 code unit, not by UTF-8 byte: U+1F600 (surrogate pair D83D DE00) sorts before U+FFFF but after U+007E.",
		input:   `{"~":1,"a":2,"B":3,"_":4,"\ud83d\ude00":5,"\uffff":6,"":7,"a ":8,"A":9}`,
	},
	{
		name:    "string_escaping",
		comment: `Minimal RFC 8785 escaping: quote and reverse solidus, \b \f \n \r \t shortcuts, other C0 controls as lowercase \u00xx, no escaping of solidus, U+2028, U+2029 or U+00AD.`,
		input:   `["\"","\\","\/","\u0000","\u0001","\u001f","\u007f","\b","\f","\n","\r","\t","\u2028","\u2029","\u00ad","\u65e5\u672c\u8a9e","\ud83d\ude00"]`,
	},
	{
		name:    "integers_exact",
		comment: `Only integers are accepted. -0 canonicalizes to 0, an arbitrary precision integer literal is preserved, and true/false/null are lowercase literals.`,
		input:   `{"big":10000000000000000000000,"neg":-9223372036854775808,"zero":-0,"list":[1,2,3],"t":true,"f":false,"n":null}`,
	},
	{
		name:    "nested_and_empty",
		comment: "No insignificant whitespace; empty object and empty array stay literal; nesting is ordered independently at every level.",
		input:   `{"b":{},"a":[[],[1,{"z":1,"a":2}]],"c":"\u65e5\u672c\u8a9e"," ":1,"d":[]}`,
	},
}

type vectorDoc struct {
	Protocol   string   `json:"protocol"`
	TestOnly   bool     `json:"test_only"`
	Note       string   `json:"note"`
	NumberNote string   `json:"number_limitation"`
	Vectors    []vector `json:"vectors"`
}

type vector struct {
	Name      string          `json:"name"`
	Comment   string          `json:"comment"`
	Input     json.RawMessage `json:"input"`
	Canonical string          `json:"canonical"`
	SHA256    string          `json:"sha256"`
}

func decodeNumbered(raw string) (any, error) {
	var v any
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// TestGenerateCanonicalTestVectors rewrites testvectors/vectors.json. Run with
// ABUNDANCE_UPDATE_VECTORS=1 when a vector is added or the canonicalizer changes.
func TestGenerateCanonicalTestVectors(t *testing.T) {
	if os.Getenv("ABUNDANCE_UPDATE_VECTORS") == "" {
		t.Skip("set ABUNDANCE_UPDATE_VECTORS=1 to regenerate test vectors")
	}
	doc := vectorDoc{
		Protocol:   protocol.ProtocolVersion,
		TestOnly:   true,
		Note:       "Generated from protocol/testvectors_test.go sourceVectors. The canonical text and sha256 columns are computed by protocol.Canonical, never edited by hand.",
		NumberNote: "RFC 8785 float numbers are out of scope for these vectors: this implementation accepts integers only and rejects non-integer floats, so the official RFC 8785 number and float test cases are intentionally not reproduced here.",
	}
	for _, sv := range sourceVectors {
		v, err := decodeNumbered(sv.input)
		if err != nil {
			t.Fatalf("%s: decode input: %v", sv.name, err)
		}
		canonical, err := protocol.Canonical(v)
		if err != nil {
			t.Fatalf("%s: canonical: %v", sv.name, err)
		}
		sum := sha256.Sum256([]byte(canonical))
		doc.Vectors = append(doc.Vectors, vector{
			Name:      sv.name,
			Comment:   sv.comment,
			Input:     json.RawMessage(sv.input),
			Canonical: canonical,
			SHA256:    hex.EncodeToString(sum[:]),
		})
	}

	if err := os.MkdirAll(filepath.Dir(vectorsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vectorsPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s with %d vectors", vectorsPath, len(doc.Vectors))
}

// TestCanonicalTestVectors checks the committed vectors against the implementation.
func TestCanonicalTestVectors(t *testing.T) {
	raw, err := os.ReadFile(vectorsPath)
	if err != nil {
		t.Fatalf("read %s: %v", vectorsPath, err)
	}
	var doc vectorDoc
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		t.Fatalf("parse %s: %v", vectorsPath, err)
	}
	if doc.Protocol != protocol.ProtocolVersion {
		t.Fatalf("vector protocol = %q, want %q", doc.Protocol, protocol.ProtocolVersion)
	}
	if len(doc.Vectors) < 3 {
		t.Fatalf("need at least 3 vectors, got %d", len(doc.Vectors))
	}

	for _, v := range doc.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			decoded, err := decodeNumbered(string(v.Input))
			if err != nil {
				t.Fatalf("decode input: %v", err)
			}
			got, err := protocol.Canonical(decoded)
			if err != nil {
				t.Fatalf("Canonical: %v", err)
			}
			if got != v.Canonical {
				t.Fatalf("canonical mismatch\n got %s\nwant %s", got, v.Canonical)
			}
			sum := sha256.Sum256([]byte(got))
			if hex.EncodeToString(sum[:]) != v.SHA256 {
				t.Fatalf("sha256 mismatch\n got %s\nwant %s", hex.EncodeToString(sum[:]), v.SHA256)
			}
			// The canonical text must contain no insignificant whitespace outside strings.
			if compact, err := compactCheck(got); err != nil || !compact {
				t.Fatalf("canonical text is not whitespace-free: %v", err)
			}
		})
	}
}

func compactCheck(s string) (bool, error) {
	inString := false
	escaped := false
	for _, r := range s {
		if escaped {
			escaped = false
			continue
		}
		if inString {
			if r == '\\' {
				escaped = true
			} else if r == '"' {
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case ' ', '\t', '\n', '\r':
			return false, fmt.Errorf("found %q at offset outside a string", r)
		}
	}
	return !inString, nil
}

type fixtureDoc struct {
	Protocol          string          `json:"protocol"`
	TestOnly          bool            `json:"test_only"`
	Note              string          `json:"note"`
	KeySeedHex        string          `json:"key_seed_hex"`
	AuthorKey         string          `json:"author_key"`
	CanonicalEvent    string          `json:"canonical_event"`
	EventID           string          `json:"event_id"`
	SignatureInputHex string          `json:"signature_input_hex"`
	Signature         string          `json:"signature"`
	Event             *protocol.Event `json:"event"`
}

// TestGenerateSignedEventFixture rewrites testvectors/signed_event.json using the
// fixed TEST ONLY key (seed = 32 bytes of 0x01).
func TestGenerateSignedEventFixture(t *testing.T) {
	if os.Getenv("ABUNDANCE_UPDATE_VECTORS") == "" {
		t.Skip("set ABUNDANCE_UPDATE_VECTORS=1 to regenerate the signed event fixture")
	}
	_, priv, pubHex := testkeys.KeyPair()

	ev := &protocol.Event{
		Kind:       protocol.KindResultSubmitted,
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: protocol.Ref(labelHex("campaign:open-small-inference-benchmark-v1")),
		TaskID:     protocol.Ref(labelHex("task:cpu-baseline-token-throughput")),
		Parents:    []string{protocol.Ref(labelHex("task-event:cpu-baseline-token-throughput"))},
		CreatedAt:  protocol.Timestamp(time.Unix(1764892800, 0).UTC()), // 2025-12-05T00:00:00Z, fixed for reproducibility
		Payload: map[string]any{
			"attempt_id":        "attempt-0001",
			"status":            "failed",
			"failure_code":      "TIMEOUT",
			"artifact_manifest": "sha256:" + labelHex("artifact:attempt-0001-log"),
			"tokens_used":       int64(0),
			"cost_micro_usd":    int64(0),
			"duration_ms":       int64(300000),
			"notes":             "fixture only: synthetic failure result, no real measurement",
		},
	}
	signed, err := protocol.Sign(ev, priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := protocol.Verify(signed); err != nil {
		t.Fatalf("Verify on the generated fixture: %v", err)
	}
	canonical, err := signed.Canonical()
	if err != nil {
		t.Fatal(err)
	}

	doc := fixtureDoc{
		Protocol:          protocol.ProtocolVersion,
		TestOnly:          true,
		Note:              "TEST ONLY. Ed25519 private key seed is 32 bytes of 0x01 and is published here; never use this key outside tests. Signature is hex Ed25519 over UTF-8 bytes of \"abundance/0.3\" + 0x00 + event_id.",
		KeySeedHex:        hex.EncodeToString(testkeys.Seed),
		AuthorKey:         pubHex,
		CanonicalEvent:    canonical,
		EventID:           signed.EventID,
		SignatureInputHex: hex.EncodeToString(protocol.SignatureInput(signed.EventID)),
		Signature:         signed.Signature,
		Event:             signed,
	}

	if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixturePath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s event_id=%s", fixturePath, signed.EventID)
}

// TestSignedEventFixture verifies the committed fixture independently of the key:
// identity, canonical form, and signature must all still check out.
func TestSignedEventFixture(t *testing.T) {
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", fixturePath, err)
	}
	var doc fixtureDoc
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		t.Fatalf("parse %s: %v", fixturePath, err)
	}

	if !doc.TestOnly {
		t.Fatal("fixture must be marked test_only")
	}
	if doc.KeySeedHex != hex.EncodeToString(testkeys.Seed) {
		t.Fatalf("key seed = %s, want 32 bytes of 0x01", doc.KeySeedHex)
	}
	pub, _, pubHex := testkeys.KeyPair()
	if doc.AuthorKey != pubHex {
		t.Fatalf("author_key = %s, want %s", doc.AuthorKey, pubHex)
	}
	if doc.Protocol != protocol.ProtocolVersion {
		t.Fatalf("protocol = %q", doc.Protocol)
	}

	if err := protocol.Verify(doc.Event); err != nil {
		t.Fatalf("Verify(fixture event): %v", err)
	}
	canonical, err := doc.Event.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if canonical != doc.CanonicalEvent {
		t.Fatalf("canonical_event mismatch\n got %s\nwant %s", canonical, doc.CanonicalEvent)
	}
	if doc.Event.EventID != doc.EventID {
		t.Fatalf("event_id mismatch: %s vs %s", doc.Event.EventID, doc.EventID)
	}
	id, err := protocol.EventID(doc.Event)
	if err != nil {
		t.Fatal(err)
	}
	if id != doc.EventID {
		t.Fatalf("recomputed event_id %s != %s", id, doc.EventID)
	}
	if hex.EncodeToString(protocol.SignatureInput(doc.EventID)) != doc.SignatureInputHex {
		t.Fatal("signature_input_hex does not match protocol.SignatureInput")
	}
	sig, err := hex.DecodeString(doc.Signature)
	if err != nil {
		t.Fatalf("signature hex: %v", err)
	}
	if !ed25519.Verify(pub, protocol.SignatureInput(doc.EventID), sig) {
		t.Fatal("ed25519.Verify failed for the fixture")
	}
	if doc.Event.Signature != doc.Signature {
		t.Fatal("event.signature does not match top-level signature")
	}
}

func labelHex(label string) string {
	sum := sha256.Sum256([]byte(label))
	return hex.EncodeToString(sum[:])
}
