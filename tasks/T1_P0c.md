# T1 P0-c protocol alignment (implementer: pi)
Read docs/STATUS.md (both sections) and DEVELOPMENT.md §5.2, §6.1-6.3.
1. Align event format with §5.2: kind names exactly as §5.2 lists (e.g. result.submitted), ids with `sha256:` prefix, `network_id` included in signed body, created_at as specified. Regenerate test vectors (ABUNDANCE_UPDATE_VECTORS=1). Update all callers/tests.
2. Move TestKeyPair out of production code into an internal test helper package (internal/testkeys) — not exported from protocol.
3. Sign must enforce same payload/parents limits as Verify.
4. internal/state: derive §6.3 task state machine (PROPOSED→...→RETRACTED) purely from events; concurrent claims both kept; deterministic result regardless of event arrival order (test with shuffled orders).
5. Append "P0-c" section to docs/STATUS.md with real test output.
