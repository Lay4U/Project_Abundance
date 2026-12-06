// SPDX-License-Identifier: Apache-2.0

// Package export writes one campaign as a portable, self-verifying directory
// bundle and imports such a bundle back into a node's index and CAS.
//
// Bundle layout (DEVELOPMENT.md §5.2, §10 CLI export, acceptance test A06):
//
//	<dir>/manifest.json      sha256 + size of every other file, event id list,
//	                         artifact hash list, optional author key + signature
//	<dir>/events.jsonl       one canonical JSON event per line, sorted by event id
//	<dir>/artifacts/<hash>   the artifact bytes, file name == sha256 of content
//
// The bundle contains no absolute paths, no local node state and no timestamps,
// so two nodes holding the same campaign produce byte-identical bundles (the
// manifest differs only if the exporting keys differ).
package export

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// BundleFormat identifies the bundle layout this package writes and reads.
const BundleFormat = "abundance-export/1"

// ManifestFile, EventsFile and ArtifactsDir are the bundle member names.
const (
	ManifestFile = "manifest.json"
	EventsFile   = "events.jsonl"
	ArtifactsDir = "artifacts"
)

// Errors returned by export and import.
var (
	// ErrBundleFormat means manifest.json names a different bundle format.
	ErrBundleFormat = errors.New("export: unsupported bundle format")
	// ErrManifest means manifest.json is missing, unreadable or inconsistent.
	ErrManifest = errors.New("export: manifest is invalid")
	// ErrManifestSignature means the manifest signature does not verify against
	// the manifest author key, or the digest does not match the manifest body.
	ErrManifestSignature = errors.New("export: manifest signature or digest does not verify")
	// ErrTamperedFile means a bundle file does not hash to the value recorded in
	// manifest.json.
	ErrTamperedFile = errors.New("export: bundle file does not match its recorded sha256")
	// ErrTamperedArtifact means an artifact file does not hash to its own name.
	ErrTamperedArtifact = errors.New("export: artifact file does not hash to its name")
	// ErrMissingFile means a file listed in the manifest is absent.
	ErrMissingFile = errors.New("export: bundle file listed in the manifest is missing")
	// ErrUnexpectedFile means the bundle contains a file the manifest does not
	// list, so the bundle was modified after export.
	ErrUnexpectedFile = errors.New("export: bundle contains a file the manifest does not list")
	// ErrInvalidEventLine means events.jsonl contains a line that is not a
	// canonical encoding of a protocol event.
	ErrInvalidEventLine = errors.New("export: events.jsonl line is not a valid event")
	// ErrEventRejected means an event in the bundle fails protocol.Verify.
	ErrEventRejected = errors.New("export: event signature or event id does not verify")
	// ErrCampaignMismatch means the bundle holds an event of another campaign.
	ErrCampaignMismatch = errors.New("export: event does not belong to the exported campaign")
	// ErrIncompleteExport means the local node cannot export a campaign because
	// it is missing artifact bytes the campaign's events reference.
	ErrIncompleteExport = errors.New("export: referenced artifact bytes are not available locally")
	// ErrMissingEvent means the event ids listed in the manifest are not exactly
	// the events in events.jsonl.
	ErrMissingEvent = errors.New("export: events.jsonl does not match the manifest event list")
)

// FileEntry records one bundle file.
type FileEntry struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// Manifest is the content of manifest.json. Digest is hex(sha256(canonical
// manifest body without digest and signature)); Signature, when present, is hex
// Ed25519 over protocol.SignatureInput(Digest), i.e. the same domain separation
// events use. A third party can therefore verify the manifest itself, not only
// the files it lists.
type Manifest struct {
	Bundle         string      `json:"bundle"`
	CampaignID     string      `json:"campaign_id"`
	EventCount     int64       `json:"event_count"`
	ArtifactCount  int64       `json:"artifact_count"`
	EventIDs       []string    `json:"event_ids"`
	ArtifactHashes []string    `json:"artifact_hashes"`
	Files          []FileEntry `json:"files"`
	// ArtifactMeta optionally describes artifacts for display (see the site
	// package). Keys must be listed in ArtifactHashes. Absent when the bundle
	// records none, which keeps older manifests byte-identical.
	ArtifactMeta map[string]ArtifactMeta `json:"artifact_meta,omitempty"`
	AuthorKey    string                  `json:"author_key,omitempty"`
	Digest       string                  `json:"digest"`
	Signature    string                  `json:"signature,omitempty"`
}

// ArtifactMeta is optional per-artifact display metadata. Empty fields mean
// "not recorded". Values are validated by consumers, not trusted here.
type ArtifactMeta struct {
	MIME    string `json:"mime,omitempty"`
	License string `json:"license,omitempty"`
}

// Result reports what an import did.
type Result struct {
	Manifest        Manifest
	ManifestSigned  bool
	EventsIngested  int
	EventsDuplicate int
	ArtifactsStored int
	EventIDs        []string
	ArtifactHashes  []string
}

// Export writes campaignID's events and referenced artifacts into dir and
// returns the manifest it wrote. Every event is re-verified while it is read
// from the index and every artifact is re-hashed while it is read from the CAS,
// so a bundle can only contain material this node can currently vouch for.
//
// If one or more ed25519 private keys are given, manifest.json is signed with
// the first of them. Export is deterministic: the same event set and key produce
// byte-identical files, and no timestamp is written.
func Export(ctx context.Context, ix *store.Index, dir, campaignID string, keys ...ed25519.PrivateKey) (Manifest, error) {
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	if ix == nil {
		return Manifest{}, errors.New("export: index is required")
	}
	if campaignID == "" {
		return Manifest{}, fmt.Errorf("%w: campaign id is empty", ErrCampaignMismatch)
	}
	if dir == "" {
		return Manifest{}, errors.New("export: bundle directory is required")
	}

	events, err := ix.EventsByCampaign(ctx, campaignID)
	if err != nil {
		return Manifest{}, err
	}
	if len(events) == 0 {
		return Manifest{}, fmt.Errorf("%w: campaign %s has no indexed events", ErrMissingEvent, campaignID)
	}

	hashes, err := ix.ArtifactsForCampaign(ctx, campaignID)
	if err != nil {
		return Manifest{}, err
	}

	artifactBytes := make(map[string][]byte, len(hashes))
	for _, hash := range hashes {
		data, err := ix.ArtifactBytes(ctx, hash)
		if err != nil {
			return Manifest{}, fmt.Errorf("%w: %s (%v)", ErrIncompleteExport, hash, err)
		}
		if store.Hash(data) != hash {
			return Manifest{}, fmt.Errorf("%w: %s", ErrTamperedArtifact, hash)
		}
		artifactBytes[hash] = data
	}

	if err := os.MkdirAll(filepath.Join(dir, ArtifactsDir), 0o755); err != nil {
		return Manifest{}, err
	}

	lines := make([]string, 0, len(events))
	eventIDs := make([]string, 0, len(events))
	for _, e := range events {
		line, err := eventLine(e)
		if err != nil {
			return Manifest{}, err
		}
		lines = append(lines, line)
		eventIDs = append(eventIDs, e.EventID)
	}
	eventsText := strings.Join(lines, "\n") + "\n"
	if err := writeFile(filepath.Join(dir, EventsFile), []byte(eventsText)); err != nil {
		return Manifest{}, err
	}

	for _, hash := range hashes {
		if err := writeFile(filepath.Join(dir, ArtifactsDir, hash), artifactBytes[hash]); err != nil {
			return Manifest{}, err
		}
	}

	files := []FileEntry{{
		Path:      EventsFile,
		SHA256:    store.Hash([]byte(eventsText)),
		SizeBytes: int64(len(eventsText)),
	}}
	for _, hash := range hashes {
		data := artifactBytes[hash]
		files = append(files, FileEntry{
			Path:      ArtifactsDir + "/" + hash,
			SHA256:    store.Hash(data),
			SizeBytes: int64(len(data)),
		})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	manifest := Manifest{
		Bundle:         BundleFormat,
		CampaignID:     campaignID,
		EventCount:     int64(len(events)),
		ArtifactCount:  int64(len(hashes)),
		EventIDs:       eventIDs,
		ArtifactHashes: hashes,
		Files:          files,
	}

	// The author key is part of the manifest body the digest covers, so it is
	// recorded before the digest is computed: a reader recomputes exactly the same
	// body. The signature is over that digest, which is why it is computed last.
	if len(keys) > 0 {
		priv := keys[0]
		pub := priv.Public().(ed25519.PublicKey)
		manifest.AuthorKey = hex.EncodeToString(pub)
	}

	digest, err := manifestDigest(manifest)
	if err != nil {
		return Manifest{}, err
	}
	manifest.Digest = digest

	if len(keys) > 0 {
		manifest.Signature = hex.EncodeToString(ed25519.Sign(keys[0], protocol.SignatureInput(digest)))
	}

	text, err := marshalManifest(manifest)
	if err != nil {
		return Manifest{}, err
	}
	if err := writeFile(filepath.Join(dir, ManifestFile), []byte(text)); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// Check verifies a bundle on disk without importing anything: every file against
// manifest.json, every event against its own signature and event id, every
// artifact against its own name, and the manifest against its own signature.
// This is the path a third party uses to re-verify an export (A06).
func Check(dir string) (Manifest, error) {
	manifest, err := ReadManifest(dir)
	if err != nil {
		return Manifest{}, err
	}

	present, err := bundleFiles(dir)
	if err != nil {
		return Manifest{}, err
	}

	listed := make(map[string]FileEntry, len(manifest.Files))
	for _, f := range manifest.Files {
		if !safeRelPath(f.Path) {
			return Manifest{}, fmt.Errorf("%w: path %q", ErrManifest, f.Path)
		}
		listed[f.Path] = f
	}
	if _, ok := listed[ManifestFile]; ok {
		return Manifest{}, fmt.Errorf("%w: manifest.json lists itself", ErrManifest)
	}

	// Every listed file must be present and hash to the recorded value.
	for _, entry := range manifest.Files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(entry.Path)))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return Manifest{}, fmt.Errorf("%w: %s", ErrMissingFile, entry.Path)
			}
			return Manifest{}, err
		}
		if store.Hash(data) != entry.SHA256 {
			return Manifest{}, fmt.Errorf("%w: %s", ErrTamperedFile, entry.Path)
		}
		if int64(len(data)) != entry.SizeBytes {
			return Manifest{}, fmt.Errorf("%w: %s records size %d, file is %d bytes",
				ErrTamperedFile, entry.Path, entry.SizeBytes, len(data))
		}
	}

	// Every present file must be listed, manifest.json excepted.
	for rel := range present {
		if rel == ManifestFile {
			continue
		}
		if _, ok := listed[rel]; !ok {
			return Manifest{}, fmt.Errorf("%w: %s", ErrUnexpectedFile, rel)
		}
	}

	eventsText, err := os.ReadFile(filepath.Join(dir, EventsFile))
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: %s", ErrMissingFile, EventsFile)
	}
	events, err := parseEventsJSONL(string(eventsText))
	if err != nil {
		return Manifest{}, err
	}
	if int64(len(events)) != manifest.EventCount {
		return Manifest{}, fmt.Errorf("%w: manifest says %d events, events.jsonl has %d",
			ErrMissingEvent, manifest.EventCount, len(events))
	}
	if !equalStrings(eventsIDs(events), manifest.EventIDs) {
		return Manifest{}, fmt.Errorf("%w: events.jsonl ids differ from manifest event_ids", ErrMissingEvent)
	}
	for _, e := range events {
		if e.CampaignID != manifest.CampaignID {
			return Manifest{}, fmt.Errorf("%w: event %s belongs to campaign %s, manifest declares %s",
				ErrCampaignMismatch, e.EventID, e.CampaignID, manifest.CampaignID)
		}
	}

	artifactHashes := make([]string, 0, len(manifest.ArtifactHashes))
	for _, hash := range manifest.ArtifactHashes {
		data, err := os.ReadFile(filepath.Join(dir, ArtifactsDir, hash))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return Manifest{}, fmt.Errorf("%w: %s/%s", ErrMissingFile, ArtifactsDir, hash)
			}
			return Manifest{}, err
		}
		if store.Hash(data) != hash {
			return Manifest{}, fmt.Errorf("%w: %s", ErrTamperedArtifact, hash)
		}
		artifactHashes = append(artifactHashes, hash)
	}
	if !equalStrings(artifactHashes, manifest.ArtifactHashes) {
		return Manifest{}, fmt.Errorf("%w: artifact list mismatch", ErrManifest)
	}
	if int64(len(artifactHashes)) != manifest.ArtifactCount {
		return Manifest{}, fmt.Errorf("%w: manifest artifact_count is %d, listed artifacts are %d",
			ErrManifest, manifest.ArtifactCount, len(artifactHashes))
	}

	if err := verifyManifest(manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// ReadManifest reads and lightly validates manifest.json.
func ReadManifest(dir string) (Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return Manifest{}, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %v", ErrManifest, err)
	}
	if dec.More() {
		return Manifest{}, fmt.Errorf("%w: trailing JSON", ErrManifest)
	}
	if m.Bundle != BundleFormat {
		return Manifest{}, fmt.Errorf("%w: %q", ErrBundleFormat, m.Bundle)
	}
	if m.CampaignID == "" {
		return Manifest{}, fmt.Errorf("%w: campaign_id is empty", ErrManifest)
	}
	for _, id := range m.EventIDs {
		// Event ids are sha256: refs (§5.2); artifact hashes below stay bare hex.
		if !protocol.ValidID(id) {
			return Manifest{}, fmt.Errorf("%w: event id %q", ErrManifest, id)
		}
	}
	for _, h := range m.ArtifactHashes {
		if len(h) != protocol.HashHexLen || !isLowerHex(h) {
			return Manifest{}, fmt.Errorf("%w: artifact hash %q", ErrManifest, h)
		}
	}
	for h := range m.ArtifactMeta {
		if !slices.Contains(m.ArtifactHashes, h) {
			return Manifest{}, fmt.Errorf("%w: artifact_meta names %q, which is not listed", ErrManifest, h)
		}
	}
	for _, f := range m.Files {
		if !isLowerHex(f.SHA256) {
			return Manifest{}, fmt.Errorf("%w: file %s records sha256 %q", ErrManifest, f.Path, f.SHA256)
		}
	}
	sort.Strings(m.EventIDs)
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	return m, nil
}

// Import verifies a bundle with Check, then ingests its events into ix and
// stores its artifacts in the attached CAS. Events are ingested idempotently, so
// importing the same bundle twice is a no-op the second time. A tampered bundle
// is rejected before anything is written.
func Import(ctx context.Context, ix *store.Index, dir string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if ix == nil {
		return Result{}, errors.New("export: index is required")
	}

	manifest, err := Check(dir)
	if err != nil {
		return Result{}, err
	}
	res := Result{Manifest: manifest, ManifestSigned: manifest.Signature != ""}

	eventsText, err := os.ReadFile(filepath.Join(dir, EventsFile))
	if err != nil {
		return Result{}, fmt.Errorf("%w: %s", ErrMissingFile, EventsFile)
	}
	events, err := parseEventsJSONL(string(eventsText))
	if err != nil {
		return Result{}, err
	}

	// Artifacts first: an event that references an artifact this node cannot
	// store should fail before the event claim is believed.
	for _, hash := range manifest.ArtifactHashes {
		data, err := os.ReadFile(filepath.Join(dir, ArtifactsDir, hash))
		if err != nil {
			return res, fmt.Errorf("%w: %s/%s", ErrMissingFile, ArtifactsDir, hash)
		}
		if store.Hash(data) != hash {
			return res, fmt.Errorf("%w: %s", ErrTamperedArtifact, hash)
		}
		if err := ix.StoreArtifact(ctx, hash, data); err != nil {
			return res, err
		}
		res.ArtifactsStored++
	}

	for _, e := range events {
		inserted, err := ix.Ingest(ctx, e)
		if err != nil {
			return res, fmt.Errorf("%w: %s: %w", ErrEventRejected, e.EventID, err)
		}
		if inserted {
			res.EventsIngested++
		} else {
			res.EventsDuplicate++
		}
		res.EventIDs = append(res.EventIDs, e.EventID)
	}
	res.ArtifactHashes = append(res.ArtifactHashes, manifest.ArtifactHashes...)
	return res, nil
}

// eventLine renders one event as canonical JSON, including event_id and
// signature, so a bundle line is self-describing and re-derivable.
func eventLine(e *protocol.Event) (string, error) {
	body := e.CanonicalBody()
	body["event_id"] = e.EventID
	body["signature"] = e.Signature
	return protocol.Canonical(body)
}

// parseEventsJSONL decodes every line of events.jsonl into a verified event.
func parseEventsJSONL(text string) ([]*protocol.Event, error) {
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("%w: events.jsonl is empty", ErrInvalidEventLine)
	}
	var out []*protocol.Event
	for i, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			return nil, fmt.Errorf("%w: line %d is blank", ErrInvalidEventLine, i+1)
		}
		e, err := eventFromCanonical(line)
		if err != nil {
			return nil, err
		}
		if err := protocol.Verify(e); err != nil {
			return nil, fmt.Errorf("%w: line %d: %w", ErrEventRejected, i+1, err)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].EventID < out[j].EventID })
	return out, nil
}

// eventFromCanonical rebuilds an Event from its canonical JSON form.
func eventFromCanonical(line string) (*protocol.Event, error) {
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidEventLine, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: trailing JSON on one line", ErrInvalidEventLine)
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: line is not a JSON object", ErrInvalidEventLine)
	}

	text, err := protocol.Canonical(obj)
	if err != nil {
		return nil, fmt.Errorf("%w: line is not canonical JSON: %v", ErrInvalidEventLine, err)
	}
	if text != strings.TrimSpace(line) {
		return nil, fmt.Errorf("%w: line is not in canonical form", ErrInvalidEventLine)
	}

	str := func(key string) (string, error) {
		v, ok := obj[key]
		if !ok {
			return "", fmt.Errorf("%w: missing %s", ErrInvalidEventLine, key)
		}
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("%w: %s is not a string", ErrInvalidEventLine, key)
		}
		return s, nil
	}

	kind, err := str("kind")
	if err != nil {
		return nil, err
	}
	author, err := str("author_key")
	if err != nil {
		return nil, err
	}
	campaign, err := str("campaign_id")
	if err != nil {
		return nil, err
	}
	networkID, err := str("network_id")
	if err != nil {
		return nil, err
	}
	createdAt, err := str("created_at")
	if err != nil {
		return nil, err
	}
	eventID, err := str("event_id")
	if err != nil {
		return nil, err
	}
	signature, err := str("signature")
	if err != nil {
		return nil, err
	}
	taskID := ""
	if v, ok := obj["task_id"]; ok {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%w: task_id is not a string", ErrInvalidEventLine)
		}
		taskID = s
	}

	parentsRaw, ok := obj["parents"]
	if !ok {
		return nil, fmt.Errorf("%w: missing parents", ErrInvalidEventLine)
	}
	parentList, ok := parentsRaw.([]any)
	if !ok {
		return nil, fmt.Errorf("%w: parents is not an array", ErrInvalidEventLine)
	}
	parents := make([]string, 0, len(parentList))
	for _, p := range parentList {
		s, ok := p.(string)
		if !ok {
			return nil, fmt.Errorf("%w: parent is not a string", ErrInvalidEventLine)
		}
		parents = append(parents, s)
	}

	payloadRaw, ok := obj["payload"]
	if !ok {
		return nil, fmt.Errorf("%w: missing payload", ErrInvalidEventLine)
	}
	payload, ok := payloadRaw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: payload is not an object", ErrInvalidEventLine)
	}

	return &protocol.Event{
		Kind:       kind,
		AuthorKey:  author,
		NetworkID:  networkID,
		CampaignID: campaign,
		TaskID:     taskID,
		Parents:    parents,
		CreatedAt:  createdAt,
		Payload:    payload,
		EventID:    eventID,
		Signature:  signature,
	}, nil
}

// marshalManifest renders manifest.json deterministically.
func marshalManifest(m Manifest) (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return "", err
	}
	return buf.String() + "\n", nil
}

// manifestDigest returns hex(sha256(canonical manifest body without digest and
// signature)), the value the manifest signature is over.
func manifestDigest(m Manifest) (string, error) {
	body, err := canonicalManifestBody(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:]), nil
}

func canonicalManifestBody(m Manifest) (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var obj any
	if err := dec.Decode(&obj); err != nil {
		return "", err
	}
	body, ok := obj.(map[string]any)
	if !ok {
		return "", fmt.Errorf("%w: manifest is not an object", ErrManifest)
	}
	delete(body, "digest")
	delete(body, "signature")
	return protocol.Canonical(body)
}

// verifyManifest recomputes the digest and, when the manifest is signed, checks
// the Ed25519 signature against the recorded author key.
func verifyManifest(m Manifest) error {
	digest, err := manifestDigest(m)
	if err != nil {
		return err
	}
	if digest != m.Digest {
		return fmt.Errorf("%w: recomputed %s, recorded %s", ErrManifestSignature, digest, m.Digest)
	}
	if m.Signature == "" {
		return nil
	}
	if m.AuthorKey == "" {
		return fmt.Errorf("%w: signed manifest has no author_key", ErrManifestSignature)
	}
	pub, err := hex.DecodeString(m.AuthorKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: author_key %q is not an ed25519 public key", ErrManifestSignature, m.AuthorKey)
	}
	sig, err := hex.DecodeString(m.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: signature is not 64 bytes of hex", ErrManifestSignature)
	}
	if !ed25519.Verify(pub, protocol.SignatureInput(digest), sig) {
		return fmt.Errorf("%w: digest %s", ErrManifestSignature, digest)
	}
	return nil
}

// bundleFiles lists every regular file under dir as a slash-separated relative
// path.
func bundleFiles(dir string) (map[string]string, error) {
	out := make(map[string]string)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkEntry, rel)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%w: %s", ErrNonRegularEntry, rel)
		}
		if !safeRelPath(rel) {
			return fmt.Errorf("%w: %s", ErrUnexpectedFile, rel)
		}
		out[rel] = path
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// isLowerHex reports whether s is 64 lowercase hex characters, the shape of every
// address a bundle uses.
func isLowerHex(s string) bool {
	if len(s) != protocol.HashHexLen {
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

func safeRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// writeFile writes atomically: temp file in the same directory, then rename.
func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func eventsIDs(events []*protocol.Event) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.EventID)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
