# TASK P0-a (implementer: pi / strata185)

Read DEVELOPMENT.md sections 2.3, 5.2, 10 (SQLite schema), 14, 17, 21 first. Implement ONLY the scope below.

## Scope
Go module `github.com/project-abundance/abundance` in this directory (Go 1.25, stdlib only, no external deps).

1. `protocol/canonical.go` — RFC 8785 (JCS) canonical JSON: sorted object keys (UTF-16 code unit order), no whitespace, minimal string escaping per RFC 8785. Numbers: support integers exactly; reject non-integer floats with an error (document this limitation).
2. `protocol/event.go` — Event struct: `kind, author_key (hex ed25519 pubkey), campaign_id, task_id, parents []string, created_at (int unix seconds), payload (json object)`. Functions:
   - `EventID(e) = hex(sha256(canonical(e without signature)))`
   - `Sign(e, priv) -> signed event` (signature = hex ed25519 over EventID bytes)
   - `Verify(e) error` — rejects bad signature, mismatched id, unknown kind, payload > 64 KiB.
   - Allowed kinds: `campaign.create, task.create, task.claim, result.submit, verify.report, retract`.
3. `internal/store/cas.go` — content-addressed store on disk: `Put(bytes) hash`, `Get(hash)` re-verifies sha256 and errors on tamper, path = `<root>/sha256/<aa>/<hash>`.
4. `protocol/testvectors/` — at least 3 JSON vectors (input object, canonical string, sha256) and 1 signed event fixture with a fixed test key (seed = 32 bytes of 0x01, clearly marked TEST ONLY).
5. Tests: `go test ./...` must pass. Cover: canonical key order & escaping, float rejection, sign/verify roundtrip, tampered payload rejected, tampered signature rejected, replay of same event id is detectable (helper `Seen` set), CAS tamper detection.

## Rules
- Do NOT add servers, blockchain, network code, or external deps in this task.
- Do NOT touch the existing .md docs except creating `docs/STATUS.md`.
- When done, write `docs/STATUS.md`: what is implemented, exact `go test ./...` output, known limitations. Do not claim anything you did not run.
- Run `gofmt -l .` and `go vet ./...` and fix issues.
