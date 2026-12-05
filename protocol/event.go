// SPDX-License-Identifier: Apache-2.0

package protocol

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ProtocolVersion is the fixed signature domain separator. It is bound to every
// signature: SignatureInput = ProtocolVersion + 0x00 + event_id. Because the
// protocol version is part of what is signed, the "protocol" member of the
// §5.2 event example is not duplicated inside the canonical body.
const ProtocolVersion = "abundance/0.3"

// DefaultNetworkID is the network namespace of the public reference deployment.
// §5.2 writes network_id as an explicit event member, so it is part of the
// signed body: Verify refuses an event without it, and an event signed for one
// network can never be replayed into another unnoticed.
const DefaultNetworkID = "abundance-public-v1"

// IDPrefix marks every event-family identifier as a SHA-256 reference, exactly
// as the §5.2 example writes "campaign_id": "sha256:<campaign-manifest>".
// Artifact content addresses stored in the CAS stay bare lowercase hex.
const IDPrefix = "sha256:"

// Kind is the event kind vocabulary. §5.2 names result.submitted, §5.3 names
// artifact.retracted, and §6.1-§6.3 name campaign and task creation, claims and
// verification reports. These are the only kinds the protocol accepts, spelled
// exactly as the documents spell them: the P0-a names result.submit and retract
// are gone, so a node never has to guess which of two spellings a peer meant.
const (
	KindCampaignCreate    = "campaign.create"
	KindTaskCreate        = "task.create"
	KindTaskClaim         = "task.claim"
	KindResultSubmitted   = "result.submitted"
	KindVerifyReport      = "verify.report"
	KindArtifactRetracted = "artifact.retracted"
)

// AllowedKinds lists the event kinds the protocol accepts.
var AllowedKinds = []string{
	KindCampaignCreate,
	KindTaskCreate,
	KindTaskClaim,
	KindResultSubmitted,
	KindVerifyReport,
	KindArtifactRetracted,
}

// Limits. The payload cap is measured on the canonical payload object only, so
// the envelope (ids, keys, signature) is not part of the 64 KiB measurement.
const (
	MaxPayloadCanonicalBytes = 64 * 1024 // payload must stay under 64 KiB canonicalized
	MaxParents               = 128       // parents <= 128
)

// SignatureHexLen is the hex length of an Ed25519 signature.
const SignatureHexLen = ed25519.SignatureSize * 2

// ArtifactPayloadKeys are the payload keys whose values the protocol treats as
// artifact references: a string value is one reference, an array value is a list
// of them. §5.2 keeps the payload body open, so this fixed list is the one
// convention every layer uses to know which payload members point at the CAS;
// a reference written under any other key is invisible and must be linked
// explicitly. A reference is accepted in either spelling §5.2 and a CAS use,
// "sha256:<hex>" or bare hex, and is normalized to bare hex by ArtifactAddress.
// The list lives in protocol so the index, the exporter and the derived state
// machine cannot disagree about what counts as a reference.
var ArtifactPayloadKeys = []string{
	"artifact_sha256",
	"artifact_hashes",
	"artifact_manifest",
	"input_sha256",
	"code_sha256",
	"verifier_policy_sha256",
}

// Errors returned by Sign, Verify, EventID and CanonicalBodyBytes.
var (
	ErrKindNotAllowed = errors.New("protocol: event kind is not in the allowed vocabulary")
	ErrMissingField   = errors.New("protocol: required event field is missing")
	// ErrInvalidHex is returned for a value that must be 64 lowercase hex
	// characters (author_key) and for the digest part of a reference.
	ErrInvalidHex = errors.New("protocol: value is not 64 lowercase hex characters")
	// ErrInvalidRef wraps ErrInvalidHex: campaign_id, task_id, parents and
	// event_id must be "sha256:" plus 64 lowercase hex characters (§5.2).
	ErrInvalidRef = fmt.Errorf("%w: not a sha256:<64 lowercase hex> reference", ErrInvalidHex)
	// ErrInvalidNetworkID is returned for a network_id outside the namespace grammar.
	ErrInvalidNetworkID = errors.New("protocol: network_id is not a valid network identifier")
	// ErrInvalidTimestamp is returned for a created_at that is not a UTC
	// timestamp with a 1 second resolution, or that is before 1970.
	ErrInvalidTimestamp = errors.New("protocol: created_at is not a UTC timestamp with a 1 second resolution")
	ErrInvalidPayload   = errors.New("protocol: payload is not a JSON object")
	ErrDuplicateParent  = errors.New("protocol: event lists the same parent twice")
	ErrTooManyParents   = errors.New("protocol: event has more than 128 parents")
	ErrPayloadTooLarge  = errors.New("protocol: canonical payload is larger than 64 KiB")
	ErrEventIDMismatch  = errors.New("protocol: event_id does not match the canonical payload")
	// ErrBadSignature is the signature-verification failure. ErrSignatureMismatch
	// is its specific form: the bytes decode but do not verify.
	ErrBadSignature      = errors.New("protocol: signature does not verify against author_key")
	ErrSignatureMismatch = fmt.Errorf("%w: the signature bytes do not match", ErrBadSignature)
	ErrSignatureMissing  = errors.New("protocol: signature is missing")
	ErrSignatureTooLarge = errors.New("protocol: signature is not 128 hex characters")
	// ErrAuthorMismatch is returned by Sign when the event already claims an
	// author key that is not the public half of the private key being used.
	ErrAuthorMismatch = errors.New("protocol: author_key does not match the signing private key")
	// ErrReplayedEvent is returned by a replay detector for an event id it has
	// already observed.
	ErrReplayedEvent = errors.New("protocol: event id was already observed")
)

var (
	networkIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	timestampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)
)

// Event is the §5.2 event envelope. Every member except EventID and Signature
// is part of the signed body.
type Event struct {
	Kind string `json:"kind"`
	// NetworkID names the network the event belongs to. It is signed, so two
	// networks can never accept each other's events.
	NetworkID string `json:"network_id"`
	// AuthorKey is the hex-encoded 32-byte Ed25519 public key of the author.
	// Only the key is signed: there is no separate identity registry (§5.1).
	AuthorKey  string   `json:"author_key"`
	CampaignID string   `json:"campaign_id"`
	TaskID     string   `json:"task_id,omitempty"`
	Parents    []string `json:"parents"`
	// CreatedAt is the author's claimed creation time in the one format the
	// protocol accepts (see Timestamp). It is signed, but it is still
	// untrusted metadata: causality and local ingestion order decide (§5.2).
	CreatedAt string         `json:"created_at"`
	Payload   map[string]any `json:"payload"`

	// EventID is sha256:<hex of the canonical body>.
	EventID string `json:"event_id"`
	// Signature is hex Ed25519 over SignatureInput(EventID).
	Signature string `json:"signature"`
}

// Timestamp renders t in the §5.2 format: RFC 3339 in UTC with a 1 second
// resolution and a literal trailing Z.
func Timestamp(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

// ParseTimestamp parses the §5.2 timestamp format. Anything else, including an
// offset ("+09:00"), a fractional second, or a non-UTC form, is rejected.
func ParseTimestamp(s string) (time.Time, error) {
	if !timestampPattern.MatchString(s) {
		return time.Time{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, s)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: %q", ErrInvalidTimestamp, s)
	}
	if t.Before(time.Unix(0, 0).UTC()) {
		return time.Time{}, fmt.Errorf("%w: %q is before 1970", ErrInvalidTimestamp, s)
	}
	return t.UTC(), nil
}

// Ref renders a content address as the identifier form §5.2 uses.
func Ref(hexStr string) string {
	if strings.HasPrefix(hexStr, IDPrefix) {
		return hexStr
	}
	return IDPrefix + hexStr
}

// ContentAddress strips the sha256: prefix from an identifier and returns the
// bare lowercase hex, which is the form a CAS address uses.
func ContentAddress(id string) string {
	return strings.TrimPrefix(id, IDPrefix)
}

// ArtifactAddress normalizes an artifact reference into the bare lowercase hex
// the CAS stores. §5.2 writes a reference as "sha256:<hex>" while an artifact is
// addressed by its own hex digest, so a payload may spell the same reference
// either way and both spellings mean the same bytes. Anything else — a bare
// word, uppercase hex, a prefix with the wrong number of digits — is not a
// reference and reports false instead of being guessed into one.
func ArtifactAddress(s string) (string, bool) {
	if IsLowerHex(s) {
		return s, true
	}
	if ValidID(s) {
		return strings.TrimPrefix(s, IDPrefix), true
	}
	return "", false
}

// ValidID reports whether s is "sha256:" followed by 64 lowercase hex
// characters, the shape of event_id, parents, campaign_id and task_id.
func ValidID(s string) bool {
	if !strings.HasPrefix(s, IDPrefix) {
		return false
	}
	return IsLowerHex(strings.TrimPrefix(s, IDPrefix))
}

// IsLowerHex reports whether s is exactly 64 lowercase hex characters, the
// shape of a SHA-256 content address and of an Ed25519 public key.
func IsLowerHex(s string) bool {
	if len(s) != HashHexLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') {
			continue
		}
		return false
	}
	return true
}

// KindAllowed reports whether kind is in the §5.2-§6.3 vocabulary.
func KindAllowed(kind string) bool {
	for _, k := range AllowedKinds {
		if k == kind {
			return true
		}
	}
	return false
}

// CanonicalBody returns the signed body members as a map, with nil parents and
// nil payload normalised to empty containers so a body decoded from JSON hashes
// exactly like the body its signer built in Go.
func (e *Event) CanonicalBody() map[string]any {
	if e == nil {
		return map[string]any{}
	}
	parents := e.Parents
	if parents == nil {
		parents = []string{}
	}
	payload := e.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return map[string]any{
		"kind":        e.Kind,
		"network_id":  e.NetworkID,
		"author_key":  e.AuthorKey,
		"campaign_id": e.CampaignID,
		"task_id":     e.TaskID,
		"parents":     parents,
		"created_at":  e.CreatedAt,
		"payload":     payload,
	}
}

// CanonicalBodyBytes returns the RFC 8785 canonical JSON of the signed body.
// The event id and the signature are excluded by construction, because the id
// is the hash of exactly these bytes.
func (e *Event) CanonicalBodyBytes() ([]byte, error) {
	s, err := Canonical(e.CanonicalBody())
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// Canonical returns the canonical JSON of the full event, event id and signature
// included. This is the form events.jsonl writes and a manifest hashes.
func (e *Event) Canonical() (string, error) {
	if e == nil {
		return "", ErrMissingField
	}
	body := e.CanonicalBody()
	if err := canonicalPayloadOf(body); err != nil {
		return "", err
	}
	body["event_id"] = e.EventID
	body["signature"] = e.Signature
	return Canonical(body)
}

// canonicalPayloadOf re-decodes the payload in place with json.Number, so a
// payload built from Go types and a payload read back from canonical JSON
// re-encode identically.
func canonicalPayloadOf(body map[string]any) error {
	raw, err := Canonical(body["payload"])
	if err != nil {
		return err
	}
	var payload any
	if err := decodeNumbered(raw, &payload); err != nil {
		return err
	}
	body["payload"] = payload
	return nil
}

// EventID returns sha256:<hex SHA-256 of CanonicalBodyBytes>.
func EventID(e *Event) (string, error) {
	body, err := e.CanonicalBodyBytes()
	if err != nil {
		return "", err
	}
	return IDPrefix + HashHex(body), nil
}

// SignatureInput returns the exact bytes that are signed: the protocol version,
// one NUL separator, and the event id, UTF-8 encoded.
func SignatureInput(eventID string) []byte {
	return []byte(ProtocolVersion + "\x00" + eventID)
}

// Validate checks the §5.2 field rules, the kind vocabulary, the payload size
// limit and the parent limit, without looking at the id or the signature. Sign
// runs it before it signs, so no client can sign an event its own node's Verify
// would refuse.
func Validate(e *Event) error {
	if e == nil {
		return ErrMissingField
	}
	if !KindAllowed(e.Kind) {
		// An empty kind is not in the vocabulary either, so it is reported with the
		// same error as any other unknown kind.
		return fmt.Errorf("%w: %q", ErrKindNotAllowed, e.Kind)
	}
	if e.NetworkID == "" {
		return fmt.Errorf("%w: network_id", ErrMissingField)
	}
	if !networkIDPattern.MatchString(e.NetworkID) {
		return fmt.Errorf("%w: %q", ErrInvalidNetworkID, e.NetworkID)
	}
	if e.AuthorKey == "" {
		return fmt.Errorf("%w: author_key", ErrMissingField)
	}
	if !IsLowerHex(e.AuthorKey) {
		return fmt.Errorf("%w: author_key %q", ErrInvalidHex, e.AuthorKey)
	}
	if e.CampaignID == "" {
		return fmt.Errorf("%w: campaign_id", ErrMissingField)
	}
	if !ValidID(e.CampaignID) {
		return fmt.Errorf("%w: campaign_id %q", ErrInvalidRef, e.CampaignID)
	}
	// task_id is required for every kind except campaign.create (§6.1).
	if e.TaskID == "" {
		if e.Kind != KindCampaignCreate {
			return fmt.Errorf("%w: task_id", ErrMissingField)
		}
	} else if !ValidID(e.TaskID) {
		return fmt.Errorf("%w: task_id %q", ErrInvalidRef, e.TaskID)
	}
	if e.CreatedAt == "" {
		return fmt.Errorf("%w: created_at", ErrMissingField)
	}
	if _, err := ParseTimestamp(e.CreatedAt); err != nil {
		return err
	}
	if len(e.Parents) > MaxParents {
		return fmt.Errorf("%w: %d", ErrTooManyParents, len(e.Parents))
	}
	seenParent := make(map[string]struct{}, len(e.Parents))
	for i, p := range e.Parents {
		if p == "" {
			return fmt.Errorf("%w: parents[%d]", ErrMissingField, i)
		}
		if !ValidID(p) {
			return fmt.Errorf("%w: parents[%d] = %q", ErrInvalidRef, i, p)
		}
		if _, dup := seenParent[p]; dup {
			return fmt.Errorf("%w: parents[%d] = %q", ErrDuplicateParent, i, p)
		}
		seenParent[p] = struct{}{}
	}
	if _, err := e.CanonicalBodyBytes(); err != nil {
		return err
	}
	payload, err := Canonical(e.Payload)
	if err != nil {
		return err
	}
	if len(payload) > MaxPayloadCanonicalBytes {
		return fmt.Errorf("%w: %d bytes", ErrPayloadTooLarge, len(payload))
	}
	return nil
}

// Sign fills AuthorKey from priv, computes the event id and the signature, and
// returns the signed event. It enforces exactly the limits Verify enforces, and
// it refuses an AuthorKey that does not belong to priv, so a client cannot sign
// an event its node would reject or mis-attribute.
func Sign(e *Event, priv ed25519.PrivateKey) (*Event, error) {
	if e == nil {
		return nil, ErrMissingField
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("protocol: private key must be %d bytes", ed25519.PrivateKeySize)
	}

	pubHex := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	if e.AuthorKey != "" && e.AuthorKey != pubHex {
		return nil, fmt.Errorf("%w: event claims %s, key is %s", ErrAuthorMismatch, e.AuthorKey, pubHex)
	}
	if e.Payload == nil {
		return nil, fmt.Errorf("%w: payload", ErrInvalidPayload)
	}

	signed := *e
	signed.AuthorKey = pubHex
	signed.Parents = append([]string(nil), e.Parents...)
	signed.Payload = copyPayload(e.Payload)

	if err := Validate(&signed); err != nil {
		return nil, err
	}

	var err error
	signed.EventID, err = EventID(&signed)
	if err != nil {
		return nil, err
	}
	signed.Signature = hex.EncodeToString(ed25519.Sign(priv, SignatureInput(signed.EventID)))
	return &signed, nil
}

// Verify checks the §5.2 field rules, recomputes the event id, and checks the
// Ed25519 signature over SignatureInput. An event that does not pass here is
// never stored.
func Verify(e *Event) error {
	if e == nil {
		return ErrMissingField
	}
	if err := Validate(e); err != nil {
		return err
	}
	if e.EventID == "" {
		return fmt.Errorf("%w: event_id", ErrMissingField)
	}
	if !ValidID(e.EventID) {
		return fmt.Errorf("%w: event_id %q", ErrInvalidRef, e.EventID)
	}
	if e.Signature == "" {
		return fmt.Errorf("%w: signature", ErrSignatureMissing)
	}
	if len(e.Signature) != SignatureHexLen {
		return fmt.Errorf("%w: %d hex characters", ErrSignatureTooLarge, len(e.Signature))
	}
	want, err := EventID(e)
	if err != nil {
		return err
	}
	if want != e.EventID {
		return fmt.Errorf("%w: computed %s, recorded %s", ErrEventIDMismatch, want, e.EventID)
	}
	pub, err := hex.DecodeString(e.AuthorKey)
	if err != nil {
		return fmt.Errorf("%w: author_key: %v", ErrInvalidHex, err)
	}
	sig, err := hex.DecodeString(e.Signature)
	if err != nil {
		return fmt.Errorf("%w: signature: %v", ErrInvalidHex, err)
	}
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: key or signature has the wrong length", ErrBadSignature)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), SignatureInput(e.EventID), sig) {
		return fmt.Errorf("%w: event %s", ErrSignatureMismatch, e.EventID)
	}
	return nil
}

// copyPayload makes a shallow copy so a signed event cannot be changed through
// the caller's map after the id was computed.
func copyPayload(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Seen is a process-local replay detector: Observe reports ErrReplayedEvent for
// any event id it has already seen. It is the in-memory form; internal/store
// provides the durable form over the events table.
type Seen struct {
	ids map[string]struct{}
}

// NewSeen returns an empty replay detector.
func NewSeen() *Seen { return &Seen{ids: make(map[string]struct{})} }

// Observe records the event id and returns ErrReplayedEvent when it was already
// recorded. The id is recomputed from the body when the event does not carry
// one, so an event that only re-arrives through a different encoding is still a
// replay. The signature is not checked here; call Verify for that.
func (s *Seen) Observe(e *Event) error {
	if e == nil {
		return ErrMissingField
	}
	if s.ids == nil {
		s.ids = make(map[string]struct{})
	}
	id := e.EventID
	if id == "" {
		computed, err := EventID(e)
		if err != nil {
			return err
		}
		id = computed
	}
	if _, seen := s.ids[id]; seen {
		return fmt.Errorf("%w: %s", ErrReplayedEvent, id)
	}
	s.ids[id] = struct{}{}
	return nil
}

// Has reports whether the event id was already observed.
func (s *Seen) Has(eventID string) bool {
	_, ok := s.ids[eventID]
	return ok
}

// Len returns the number of distinct event ids observed.
func (s *Seen) Len() int { return len(s.ids) }

// decodeNumbered decodes JSON with json.Number so an already canonical number
// survives re-encoding.
func decodeNumbered(raw string, out *any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	return dec.Decode(out)
}
