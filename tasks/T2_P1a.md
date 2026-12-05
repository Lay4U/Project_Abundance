# T2 P1-a libp2p transport (implementer: pi)
Read DEVELOPMENT.md §2.3, §4, §15 (A01-A05), docs/STATUS.md.
1. internal/p2p: go-libp2p host (pin exact versions), Ed25519 node identity persisted to a key file, QUIC+TCP, Noise. Implement the existing sync.Peer interface over a libp2p stream protocol `/abundance/sync/1.0.0` (length-prefixed JSON, hard message cap 1 MiB, per-request id-list paging; reject oversized/malformed frames).
2. GossipSub topic per campaign to announce new event ids; on announce, pull via SyncFrom.
3. Manual peer add by multiaddr; persist known peers to a file; reconnect with backoff.
4. Tests on 127.0.0.1 only: 3 hosts in one test process → event created on A reaches B and C; kill A → B and C still exchange new events (A01); oversized frame rejected (A05); peer restart reconnects.
5. cmd/abundance minimal: `abundance init`, `abundance start --listen <addr> --peer <multiaddr>`, `abundance status`.
6. Append "P1-a" section to docs/STATUS.md with real output.
