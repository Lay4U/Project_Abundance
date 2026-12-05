# T3 P1-b discovery, relay, partition, replication (implementer: pi)
Read DEVELOPMENT.md §4, §5.3, §15 A02,A03,A04,A07 and docs/STATUS.md.
1. Kademlia DHT (go-libp2p-kad-dht) with multiple bootstrap addrs from config (no hardcoded founder node); campaign provider records.
2. AutoNAT + Circuit Relay v2 client/service (opt-in `relay enable --max-kbps`), DCUtR enabled.
3. Artifact replication: `archive enable --max-gb N` pulls and pins artifacts of followed campaigns; status reports replica count; if zero reachable holders, status shows "availability insufficient" (A07).
4. Tests (localhost only, in-process): 4 hosts, D only reachable through relay host R (simulate by connecting D only to R; use relay addr) → D syncs (A03 slice); bootstrap list where first entry is dead still joins (A02); partition+rejoin converges (A04); archive host removal then recovery from another replica (A07).
5. Append "P1-b" section to docs/STATUS.md. State honestly that real multi-network/CGNAT tests were NOT run.
