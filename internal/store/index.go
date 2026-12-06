// SPDX-License-Identifier: Apache-2.0

// Package store holds the local, rebuildable indexes of a node: the
// content-addressed artifact store (cas.go) and the SQLite event index
// (index.go). Both are local-only databases; nothing here talks to a network.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/project-abundance/abundance/protocol"
)

// DriverName is the database/sql driver used for the event index.
// modernc.org/sqlite is a pure-Go port of SQLite, so no cgo or C toolchain is
// required and the node stays a single static binary.
const DriverName = "sqlite"

// SchemaVersion is written to the meta table so a node can detect an index
// written by an older or newer build instead of guessing.
const SchemaVersion = "1"

// MaxPlaceholderChunk bounds the number of SQL parameters used by the bulk
// lookup helpers, so a large id list never exceeds SQLite's variable limit.
const MaxPlaceholderChunk = 200

// Errors returned by the event index.
var (
	// ErrEventNotFound means the event id is not in the index.
	ErrEventNotFound = errors.New("store: event not found")
	// ErrArtifactNotFound means the artifact hash is not registered or stored.
	ErrArtifactNotFound = errors.New("store: artifact not found")
	// ErrStoredEventInvalid means a row that was accepted earlier no longer
	// verifies: the index row itself was modified after ingest.
	ErrStoredEventInvalid = errors.New("store: indexed event no longer verifies")
	// ErrEventRowConflict means the event id is already indexed with different
	// column values, which can only mean a hash collision or a corrupted index.
	ErrEventRowConflict = errors.New("store: event id already indexed with different content")
	// ErrArtifactHashMismatch means bytes offered for an address hash to a
	// different address, so the artifact was rejected.
	ErrArtifactHashMismatch = errors.New("store: artifact bytes do not hash to the requested address")
	// ErrForeignNetwork means an event's network_id differs from the network this
	// node runs, so the event was refused and not stored.
	ErrForeignNetwork = errors.New("store: event belongs to a different network")
	// ErrNoCAS means an artifact operation was requested on an index opened
	// without a content-addressed store.
	ErrNoCAS = errors.New("store: index has no content-addressed store attached")
	// ErrSchemaVersion means the index was written with an unsupported schema.
	ErrSchemaVersion = errors.New("store: index schema version is not supported")
)

// ArtifactPayloadKeys are the payload keys whose values are treated as artifact
// references during Ingest. The convention itself lives in protocol (see
// protocol.ArtifactPayloadKeys) so the index, the exporter and internal/state
// agree; this name is kept because P0-b callers use it. A string value is one
// reference, an array value contributes every element, and a reference is
// accepted as "sha256:<hex>" (§5.2 spelling) or as bare lowercase hex (CAS
// spelling), normalized to bare hex. Any other reference must be linked
// explicitly with LinkArtifact.
var ArtifactPayloadKeys = protocol.ArtifactPayloadKeys

// ArtifactMeta describes one artifact row of the artifacts table.
type ArtifactMeta struct {
	Hash       string
	SizeBytes  int64
	MIME       string
	License    string
	Path       string
	VerifiedAt int64
}

// Index is a node-local SQLite event index in WAL mode. It is the durable form
// of the replay detector: an event id that is present in the events table has
// already been observed by this node, across restarts.
//
// The tables follow the DEVELOPMENT.md §10 draft, with three documented
// additions that the draft cannot express without them:
//
//   - events.created_at, because the event id hashes created_at and a node must
//     be able to recompute the id from a stored row. It is stored as the TEXT
//     timestamp the protocol signs, not as an integer, so a stored row re-hashes
//     to the same event id.
//   - events.network_id, because network_id is part of the signed body for the
//     same reason.
//   - event_parents.idx, because the parents array order is part of the event id
//     and a PRIMARY KEY(event_id, parent_id) set has no order.
//   - event_artifacts(event_id, hash), which scopes an export to the artifacts a
//     campaign's events actually reference, since artifacts have no campaign
//     column in the draft.
//   - meta(key, value), which records the schema version.
type Index struct {
	db   *sql.DB
	cas  *CAS
	path string

	netMu     sync.RWMutex
	networkID string
}

const schemaSQL = `
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
  event_id          TEXT PRIMARY KEY,
  kind              TEXT NOT NULL,
  author_key        TEXT NOT NULL,
  network_id        TEXT NOT NULL,
  campaign_id       TEXT NOT NULL,
  task_id           TEXT NOT NULL DEFAULT '',
  canonical_payload TEXT NOT NULL,
  signature         TEXT NOT NULL,
  created_at        TEXT NOT NULL,
  received_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS events_campaign_idx ON events(campaign_id);
CREATE INDEX IF NOT EXISTS events_task_idx     ON events(task_id);
CREATE INDEX IF NOT EXISTS events_kind_idx      ON events(kind);
CREATE TABLE IF NOT EXISTS event_parents (
  event_id  TEXT NOT NULL REFERENCES events(event_id) ON DELETE CASCADE,
  parent_id TEXT NOT NULL,
  idx       INTEGER NOT NULL,
  PRIMARY KEY (event_id, parent_id)
);
CREATE INDEX IF NOT EXISTS event_parents_parent_idx ON event_parents(parent_id);
CREATE INDEX IF NOT EXISTS event_parents_order_idx  ON event_parents(event_id, idx);
CREATE TABLE IF NOT EXISTS artifacts (
  hash        TEXT PRIMARY KEY,
  size_bytes  INTEGER NOT NULL,
  mime        TEXT NOT NULL DEFAULT '',
  license     TEXT NOT NULL DEFAULT '',
  path        TEXT NOT NULL,
  verified_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS event_artifacts (
  event_id TEXT NOT NULL REFERENCES events(event_id) ON DELETE CASCADE,
  hash     TEXT NOT NULL REFERENCES artifacts(hash) ON DELETE CASCADE,
  PRIMARY KEY (event_id, hash)
);
`

// OpenIndex opens (creating if needed) the SQLite index at dbPath and attaches
// cas for artifact storage. cas may be nil, in which case artifact byte
// operations return ErrNoCAS. WAL mode is required: OpenIndex fails if the
// database cannot run in WAL mode, so readers never block a writer.
func OpenIndex(ctx context.Context, dbPath string, cas *CAS) (*Index, error) {
	if dbPath == "" {
		return nil, errors.New("store: index db path must not be empty")
	}
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	// The pragmas init also verifies are set in the DSN as well, because
	// database/sql keeps a pool of connections and a PRAGMA only configures the
	// connection that ran it. A node whose transport ingests while a reader
	// queries is exactly the case where an unconfigured connection fails
	// immediately with SQLITE_BUSY instead of waiting.
	dsn := "file:" + dbPath +
		"?_pragma=busy_timeout(10000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)"
	db, err := sql.Open(DriverName, dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetConnMaxIdleTime(time.Minute)

	ix := &Index{db: db, cas: cas, path: dbPath, networkID: protocol.DefaultNetworkID}
	if err := ix.init(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return ix, nil
}

func (ix *Index) init(ctx context.Context) error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA busy_timeout=10000",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
	}
	for _, p := range pragmas {
		if strings.HasPrefix(p, "PRAGMA journal_mode") {
			var mode string
			if err := ix.db.QueryRowContext(ctx, p).Scan(&mode); err != nil {
				return err
			}
			if strings.ToLower(mode) != "wal" {
				return fmt.Errorf("store: index must run in WAL mode, got journal_mode=%q", mode)
			}
			continue
		}
		if _, err := ix.db.ExecContext(ctx, p); err != nil {
			return err
		}
	}

	if _, err := ix.db.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}

	var version string
	err := ix.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key='schema_version'`).Scan(&version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := ix.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES('schema_version', ?)`, SchemaVersion); err != nil {
			return err
		}
	case err != nil:
		return err
	case version != SchemaVersion:
		return fmt.Errorf("%w: found %q, this build writes %q", ErrSchemaVersion, version, SchemaVersion)
	}
	return nil
}

// NetworkID is the network whose events Ingest accepts. It is
// protocol.DefaultNetworkID unless SetNetworkID changed it.
func (ix *Index) NetworkID() string {
	ix.netMu.RLock()
	defer ix.netMu.RUnlock()
	return ix.networkID
}

// SetNetworkID sets the network whose events Ingest accepts; events with any
// other network_id are refused with ErrForeignNetwork and not stored. An empty
// id is ignored.
func (ix *Index) SetNetworkID(id string) {
	if id == "" {
		return
	}
	ix.netMu.Lock()
	ix.networkID = id
	ix.netMu.Unlock()
}

// Close closes the underlying database handle.
func (ix *Index) Close() error {
	if ix == nil || ix.db == nil {
		return nil
	}
	return ix.db.Close()
}

// DBPath returns the path of the SQLite file.
func (ix *Index) DBPath() string { return ix.path }

// CAS returns the attached content-addressed store, or nil.
func (ix *Index) CAS() *CAS { return ix.cas }

// DB exposes the handle for read-only inspection by tests and later layers.
func (ix *Index) DB() *sql.DB { return ix.db }

// Ingest verifies e and inserts it. It is idempotent: an event id that is
// already indexed is a no-op and returns inserted == false with a nil error,
// which is how gossip and repeated sync rounds stay safe. A stored row whose
// values differ from the incoming event for the same id is reported with
// ErrEventRowConflict.
func (ix *Index) Ingest(ctx context.Context, e *protocol.Event) (bool, error) {
	if err := protocol.Verify(e); err != nil {
		return false, err
	}
	if e.NetworkID != ix.NetworkID() {
		return false, fmt.Errorf("%w: event %s belongs to network %q, this node runs %q", ErrForeignNetwork, e.EventID, e.NetworkID, ix.networkID)
	}
	return ix.insert(ctx, e, time.Now().UTC().UnixNano())
}

// IngestVerified is Ingest for an event the caller has already verified, e.g. by
// a protocol.Receipt. It still re-checks the id binding before inserting.
func (ix *Index) IngestVerified(ctx context.Context, e *protocol.Event) (bool, error) {
	return ix.Ingest(ctx, e)
}

func (ix *Index) insert(ctx context.Context, e *protocol.Event, receivedAt int64) (bool, error) {
	// canonical_payload stores the canonical JSON of the payload object only;
	// the id binding is re-checked on read (see Event), so a modified row is
	// detected instead of silently trusted.
	payloadOnly, err := protocol.Canonical(e.Payload)
	if err != nil {
		return false, err
	}

	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	inserted, err := insertEventRow(ctx, tx, e, payloadOnly, receivedAt)
	if err != nil {
		return false, err
	}
	if !inserted {
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}

	if err := ix.registerArtifactRefs(ctx, tx, e.EventID, e.Payload, receivedAt); err != nil {
		return false, err
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// registerArtifactRefs records the artifacts an event's payload references. The
// size is taken from the CAS when this node already holds the bytes; otherwise
// it stays 0 until the bytes arrive, which is what makes an incomplete local
// copy visible to VerifyArtifacts instead of silently assumed.
func (ix *Index) registerArtifactRefs(ctx context.Context, tx *sql.Tx, eventID string, payload map[string]any, at int64) error {
	for _, hash := range artifactRefs(payload) {
		size := int64(0)
		if ix.cas != nil {
			if n, err := ix.cas.Size(hash); err == nil {
				size = n
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO artifacts(hash, size_bytes, mime, license, path, verified_at)
			 VALUES(?, ?, '', '', ?, ?) ON CONFLICT(hash) DO NOTHING`, hash, size, casRelativePath(hash), at); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO event_artifacts(event_id, hash) VALUES(?, ?) ON CONFLICT(event_id, hash) DO NOTHING`,
			eventID, hash); err != nil {
			return err
		}
	}
	return nil
}

// insertEventRow inserts one event row and its parent edges. It returns false
// when the id was already present after comparing the stored columns.
func insertEventRow(ctx context.Context, tx *sql.Tx, e *protocol.Event, canonicalPayload string, receivedAt int64) (bool, error) {
	var (
		kind, author, network, campaign, task, payload, signature, createdAt string
	)
	err := tx.QueryRowContext(ctx,
		`SELECT kind, author_key, network_id, campaign_id, task_id, canonical_payload, signature, created_at
		 FROM events WHERE event_id = ?`, e.EventID).
		Scan(&kind, &author, &network, &campaign, &task, &payload, &signature, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO events(event_id, kind, author_key, network_id, campaign_id, task_id, canonical_payload, signature, created_at, received_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			e.EventID, e.Kind, e.AuthorKey, e.NetworkID, e.CampaignID, e.TaskID, canonicalPayload, e.Signature, e.CreatedAt, receivedAt); err != nil {
			return false, err
		}
		for i, parent := range e.Parents {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO event_parents(event_id, parent_id, idx) VALUES(?, ?, ?) ON CONFLICT(event_id, parent_id) DO NOTHING`,
				e.EventID, parent, i); err != nil {
				return false, err
			}
		}
		return true, nil
	}
	if err != nil {
		return false, err
	}

	if kind != e.Kind || author != e.AuthorKey || network != e.NetworkID || campaign != e.CampaignID ||
		task != e.TaskID || payload != canonicalPayload || signature != e.Signature || createdAt != e.CreatedAt {
		return false, fmt.Errorf("%w: %s", ErrEventRowConflict, e.EventID)
	}
	return false, nil
}

// Rebuild recreates the whole index from scratch from the given events. Every
// event is verified; duplicate ids in the input are indexed once. On any error
// the previous index contents are left untouched, so a failed rebuild never
// leaves a half-written index.
func (ix *Index) Rebuild(ctx context.Context, events []*protocol.Event) error {
	for _, e := range events {
		if err := protocol.Verify(e); err != nil {
			return err
		}
	}

	tx, err := ix.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, drop := range []string{"event_artifacts", "event_parents", "events", "artifacts"} {
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+drop); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM meta`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES('schema_version', ?)`, SchemaVersion); err != nil {
		return err
	}

	now := time.Now().UTC().UnixNano()
	seen := make(map[string]struct{}, len(events))
	for _, e := range events {
		if _, dup := seen[e.EventID]; dup {
			continue
		}
		seen[e.EventID] = struct{}{}
		if _, err := ix.insertInTx(ctx, tx, e, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (ix *Index) insertInTx(ctx context.Context, tx *sql.Tx, e *protocol.Event, receivedAt int64) (bool, error) {
	payloadOnly, err := protocol.Canonical(e.Payload)
	if err != nil {
		return false, err
	}
	inserted, err := insertEventRow(ctx, tx, e, payloadOnly, receivedAt)
	if err != nil {
		return false, err
	}
	if !inserted {
		return false, nil
	}
	if err := ix.registerArtifactRefs(ctx, tx, e.EventID, e.Payload, receivedAt); err != nil {
		return false, err
	}
	return true, nil
}

// HaveIDs returns every indexed event id, sorted ascending. It is the local side
// of the anti-entropy exchange.
func (ix *Index) HaveIDs(ctx context.Context) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT event_id FROM events ORDER BY event_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Has reports whether an event id is indexed. This is the durable equivalent of
// protocol.Seen.Has across restarts.
func (ix *Index) Has(ctx context.Context, eventID string) (bool, error) {
	var one int
	err := ix.db.QueryRowContext(ctx, `SELECT 1 FROM events WHERE event_id = ?`, eventID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// MissingIDs returns, in the order given, the ids this index does not hold.
func (ix *Index) MissingIDs(ctx context.Context, ids []string) ([]string, error) {
	missing := make([]string, 0, len(ids))
	for _, chunk := range chunks(ids, MaxPlaceholderChunk) {
		present, err := ix.presentSet(ctx, chunk)
		if err != nil {
			return nil, err
		}
		for _, id := range chunk {
			if _, ok := present[id]; !ok {
				missing = append(missing, id)
			}
		}
	}
	return missing, nil
}

func (ix *Index) presentSet(ctx context.Context, ids []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(ids))
	args = append(args, ids[0])
	for _, id := range ids[1:] {
		args = append(args, id)
	}
	query := "SELECT event_id FROM events WHERE event_id IN (" + placeholders(len(ids)) + ")"
	rows, err := ix.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

// Event returns one indexed event. The row is re-verified (id binding and
// signature) before being returned, so a hand-edited index row is reported as
// ErrStoredEventInvalid instead of being trusted.
func (ix *Index) Event(ctx context.Context, eventID string) (*protocol.Event, error) {
	row := ix.db.QueryRowContext(ctx,
		`SELECT event_id, kind, author_key, network_id, campaign_id, task_id, canonical_payload, signature, created_at
		 FROM events WHERE event_id = ?`, eventID)
	e, err := scanEvent(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrEventNotFound, eventID)
	}
	if err != nil {
		return nil, err
	}
	if err := ix.attachParents(ctx, e); err != nil {
		return nil, err
	}
	if err := protocol.Verify(e); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrStoredEventInvalid, eventID, err)
	}
	return e, nil
}

// Events returns the given ids in the requested order, skipping ids this node
// does not hold. Every returned event is re-verified; an indexed row that no
// longer verifies is reported with ErrStoredEventInvalid.
func (ix *Index) Events(ctx context.Context, ids []string) ([]*protocol.Event, error) {
	out := make([]*protocol.Event, 0, len(ids))
	for _, id := range ids {
		e, err := ix.Event(ctx, id)
		if errors.Is(err, ErrEventNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// EventsByCampaign returns every indexed event of a campaign, sorted by event id
// so two nodes produce the same list.
func (ix *Index) EventsByCampaign(ctx context.Context, campaignID string) ([]*protocol.Event, error) {
	rows, err := ix.db.QueryContext(ctx,
		`SELECT event_id, kind, author_key, network_id, campaign_id, task_id, canonical_payload, signature, created_at
		 FROM events WHERE campaign_id = ? ORDER BY event_id`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*protocol.Event
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, e := range out {
		if err := ix.attachParents(ctx, e); err != nil {
			return nil, err
		}
		if err := protocol.Verify(e); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrStoredEventInvalid, e.EventID, err)
		}
	}
	return out, nil
}

// Count returns the number of indexed events.
func (ix *Index) Count(ctx context.Context) (int, error) {
	var n int
	if err := ix.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// CountCampaign returns the number of indexed events of one campaign.
func (ix *Index) CountCampaign(ctx context.Context, campaignID string) (int, error) {
	var n int
	if err := ix.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE campaign_id = ?`, campaignID).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// ParentsOf returns the parent ids of an event in the order the author signed
// them, which is the order covered by the event id.
func (ix *Index) ParentsOf(ctx context.Context, eventID string) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx,
		`SELECT parent_id FROM event_parents WHERE event_id = ? ORDER BY idx`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ChildrenOf returns the ids of events that reference eventID as a parent.
func (ix *Index) ChildrenOf(ctx context.Context, eventID string) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx,
		`SELECT event_id FROM event_parents WHERE parent_id = ? ORDER BY event_id`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// MissingParentsOf returns the parents of an indexed event that this node does
// not hold. A non-empty result means the DAG is incomplete locally.
func (ix *Index) MissingParentsOf(ctx context.Context, eventID string) ([]string, error) {
	parents, err := ix.ParentsOf(ctx, eventID)
	if err != nil {
		return nil, err
	}
	return ix.MissingIDs(ctx, parents)
}

// PutArtifact stores bytes in the attached CAS and registers the resulting
// address in the artifacts table. It is idempotent.
func (ix *Index) PutArtifact(ctx context.Context, data []byte) (string, error) {
	if ix.cas == nil {
		return "", ErrNoCAS
	}
	hash, err := ix.cas.Put(data)
	if err != nil {
		return "", err
	}
	if err := ix.RegisterArtifact(ctx, hash, ArtifactMeta{Hash: hash, SizeBytes: int64(len(data))}); err != nil {
		return "", err
	}
	return hash, nil
}

// MaxStoreArtifactBytes caps one artifact accepted through StoreArtifact. The
// size is checked before the bytes are hashed or written, so an oversized offer
// costs nothing on disk.
const MaxStoreArtifactBytes = 64 << 20

// ErrArtifactTooLarge reports bytes offered to StoreArtifact over the size cap.
var ErrArtifactTooLarge = errors.New("store: artifact bytes exceed the size cap")

// StoreArtifact stores bytes that a peer offered for a known address. The size
// is capped first and the bytes are hashed in memory before anything is written,
// so bytes that do not hash to the requested address never reach the CAS.
func (ix *Index) StoreArtifact(ctx context.Context, hash string, data []byte) error {
	if ix.cas == nil {
		return ErrNoCAS
	}
	if !validHash(hash) {
		return fmt.Errorf("%w: hash %q", ErrInvalidHash, hash)
	}
	if len(data) > MaxStoreArtifactBytes {
		return fmt.Errorf("%w: %d bytes (max %d)", ErrArtifactTooLarge, len(data), MaxStoreArtifactBytes)
	}
	if got := Hash(data); got != hash {
		return fmt.Errorf("%w: requested %s, bytes hash to %s", ErrArtifactHashMismatch, hash, got)
	}
	if _, err := ix.cas.Put(data); err != nil {
		return err
	}
	return ix.RegisterArtifact(ctx, hash, ArtifactMeta{Hash: hash, SizeBytes: int64(len(data))})
}

// RegisterArtifact records an artifact row. The content is re-hashed in the CAS
// first when the bytes are available, so an address is never registered on the
// word of a caller alone.
func (ix *Index) RegisterArtifact(ctx context.Context, hash string, meta ArtifactMeta) error {
	if !validHash(hash) {
		return fmt.Errorf("%w: hash %q", ErrInvalidHash, hash)
	}
	if meta.Hash == "" {
		meta.Hash = hash
	}
	if meta.Path == "" {
		meta.Path = casRelativePath(hash)
	}
	if meta.VerifiedAt == 0 {
		meta.VerifiedAt = time.Now().UTC().UnixNano()
	}
	if ix.cas != nil {
		if data, err := ix.cas.Get(hash); err == nil {
			meta.SizeBytes = int64(len(data))
		} else if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrTampered) {
			return err
		}
	}
	_, err := ix.db.ExecContext(ctx,
		`INSERT INTO artifacts(hash, size_bytes, mime, license, path, verified_at)
		 VALUES(?, ?, ?, ?, ?, ?)
		 ON CONFLICT(hash) DO UPDATE SET
		   size_bytes  = excluded.size_bytes,
		   mime        = CASE WHEN excluded.mime  <> '' THEN excluded.mime  ELSE artifacts.mime  END,
		   license     = CASE WHEN excluded.license <> '' THEN excluded.license ELSE artifacts.license END,
		   path        = excluded.path,
		   verified_at = excluded.verified_at`,
		meta.Hash, meta.SizeBytes, meta.MIME, meta.License, meta.Path, meta.VerifiedAt)
	return err
}

// LinkArtifact records that an indexed event references an artifact, for
// references that Ingest could not detect from the payload keys.
func (ix *Index) LinkArtifact(ctx context.Context, eventID, hash string) error {
	if !validHash(hash) {
		return fmt.Errorf("%w: hash %q", ErrInvalidHash, hash)
	}
	var one int
	if err := ix.db.QueryRowContext(ctx, `SELECT 1 FROM events WHERE event_id = ?`, eventID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrEventNotFound, eventID)
		}
		return err
	}
	if _, err := ix.db.ExecContext(ctx,
		`INSERT INTO artifacts(hash, size_bytes, mime, license, path, verified_at)
		 VALUES(?, 0, '', '', ?, ?) ON CONFLICT(hash) DO NOTHING`, hash, casRelativePath(hash),
		time.Now().UTC().UnixNano()); err != nil {
		return err
	}
	_, err := ix.db.ExecContext(ctx,
		`INSERT INTO event_artifacts(event_id, hash) VALUES(?, ?) ON CONFLICT(event_id, hash) DO NOTHING`, eventID, hash)
	return err
}

// Artifact returns the registered metadata of an artifact.
func (ix *Index) Artifact(ctx context.Context, hash string) (ArtifactMeta, error) {
	var m ArtifactMeta
	err := ix.db.QueryRowContext(ctx,
		`SELECT hash, size_bytes, mime, license, path, verified_at FROM artifacts WHERE hash = ?`, hash).
		Scan(&m.Hash, &m.SizeBytes, &m.MIME, &m.License, &m.Path, &m.VerifiedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtifactMeta{}, fmt.Errorf("%w: %s", ErrArtifactNotFound, hash)
	}
	if err != nil {
		return ArtifactMeta{}, err
	}
	return m, nil
}

// ArtifactBytes reads an artifact from the CAS and re-verifies its digest.
func (ix *Index) ArtifactBytes(ctx context.Context, hash string) ([]byte, error) {
	if ix.cas == nil {
		return nil, ErrNoCAS
	}
	return ix.cas.Get(hash)
}

// HaveArtifacts returns every registered artifact hash, sorted ascending.
func (ix *Index) HaveArtifacts(ctx context.Context) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx, `SELECT hash FROM artifacts ORDER BY hash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// MissingArtifacts returns, in the order given, the artifact hashes whose bytes
// this node cannot read from its CAS.
func (ix *Index) MissingArtifacts(ctx context.Context, hashes []string) ([]string, error) {
	missing := make([]string, 0, len(hashes))
	for _, h := range hashes {
		if ix.cas == nil {
			missing = append(missing, h)
			continue
		}
		if _, err := ix.cas.Get(h); err != nil {
			if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrTampered) && !errors.Is(err, ErrInvalidHash) {
				return nil, err
			}
			missing = append(missing, h)
		}
	}
	return missing, nil
}

// ArtifactsForCampaign returns the artifact hashes referenced by the campaign's
// events, sorted ascending. References come from the payload keys listed in
// ArtifactPayloadKeys (linked during Ingest) plus explicit LinkArtifact calls.
func (ix *Index) ArtifactsForCampaign(ctx context.Context, campaignID string) ([]string, error) {
	rows, err := ix.db.QueryContext(ctx,
		`SELECT DISTINCT ea.hash
		 FROM event_artifacts ea JOIN events e ON e.event_id = ea.event_id
		 WHERE e.campaign_id = ? ORDER BY ea.hash`, campaignID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// NeededArtifacts returns the registered artifacts whose bytes are absent from
// the CAS. It only checks presence, so a sync round does not re-hash the whole
// store; VerifyArtifacts is the full integrity scan.
func (ix *Index) NeededArtifacts(ctx context.Context) ([]string, error) {
	hashes, err := ix.HaveArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	if ix.cas == nil {
		return hashes, ErrNoCAS
	}
	var missing []string
	for _, h := range hashes {
		if !ix.cas.Has(h) {
			missing = append(missing, h)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// VerifyArtifacts re-hashes every registered artifact against the CAS and
// returns the hashes that fail, i.e. artifacts that were tampered with or are
// missing. An empty result means every registered artifact is intact.
func (ix *Index) VerifyArtifacts(ctx context.Context) ([]string, error) {
	hashes, err := ix.HaveArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	if ix.cas == nil {
		return hashes, ErrNoCAS
	}
	var bad []string
	for _, h := range hashes {
		if err := ix.cas.Verify(h); err != nil {
			bad = append(bad, h)
		}
	}
	sort.Strings(bad)
	return bad, nil
}

// Seen is a durable replay detector backed by the events table: Observe returns
// protocol.ErrReplayedEvent for any event id this node has already indexed,
// including ids indexed before a restart.
type Seen struct {
	ix *Index
}

// NewSeen returns a durable replay detector for this index.
func (ix *Index) NewSeen() *Seen { return &Seen{ix: ix} }

// Observe reports protocol.ErrReplayedEvent when the event id is already
// indexed, and nil otherwise. The event is not inserted here.
func (s *Seen) Observe(ctx context.Context, e *protocol.Event) error {
	if e == nil {
		return protocol.ErrMissingField
	}
	id := e.EventID
	if id == "" {
		computed, err := protocol.EventID(e)
		if err != nil {
			return err
		}
		id = computed
	}
	have, err := s.ix.Has(ctx, id)
	if err != nil {
		return err
	}
	if have {
		return fmt.Errorf("%w: %s", protocol.ErrReplayedEvent, id)
	}
	return nil
}

// Has reports whether the event id is already indexed.
func (s *Seen) Has(ctx context.Context, eventID string) bool {
	have, _ := s.ix.Has(ctx, eventID)
	return have
}

// attachParents loads the parent ids of an event in the order they were signed,
// which is required because the parents array is part of the event id.
func (ix *Index) attachParents(ctx context.Context, e *protocol.Event) error {
	parents, err := ix.ParentsOf(ctx, e.EventID)
	if err != nil {
		return err
	}
	e.Parents = parents
	return nil
}

// scanEvent builds an Event from a row. Rows store the canonical payload text,
// decoded with json.Number so re-canonicalizing reproduces the stored event id.
func scanEvent(row scanner) (*protocol.Event, error) {
	var (
		id, kind, author, network, campaign, task, payload, signature, createdAt string
	)
	if err := row.Scan(&id, &kind, &author, &network, &campaign, &task, &payload, &signature, &createdAt); err != nil {
		return nil, err
	}
	fields, err := decodeCanonicalObject(payload)
	if err != nil {
		return nil, fmt.Errorf("store: canonical payload of %s: %w", id, err)
	}
	e := &protocol.Event{
		Kind:       kind,
		AuthorKey:  author,
		NetworkID:  network,
		CampaignID: campaign,
		TaskID:     task,
		Signature:  signature,
		CreatedAt:  createdAt,
		Payload:    fields,
		EventID:    id,
	}
	return e, nil
}

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// decodeCanonicalObject parses canonical JSON into map[string]any while keeping
// number literals exact (json.Number), so re-canonicalization is byte-identical.
func decodeCanonicalObject(text string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("store: expected a JSON object")
	}
	if dec.More() {
		return nil, errors.New("store: trailing JSON after the object")
	}
	return m, nil
}

// artifactRefs collects artifact addresses an event's payload references.
func artifactRefs(payload map[string]any) []string {
	if payload == nil {
		return nil
	}
	out := make([]string, 0, 4)
	for _, key := range ArtifactPayloadKeys {
		v, ok := payload[key]
		if !ok {
			continue
		}
		switch value := v.(type) {
		case string:
			if addr, ok := protocol.ArtifactAddress(value); ok {
				out = append(out, addr)
			}
		case []any:
			for _, item := range value {
				if s, ok := item.(string); ok {
					if addr, ok := protocol.ArtifactAddress(s); ok {
						out = append(out, addr)
					}
				}
			}
		case []string:
			for _, s := range value {
				if addr, ok := protocol.ArtifactAddress(s); ok {
					out = append(out, addr)
				}
			}
		}
	}
	sort.Strings(out)
	return dedup(out)
}

func dedup(in []string) []string {
	out := in[:0]
	seen := make(map[string]struct{}, len(in))
	for _, s := range in {
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func casRelativePath(hash string) string {
	if len(hash) < 2 {
		return "sha256/" + hash
	}
	return filepath.ToSlash(filepath.Join("sha256", hash[:2], hash))
}

func placeholders(n int) string {
	out := strings.Repeat("?, ", n)
	return out[:len(out)-2]
}

func chunks(in []string, size int) [][]string {
	if len(in) == 0 {
		return nil
	}
	if size < 1 {
		size = 1
	}
	out := make([][]string, 0, (len(in)+size-1)/size)
	for i := 0; i < len(in); i += size {
		end := i + size
		if end > len(in) {
			end = len(in)
		}
		out = append(out, in[i:end])
	}
	return out
}

// _ seenAdapter documents that the durable replay detector reports the same
// error value as the in-memory protocol.Seen detector.
var _ = protocol.ErrReplayedEvent
