// SPDX-License-Identifier: Apache-2.0

package protocol_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/testkeys"
	"github.com/project-abundance/abundance/protocol"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// jsonUnmarshal decodes with json.Number so numeric literals keep their exact
// text, exactly as a node receiving an event over a transport would.
func jsonUnmarshal(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(v)
}

// baseEvent returns an unsigned event body that passes every Verify rule except
// the ones a test deliberately breaks. All tests use the TEST ONLY fixed key
// from internal/testkeys, which production code does not export.
func baseEvent() *protocol.Event {
	return &protocol.Event{
		Kind:       protocol.KindTaskClaim,
		NetworkID:  protocol.DefaultNetworkID,
		CampaignID: protocol.Ref(labelHex("campaign:test")),
		TaskID:     protocol.Ref(labelHex("task:test")),
		Parents:    []string{protocol.Ref(labelHex("parent-event:test"))},
		CreatedAt:  "2025-12-05T00:00:00Z",
		Payload:    map[string]any{"note": "hello", "tokens": int64(7)},
	}
}

func signTestEvent(t *testing.T, e *protocol.Event) *protocol.Event {
	t.Helper()
	_, priv, _ := testkeys.KeyPair()
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := protocol.Verify(signed); err != nil {
		t.Fatalf("Verify on a freshly signed event: %v", err)
	}
	return signed
}

func TestSignVerifyRoundtrip(t *testing.T) {
	_, priv, pubHex := testkeys.KeyPair()

	e := baseEvent()
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if signed.AuthorKey != pubHex {
		t.Fatalf("author_key = %s, want the signing public key %s", signed.AuthorKey, pubHex)
	}
	if !protocol.ValidID(signed.EventID) {
		t.Fatalf("event_id = %q, want %s plus %d lowercase hex characters", signed.EventID, protocol.IDPrefix, protocol.HashHexLen)
	}
	if len(signed.Signature) != 2*ed25519.SignatureSize {
		t.Fatalf("signature length = %d hex chars, want %d", len(signed.Signature), 2*ed25519.SignatureSize)
	}
	if err := protocol.Verify(signed); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	// The id is sha256:<hex SHA-256 of the canonical body>, which excludes
	// signature and event_id.
	body, err := signed.CanonicalBodyBytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := protocol.Ref(sha256Hex(body)); got != signed.EventID {
		t.Fatalf("event_id = %s, want sha256(canonical body) = %s", signed.EventID, got)
	}
	canonical, err := signed.Canonical()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(canonical, `{"author_key":"`) {
		t.Fatalf("canonical body must start with the sorted signed members, got %s", canonical)
	}
	if !strings.Contains(canonical, `"network_id":"`+protocol.DefaultNetworkID+`"`) {
		t.Fatalf("network_id is not part of the signed body: %s", canonical)
	}
	if !strings.Contains(canonical, `"created_at":"2025-12-05T00:00:00Z"`) {
		t.Fatalf("created_at is not part of the signed body: %s", canonical)
	}
	// The signed body is what the id hashes: it contains neither the id nor the
	// signature. The full canonical event, which is what events.jsonl writes,
	// contains both.
	if strings.Contains(string(body), signed.Signature) {
		t.Fatalf("signed body must not include the signature: %s", body)
	}
	if strings.Contains(string(body), signed.EventID) {
		t.Fatalf("signed body must not include the event id: %s", body)
	}
	if !strings.Contains(canonical, `"signature":"`+signed.Signature+`"`) {
		t.Fatalf("canonical event must include the signature: %s", canonical)
	}
	if !strings.Contains(canonical, `"event_id":"`+signed.EventID+`"`) {
		t.Fatalf("canonical event must include the event id: %s", canonical)
	}

	// Signing is deterministic: the same body and key always produce the same id
	// and signature, which is what makes event ids usable as content addresses.
	again, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatal(err)
	}
	if again.EventID != signed.EventID || again.Signature != signed.Signature {
		t.Fatal("Sign is not deterministic for the same event body")
	}

	// Signature input is domain separated by the protocol version.
	wantInput := protocol.ProtocolVersion + "\x00" + signed.EventID
	if string(protocol.SignatureInput(signed.EventID)) != wantInput {
		t.Fatalf("SignatureInput = %q, want %q", protocol.SignatureInput(signed.EventID), wantInput)
	}
	sig, err := hex.DecodeString(signed.Signature)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := hex.DecodeString(signed.AuthorKey)
	if !ed25519.Verify(pub, protocol.SignatureInput(signed.EventID), sig) {
		t.Fatal("ed25519.Verify fails on the signature input")
	}
	if ed25519.Verify(pub, []byte(signed.EventID), sig) {
		t.Fatal("signature must not verify without the protocol version prefix")
	}
}

func TestVerifyAcceptsEveryAllowedKind(t *testing.T) {
	for _, kind := range protocol.AllowedKinds {
		e := baseEvent()
		e.Kind = kind
		if kind == "campaign.create" {
			e.TaskID = ""
			e.Parents = nil
		}
		signed := signTestEvent(t, e)
		if signed.Kind != kind {
			t.Fatalf("kind changed during signing: %s -> %s", kind, signed.Kind)
		}
	}
	if len(protocol.AllowedKinds) != 6 {
		t.Fatalf("AllowedKinds = %v, want the six specified kinds", protocol.AllowedKinds)
	}
}

func TestVerifyRejectsUnknownKind(t *testing.T) {
	_, priv, pubHex := testkeys.KeyPair()
	for _, kind := range []string{"task.claim ", "Task.Claim", "", "result.submit.v2", "audit.log", "campaign.delete"} {
		e := baseEvent()
		e.Kind = kind
		e.AuthorKey = pubHex
		// Verify rejects the kind whatever the rest of the event looks like: unsigned,
		// and with a well-formed body.
		if err := protocol.Verify(e); !errors.Is(err, protocol.ErrKindNotAllowed) {
			t.Errorf("Verify(kind %q) = %v, want ErrKindNotAllowed", kind, err)
		}
		// Sign enforces the same vocabulary, so a client cannot sign an event its
		// node would refuse.
		if _, err := protocol.Sign(e, priv); !errors.Is(err, protocol.ErrKindNotAllowed) {
			t.Errorf("Sign(kind %q) = %v, want ErrKindNotAllowed", kind, err)
		}
	}
}

// TestVerifyRejectsTamperedPayload covers both shapes of a payload tamper: the
// stored event id no longer matches, and, if the id is recomputed, the signature
// no longer matches. A tampered payload can never verify.
func TestVerifyRejectsTamperedPayload(t *testing.T) {
	signed := signTestEvent(t, baseEvent())

	// Tamper the payload only: the event id is now inconsistent.
	e1 := *signed
	e1.Payload = map[string]any{"note": "tampered", "tokens": int64(7)}
	if err := protocol.Verify(&e1); !errors.Is(err, protocol.ErrEventIDMismatch) {
		t.Fatalf("tampered payload: got %v, want ErrEventIDMismatch", err)
	}

	// Tamper the payload and recompute the id: the signature no longer matches.
	e2 := *signed
	e2.Payload = map[string]any{"note": "hello", "tokens": int64(8)}
	id, err := protocol.EventID(&e2)
	if err != nil {
		t.Fatal(err)
	}
	if id == signed.EventID {
		t.Fatal("payload change did not change the event id")
	}
	e2.EventID = id
	err = protocol.Verify(&e2)
	if !errors.Is(err, protocol.ErrBadSignature) {
		t.Fatalf("tampered payload with recomputed id: got %v, want ErrBadSignature", err)
	}

	// Adding a payload key is a tamper too, even with the id recomputed.
	e3 := *signed
	e3.Payload["extra"] = "injected"
	e3.EventID, err = protocol.EventID(&e3)
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.Verify(&e3); !errors.Is(err, protocol.ErrBadSignature) {
		t.Fatalf("injected payload key: got %v, want ErrBadSignature", err)
	}
}

func TestVerifyRejectsTamperedSignature(t *testing.T) {
	signed := signTestEvent(t, baseEvent())

	// Flip one bit inside the signature: the id still matches, so the failure must
	// come from the signature check.
	sig, err := hex.DecodeString(signed.Signature)
	if err != nil {
		t.Fatal(err)
	}
	flipped := make([]byte, len(sig))
	copy(flipped, sig)
	flipped[0] ^= 0x01
	e := *signed
	e.Signature = hex.EncodeToString(flipped)
	if err := protocol.Verify(&e); !errors.Is(err, protocol.ErrBadSignature) {
		t.Fatalf("flipped signature byte: got %v, want ErrBadSignature", err)
	}

	// A signature from a different key does not verify either.
	otherPriv := ed25519.NewKeyFromSeed([]byte(strings.Repeat("\x03", 32)))
	foreign := ed25519.Sign(otherPriv, protocol.SignatureInput(signed.EventID))
	e = *signed
	e.Signature = hex.EncodeToString(foreign)
	if err := protocol.Verify(&e); !errors.Is(err, protocol.ErrBadSignature) {
		t.Fatalf("foreign signature: got %v, want ErrBadSignature", err)
	}

	// Malformed signatures are rejected with their own errors.
	for _, bad := range []struct {
		name string
		sig  string
		want error
	}{
		{"empty", "", protocol.ErrSignatureMissing},
		{"too short", "abcd", protocol.ErrSignatureTooLarge},
		{"non hex", strings.Repeat("z", 2*ed25519.SignatureSize), protocol.ErrInvalidHex},
	} {
		e := *signed
		e.Signature = bad.sig
		if err := protocol.Verify(&e); !errors.Is(err, bad.want) {
			t.Errorf("%s signature: got %v, want %v", bad.name, err, bad.want)
		}
	}

	// Signature hex case is not normative here: hex.DecodeString yields the same 64
	// bytes, so an uppercase signature still verifies. Only author_key is required
	// to be lowercase (see TestVerifyRejectsMalformedFields).
	upper := *signed
	upper.Signature = strings.ToUpper(signed.Signature)
	if err := protocol.Verify(&upper); err != nil {
		t.Errorf("uppercase signature: got %v, want acceptance", err)
	}
}

func TestVerifyRejectsTamperedIdentityFields(t *testing.T) {
	signed := signTestEvent(t, baseEvent())
	cases := []struct {
		name   string
		mutate func(e *protocol.Event)
	}{
		{"created_at", func(e *protocol.Event) { e.CreatedAt = "2025-12-05T00:00:01Z" }},
		{"campaign_id", func(e *protocol.Event) { e.CampaignID += "x" }},
		{"task_id", func(e *protocol.Event) { e.TaskID += "x" }},
		{"parents", func(e *protocol.Event) { e.Parents = []string{labelHex("other")} }},
		{"author key kept, payload retyped", func(e *protocol.Event) { e.Payload = map[string]any{"note": "hello"} }},
	}
	for _, c := range cases {
		e := *signed
		e.Payload = clonePayload(signed.Payload)
		c.mutate(&e)
		if err := protocol.Verify(&e); err == nil {
			t.Errorf("%s tamper: Verify succeeded, want an error", c.name)
		} else if !errors.Is(err, protocol.ErrEventIDMismatch) && !errors.Is(err, protocol.ErrMissingField) &&
			!errors.Is(err, protocol.ErrInvalidHex) {
			t.Errorf("%s tamper: got %v, want an identity/format error", c.name, err)
		}
	}
}

func TestSignRejectsAuthorMismatch(t *testing.T) {
	_, priv, pubHex := testkeys.KeyPair()
	e := baseEvent()
	e.AuthorKey = strings.Repeat("ab", 32)
	_, err := protocol.Sign(e, priv)
	if !errors.Is(err, protocol.ErrAuthorMismatch) {
		t.Fatalf("Sign with foreign author_key = %v, want ErrAuthorMismatch (key %s)", err, pubHex)
	}
}

func TestVerifyRejectsEventsSignedByAnotherKey(t *testing.T) {
	_, priv, _ := testkeys.KeyPair()
	otherPriv := ed25519.NewKeyFromSeed([]byte(strings.Repeat("\x02", 32)))
	otherPub := otherPriv.Public().(ed25519.PublicKey)

	// Signed with the test key but claiming the other node's author key.
	e := baseEvent()
	e.AuthorKey = hex.EncodeToString(otherPub)
	signed, err := protocol.Sign(e, priv)
	if !errors.Is(err, protocol.ErrAuthorMismatch) {
		t.Fatalf("Sign: got %v, want ErrAuthorMismatch", err)
	}

	// Signed by the other node, but with the author key rewritten to the test key:
	// the event id is intact, so only the signature check can fail.
	e = baseEvent()
	signed, err = protocol.Sign(e, otherPriv)
	if err != nil {
		t.Fatal(err)
	}
	_, _, testPubHex := testkeys.KeyPair()
	signed.AuthorKey = testPubHex
	signed.EventID, err = protocol.EventID(signed)
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.Verify(signed); !errors.Is(err, protocol.ErrBadSignature) {
		t.Fatalf("author key swap: got %v, want ErrBadSignature", err)
	}
}

func TestVerifyRejectsMalformedFields(t *testing.T) {
	_, priv, _ := testkeys.KeyPair()

	// signedThenVerify mutates the body, signs it, and expects Verify to reject it.
	signedThenVerify := func(mutate func(e *protocol.Event)) error {
		e := baseEvent()
		mutate(e)
		signed, err := protocol.Sign(e, priv)
		if err != nil {
			return err
		}
		return protocol.Verify(signed)
	}
	// rawVerify mutates an already signed event without re-signing it, for fields
	// Verify checks before it ever reaches the id and signature.
	rawVerify := func(mutate func(e *protocol.Event)) error {
		signed, err := protocol.Sign(baseEvent(), priv)
		if err != nil {
			return err
		}
		mutate(signed)
		return protocol.Verify(signed)
	}

	cases := []struct {
		name   string
		run    func(func(e *protocol.Event)) error
		mutate func(e *protocol.Event)
		want   error
	}{
		{"missing campaign_id", signedThenVerify, func(e *protocol.Event) { e.CampaignID = "" }, protocol.ErrMissingField},
		{"missing task_id for task.claim", signedThenVerify, func(e *protocol.Event) { e.TaskID = "" }, protocol.ErrMissingField},
		{"missing created_at", signedThenVerify, func(e *protocol.Event) { e.CreatedAt = "" }, protocol.ErrMissingField},
		{"created_at with a fractional second", signedThenVerify, func(e *protocol.Event) { e.CreatedAt = "2025-12-05T00:00:00.250Z" }, protocol.ErrInvalidTimestamp},
		{"created_at with a local offset", signedThenVerify, func(e *protocol.Event) { e.CreatedAt = "2025-12-05T00:00:00+02:00" }, protocol.ErrInvalidTimestamp},
		{"created_at before 1970", signedThenVerify, func(e *protocol.Event) { e.CreatedAt = "1969-12-31T23:59:59Z" }, protocol.ErrInvalidTimestamp},
		{"nil payload", signedThenVerify, func(e *protocol.Event) { e.Payload = nil }, protocol.ErrInvalidPayload},
		{"duplicate parents", signedThenVerify, func(e *protocol.Event) {
			p := protocol.Ref(labelHex("dup"))
			e.Parents = []string{p, p}
		}, protocol.ErrDuplicateParent},
		{"too many parents", signedThenVerify, func(e *protocol.Event) {
			e.Parents = make([]string, protocol.MaxParents+1)
			for i := range e.Parents {
				e.Parents[i] = protocol.Ref(labelHex("parent-" + string(rune('a'+i%26)) + string(rune('0'+i/26))))
			}
		}, protocol.ErrTooManyParents},
		{"float in payload rejected while canonicalizing", signedThenVerify, func(e *protocol.Event) { e.Payload["ratio"] = 0.75 }, protocol.ErrNonIntegerNumber},
		{"uppercase author key", rawVerify, func(e *protocol.Event) { e.AuthorKey = strings.ToUpper(e.AuthorKey) }, protocol.ErrInvalidHex},
		{"short author key", rawVerify, func(e *protocol.Event) { e.AuthorKey = "abcd" }, protocol.ErrInvalidHex},
		{"non hex parent", rawVerify, func(e *protocol.Event) { e.Parents = []string{"zz" + strings.Repeat("0", 62)} }, protocol.ErrInvalidHex},
		{"short parent", rawVerify, func(e *protocol.Event) { e.Parents = []string{"deadbeef"} }, protocol.ErrInvalidHex},
		{"uppercase parent", rawVerify, func(e *protocol.Event) { e.Parents = []string{strings.ToUpper(labelHex("p"))} }, protocol.ErrInvalidHex},
	}

	for _, c := range cases {
		err := c.run(c.mutate)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}

	if err := protocol.Verify(nil); !errors.Is(err, protocol.ErrMissingField) {
		t.Errorf("Verify(nil) = %v, want ErrMissingField", err)
	}
	if _, err := protocol.Sign(nil, priv); !errors.Is(err, protocol.ErrMissingField) {
		t.Errorf("Sign(nil) = %v, want ErrMissingField", err)
	}
}

func TestVerifyRejectsPayloadOver64KiB(t *testing.T) {
	_, priv, _ := testkeys.KeyPair()

	// Comfortably over the limit. Sign refuses to sign it, and an event that
	// arrives already signed with an oversized payload is refused by Verify.
	e := baseEvent()
	e.Payload = map[string]any{"blob": strings.Repeat("a", 70_000)}
	if _, err := protocol.Sign(e, priv); !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("Sign with a 70 KiB payload: got %v, want ErrPayloadTooLarge", err)
	}
	oversized := handSigned(t, e, priv)
	body, err := oversized.CanonicalBodyBytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= protocol.MaxPayloadCanonicalBytes {
		t.Fatalf("test setup: canonical body is only %d bytes", len(body))
	}
	err = protocol.Verify(oversized)
	if !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("70 KiB payload: got %v, want ErrPayloadTooLarge", err)
	}

	// Just over the limit: the check is on the canonical payload size, not on the
	// number of keys. The canonical form of {"blob":"..."} is the empty-blob form
	// plus the number of repeated characters, so the overhead is measured, not guessed.
	emptyForm, err := protocol.Canonical(map[string]any{"blob": ""})
	if err != nil {
		t.Fatal(err)
	}
	overhead := len(emptyForm)

	over := protocol.MaxPayloadCanonicalBytes + 1
	e = baseEvent()
	e.Payload = map[string]any{"blob": strings.Repeat("a", over-overhead)}
	canonicalPayload, err := protocol.Canonical(e.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonicalPayload) != over {
		t.Fatalf("canonical payload is %d bytes, want %d", len(canonicalPayload), over)
	}
	if _, err := protocol.Sign(e, priv); !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("Sign with a %d byte payload: got %v, want ErrPayloadTooLarge", over, err)
	}
	if err := protocol.Verify(handSigned(t, e, priv)); !errors.Is(err, protocol.ErrPayloadTooLarge) {
		t.Fatalf("payload of %d bytes: got %v, want ErrPayloadTooLarge", len(canonicalPayload), err)
	}

	// Exactly at the limit still verifies.
	e = baseEvent()
	e.Payload = map[string]any{"blob": strings.Repeat("a", protocol.MaxPayloadCanonicalBytes-overhead)}
	signed, err := protocol.Sign(e, priv)
	if err != nil {
		t.Fatal(err)
	}
	canonicalPayload, err = protocol.Canonical(signed.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonicalPayload) != protocol.MaxPayloadCanonicalBytes {
		t.Fatalf("canonical payload is %d bytes, want %d", len(canonicalPayload), protocol.MaxPayloadCanonicalBytes)
	}
	if err := protocol.Verify(signed); err != nil {
		t.Fatalf("payload of exactly %d canonical bytes must verify: %v", protocol.MaxPayloadCanonicalBytes, err)
	}
}

func TestSeenDetectsReplay(t *testing.T) {
	signed := signTestEvent(t, baseEvent())
	other := signTestEvent(t, func() *protocol.Event {
		e := baseEvent()
		e.Payload = map[string]any{"note": "different"}
		return e
	}())

	seen := protocol.NewSeen()
	if seen.Len() != 0 {
		t.Fatalf("new Seen set has %d entries", seen.Len())
	}

	// First observation of a valid event is accepted.
	if err := protocol.Verify(signed); err != nil {
		t.Fatal(err)
	}
	if err := seen.Observe(signed); err != nil {
		t.Fatalf("first Observe: %v", err)
	}
	if !seen.Has(signed.EventID) {
		t.Fatal("Has must report the observed event id")
	}

	// The same event, re-verified byte for byte, is a replay.
	dup := *signed
	if err := protocol.Verify(&dup); err != nil {
		t.Fatalf("re-verify of the duplicate: %v", err)
	}
	err := seen.Observe(&dup)
	if !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("second Observe: got %v, want ErrReplayedEvent", err)
	}

	// An event that only re-arrives through a different encoding of the same body
	// is still the same id, so it is still a replay.
	recomputed := *signed
	recomputed.EventID = ""
	if err := seen.Observe(&recomputed); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("Observe with the id recomputed: got %v, want ErrReplayedEvent", err)
	}

	// A distinct event id is not a replay.
	if err := seen.Observe(other); err != nil {
		t.Fatalf("Observe of a distinct event: %v", err)
	}
	if seen.Len() != 2 {
		t.Fatalf("Len = %d, want 2", seen.Len())
	}
	if !seen.Has(other.EventID) {
		t.Fatal("Has(other) = false")
	}

	// Separate Seen sets are independent: replay detection is per node/session.
	fresh := protocol.NewSeen()
	if err := fresh.Observe(signed); err != nil {
		t.Fatalf("fresh Observe: %v", err)
	}
	if err := seen.Observe(signed); !errors.Is(err, protocol.ErrReplayedEvent) {
		t.Fatalf("the original set must still reject the replay: %v", err)
	}

	if err := seen.Observe(nil); !errors.Is(err, protocol.ErrMissingField) {
		t.Fatalf("Observe(nil): got %v, want ErrMissingField", err)
	}
}

func TestCanonicalBodyStaysStableAcrossFieldShapes(t *testing.T) {
	// nil and empty parents/payload canonicalize identically, so an event decoded
	// from JSON cannot get a different id than the one its signer computed.
	withNil := baseEvent()
	withNil.Parents = nil
	withNil.Payload = nil

	explicit := baseEvent()
	explicit.Parents = []string{}
	explicit.Payload = map[string]any{}

	a, err := protocol.EventID(withNil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := protocol.EventID(explicit)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("nil and empty fields produce different ids: %s vs %s", a, b)
	}

	// An event decoded from JSON re-verifies when the same key signs it, which is
	// what a node receiving an event over any transport must be able to do.
	_, priv, _ := testkeys.KeyPair()
	signed, err := protocol.Sign(baseEvent(), priv)
	if err != nil {
		t.Fatal(err)
	}
	body, err := signed.CanonicalBodyBytes()
	if err != nil {
		t.Fatal(err)
	}
	decoded := &protocol.Event{}
	// Decoding the canonical body back into an Event keeps every signed field.
	if err := jsonUnmarshal(body, decoded); err != nil {
		t.Fatal(err)
	}
	decoded.Signature = signed.Signature
	decoded.EventID = signed.EventID
	if err := protocol.Verify(decoded); err != nil {
		t.Fatalf("Verify of the round-tripped event: %v", err)
	}
	if decoded.EventID != signed.EventID {
		t.Fatalf("id changed across a canonical round trip: %s vs %s", decoded.EventID, signed.EventID)
	}
}

// handSigned signs an event without Sign's validation, so a rule that Sign and
// Verify must both enforce can still be checked against Verify alone.
func handSigned(t *testing.T, e *protocol.Event, priv ed25519.PrivateKey) *protocol.Event {
	t.Helper()
	out := *e
	out.AuthorKey = hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	out.Payload = clonePayload(e.Payload)
	out.Parents = append([]string(nil), e.Parents...)
	id, err := protocol.EventID(&out)
	if err != nil {
		t.Fatalf("EventID: %v", err)
	}
	out.EventID = id
	out.Signature = hex.EncodeToString(ed25519.Sign(priv, protocol.SignatureInput(id)))
	return &out
}

func clonePayload(p map[string]any) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		out[k] = v
	}
	return out
}
