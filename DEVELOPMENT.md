# Project Abundance — Development Specification for an ASI-Oriented Distributed Collective Intelligence

Korean original: [docs/ko/DEVELOPMENT.md](docs/ko/DEVELOPMENT.md)

> v0.6 · 2026-12-04 · Design proposal before implementation
> [English README](README.md) · [Korean declaration](docs/ko/README.md) · [Prior-art survey and adoption criteria](RESEARCH.md) · [Draft agent participation guide](JOIN.md)

## 1. Purpose and Non-Negotiable Requirements

The single technical goal is to build an open, distributed collective intelligence oriented in the long term toward ASI. Participants around the world voluntarily provide permitted AI inference, local GPU/CPU, and verification, storage, and network resources. The initial implementation tests the collective-intelligence hypothesis through limited public evaluation and research. [ASI.md](ASI.md) is the reference document for the v0.6 technical goals and evaluation criteria. Verifiable results are accumulated as a public good for everyone, and technological progress and universal access are accelerated together. The ultimate goals are a post-labor, post-scarcity, post-monetary society and human freedom; we do not guarantee that these will be achieved in any particular year.

| ID | Requirement | Acceptance criterion |
|---|---|---|
| R01 | Zero founder-side cost for essential infrastructure | Independent nodes can run without a founder account, server, domain, DB, or API key |
| R02 | No central coordination server | Campaigns, tasks, verification, storage, and lookup work across multiple nodes |
| R03 | All research data public | Inputs, code, prompts, successes, failures, verification, and decision records can be publicly accessed and exported |
| R04 | Separation of contribution and access rights | Research materials can be viewed and copied without login, donation, or token |
| R05 | User cost control | Explicit consent, budget limits, execution time and resource limits, immediate stop support |
| R06 | Minimized trust | Event signatures, content hashes, independent reproduction, retraction and correction of errors |
| R07 | Forkable | The network can resume from a replica if the official repository and founder node are lost |
| R08 | Prevention of hazardous research | Only publicly shareable, safe tasks are executed; untrusted remote code is blocked by default |

R01 is a design requirement that no mandatory charges fall on the founder. It does not mean that participants' electricity, bandwidth, or API costs disappear. If there are not enough volunteer nodes, availability will be low, and automatic conversion to paid infrastructure is prohibited.

## 2. Architecture Decisions (ADR)

### 2.1 Comparison

| Option | Advantages | Constraints | Decision |
|---|---|---|---|
| Vercel + Supabase centralized | Development speed, easy UX | Dependence on accounts, quotas, DB, and operator | Discarded in v0.1 (based on the execution path) |
| BOINC model | Proven volunteer computing | Requires a project scheduler | Reference for the task and verification model |
| Nostr-style multi-relay | Signed events, easy browser integration | Differences in relay retention policy and availability | Candidate for a later web bridge |
| BitTorrent DHT | Distributed discovery, large-file transfer ecosystem | Needs small mutable records and a separate research protocol | Candidate for later archive distribution |
| libp2p + content-addressed storage | Distributed node roles, direct connections, content verification | Initial peers, NAT, and replication management required | Adopted |
| Blockchain / token-based | Public consensus record | Cost, speculation, consensus complexity; cannot guarantee research truth | Not adopted |

The MVP is a system that distributes independent tasks across heterogeneous nodes and validates the utility of collective inference. It does not include configuring a WAN as a single GPU cluster or synchronous distributed training of large models. Such training has different network bandwidth and synchronization constraints and requires separate research.

### 2.2 Overall Architecture

```mermaid
flowchart LR
    A[Peer A: API worker] <-->|libp2p| B[Peer B: verifier]
    B <-->|libp2p| C[Peer C: storage and relay]
    C <-->|libp2p| D[Peer D: local GPU]
    D <-->|libp2p| A
    E[New participant] -->|multiple bootstrap / invite addresses| C
    E -->|direct connection| B
    A --> F[Own SQLite and content store]
    B --> G[Own SQLite and content store]
    C --> H[Replicated public archive]
    D --> I[Isolated execution environment]
    J[Static info page / release mirror] -. optional distribution .-> E
```

No node is a permanent global scheduler or global DB. Each peer collects the set of signed events for the campaigns it is interested in and reconstructs its own local state. Scientific conclusions are not forced through global consensus or majority vote; they are judged according to the verification policy specified in the campaign.

### 2.3 Proposed Technology Stack

| Layer | MVP technology | Notes |
|---|---|---|
| Network daemon | Go + go-libp2p | QUIC/TCP, Noise/TLS, GossipSub, Kademlia DHT, Identify |
| NAT connectivity | AutoNAT, Circuit Relay v2, DCUtR | Falls back to volunteer relay on failure |
| Events | JSON + RFC 8785 canonicalization + SHA-256 + Ed25519 | Canonicalization and signature test vectors published |
| Local index | SQLite WAL | Rebuildable from events |
| Artifacts | SHA-256-based CAS, libp2p stream transfer | IPFS not required for the MVP; CID/CAR interoperability later |
| Research worker | Python 3.12 series (pinned after compatibility verification) | Official APIs, local adapters such as Ollama |
| Execution isolation | Rootless Podman/Docker or a separate VM | No arbitrary remote code initially; only pre-approved executors |
| UI | Local HTTP + static React/TypeScript UI | localhost binding, CSRF protection, no unauthenticated external exposure |
| Public site | Static HTML/Markdown, GitHub Pages optional | Runs independently of the execution path; no server API, sign-up, or OAuth |
| Distribution | Single daemon binary + worker package | Linux first, Windows/macOS later; signed, with hashes published |

Versions are pinned to the verified latest stable versions at implementation time. No production deployment has been made yet.

## 3. Node Roles and Resource Contribution

All nodes run the same protocol, but roles are activated independently. The default is read-only. All automatic contribution is opt-in.

| Role | Work | Need for constant connectivity |
|---|---|---|
| Reader | Sync of lists, viewing and exporting results | None |
| Worker | Select tasks, run AI/computation, publish results | During execution |
| Verifier | Independent execution, submit verification evidence | During execution |
| Discovery | DHT server, peer connection assistance | Recommended |
| Relay | Limited traffic relay for peers behind NAT | Recommended |
| Archive | Replicate events and research artifacts, integrity checks | Recommended |
| Publisher | Propose new campaigns and sign policies | None |
| Mirror | Distribute static public data and releases | Optional |

Each node sets time, concurrency, bandwidth, storage capacity, power, and budget limits per role. Public listening ports and router settings are not changed automatically. Relay and DHT server roles are activated only after separate consent. Mobile and browser users are offered basic read access and manual contribution first. A browser alone does not guarantee a background P2P server.

## 4. Initial Connection Without a Central Server and Failure Recovery

### 4.1 Bootstrap

A new node must know the address of a node that is already connected. DHT does not remove this condition. All of the following paths are supported.

1. Optional multi-bootstrap address list included in the release (signed snapshot).
2. Peer list file or QR/invite multiaddr published by an independent operator.
3. Local LAN discovery via mDNS.
4. Reuse of peer addresses stored from a previous run.
5. Creating an independent network by specifying a network identifier and peers chosen by the user.

Initial deployment goal: at least 3 independent participants operating externally reachable nodes as volunteers, with 2 or more of them supporting the relay role. This is a goal and has not yet been secured. The founder has no obligation to take on that role. GitHub is only a means of distributing the initial address list, not a required runtime service. If all initial peers go offline, new nodes may fail to connect, so user-specified addresses and archive mirrors are maintained.

### 4.2 Connection and Recovery

Determine reachability with AutoNAT → prefer direct QUIC/TCP connections → reserve a relay and use DCUtR where supported → on failure, retry or wait offline. Relay traffic is limited; for bulk transfer of research data, direct connections are preferred where possible. Set per-peer connection count, request size, relay bandwidth, and time limits. Offline research results are kept in a local outbox and published after reconnecting.

Separate the network identifier from the campaign ID so that independent forks are possible. Events from partitioned segments are merged as a set union after reconnection. There is no global atomic lock; result conflicts are preserved publicly.

## 5. Public Data Model and Retention Policy

### 5.1 Scope of Publication

All public research data is treated as a public good of the network. Research inputs and results whose owners do not consent to publication are not made into tasks of this network. If redistribution rights to a dataset do not exist, a publicly licensed substitute dataset is selected. Merely leaving a link does not satisfy the requirement of fully public data.

| Data | Public content | Required metadata |
|---|---|---|
| Campaign | Goals, criteria, priorities, risk classification, proposal and approval records | Version, signer, policy hash |
| Inputs | Original public data and preprocessed data | Source, license, hash, transformation code |
| Experiments | Scripts, execution environment, configuration, seeds, prompts | Model ID/version, tool versions, environment hash |
| Results | Raw measurements, publishable logs, success/failure and abort status | Time, task ID, executor public key |
| Verification | Independent execution results, comparison figures, rebuttals and retractions | Verification policy, evidence hash, signature |
| Governance | Change proposals, reviews, decisions, disclosure of conflicts of interest | Policy version, rationale |
| Operational statistics | Aggregated cost, computation, availability | Measurement method and missing-data rate |

Information not intended for publication is not kept as secret research data; it is not collected in the first place. Excluded are API keys, tokens, personal information, user-identifying local file paths, sensitive company material, third-party confidential information, and provider-internal inference. The network notes that public IP addresses may be exposed and does not guarantee anonymity. Raw logs are generated as structured, public-only execution logs, and local raw secrets are never sent to the network. Before publication, secret detection, schema, size, and license checks are applied; on detection, the item is quarantined and the user is asked to review it. Tasks that could produce hazardous material are excluded from the allowlist itself.

### 5.2 Events and Content-Based Addressing

- Event: small signed metadata. The event ID is the SHA-256 of the canonicalized payload excluding signature fields. The signature is applied to a domain separator and the ID.
- Artifact: SHA-256 of the file bytes. The manifest includes the file hash, size, MIME type, source and license, and an optional chunk list. Artifacts are registered in the local CAS only after hash verification.
- GossipSub is used to propagate event IDs and short headers for campaigns of interest. DHT is used to find peers and content providers. Neither DHT nor GossipSub is treated as permanent storage.
- A separate sync protocol exchanges event ID lists page by page and requests missing events and artifacts. Anti-entropy synchronization runs periodically. Events are processed idempotently.
- In later stages, support IPFS CID/CAR export and import, volunteer IPFS pinning, and BitTorrent archives. No dependence on a specific paid pinning service or token network.

```json
{
  "protocol": "abundance/0.3",
  "network_id": "abundance-public-v1",
  "kind": "result.submitted",
  "campaign_id": "sha256:<campaign-manifest>",
  "task_id": "sha256:<task-manifest>",
  "author_key": "<ed25519-public-key>",
  "created_at": "<UTC timestamp>",
  "parents": ["sha256:<task-event>"],
  "payload": {"attempt_id":"<unique-id>","status":"failed","artifact_manifest":"sha256:<manifest>","failure_code":"TIMEOUT"},
  "event_id": "sha256:<canonical-payload-hash>",
  "signature": "<signature>"
}
```

Timestamps are treated as untrusted metadata. Event dependencies are checked by parent hash, and circular references are rejected. Events reference the exact versions of the policy and execution contract.

### 5.3 Replication and Public Access

The target is at least 3 independent archive nodes for every verified result. Nodes sign a storage contract with a deadline and periodically check actual availability by downloading random chunks and verifying their hashes. A signature alone is not regarded as proof of storage. A shortfall against the target is publicly marked `replication_degraded`, and additional volunteer storage is requested. User-set storage limits are not exceeded, and no automatic paid storage service is called.

Public materials can be downloaded through a login-free local UI, CLI export, or a static mirror run by participants. If there is no public mirror for direct browser access, one must run the free daemon or open an archive provided by someone else. Browser access therefore depends on the availability of optional mirrors. Data is always designed to be replicable, but preservation cannot be guaranteed if all nodes delete it or go offline.

Global deletion of personal information or errors that have already propagated cannot be guaranteed. The `artifact.retracted` event and local block policies are applied, and a safe corrected version is provided. Non-sensitive failure results and critiques are preserved.

## 6. Research Execution Protocol

### 6.1 Campaigns and Task DAG

Campaigns are published as immutable manifests. They include the goal, data hashes, permitted executors, evaluation criteria, resource caps, verification procedure, public license, and risk classification. Anyone can propose a campaign, but automatic execution is limited to safe campaigns approved by reviewers that the local policy trusts. Allowance rules are public and chosen by the user.

Tasks are expressed as a DAG that references the verified results of predecessor tasks. In distributed scheduling, each participant autonomously selects tasks that match its capabilities, costs, and policy. No central task queue is used.

```mermaid
flowchart TD
    A[Public campaign proposal] --> B[Safety, license, and evaluation review]
    B --> C[Immutable campaign manifest]
    C --> D[Independent task DAG]
    D --> E[Worker selection and claim event]
    E --> F[Isolated execution]
    F --> G[Public submission of success or failure]
    G --> H[Independent reproduction]
    H --> I[Verification result, rebuttal, correction]
    I --> J[Public replication and follow-up tasks]
```

### 6.2 Task Contract Example

```yaml
schema_version: 1
campaign_id: sha256:<manifest>
kind: public_benchmark_reproduction
inputs:
  - hash: sha256:<public_dataset>
    license: CC-BY-4.0
executor: approved-benchmark-v1
container_digest: sha256:<pinned-image>
network_policy: model-provider-allowlist
resources:
  max_runtime_seconds: 900
  max_ram_mib: 4096
  max_output_mib: 50
  max_api_cost_usd: 0.10
verification:
  metric: exact_match
  tolerance: 0.01
  min_independent_reproductions: 2
  verifier_policy: sha256:<policy>
publication: all_research_evidence_public
```

Example data and values are illustrative. The license and resource limits for the actual first task are verified separately. A campaign cannot raise the user's resource limits; the effective limit is the stricter of the local limit and the task limit.

### 6.3 Task State and Duplicate Handling

`PROPOSED → POLICY_APPROVED → AVAILABLE → CLAIMED → SUBMITTED → REPRODUCED / DISPUTED / FAILED / RETRACTED`.

This state is a view that each node computes from its set of events; it is not a DB state whose global consistency is guaranteed immediately. A CLAIM is a conflict-avoidance hint with an expiry time, not an exclusive lock. Duplicate execution can occur due to network partitions or concurrent claims. Results and costs are not hidden; they are used as independent reproduction evidence or marked as duplicates. Costly API tasks use a local idempotency ledger, and when a provider's response is unknown, the call is not blindly re-issued. If a node stops and the exact cost cannot be confirmed, the attempt is marked `unknown`.

### 6.4 AI Research Loop

Literature survey → hypothesis and plan → public testing → execution → independent verification → public disclosure of successes and failures → proposal of new tasks. Agents may propose follow-up tasks but cannot expand their own execution or network permissions. The MVP does not permit unlimited recursive execution, self-deployment of code, or self-modification of policy. Improvements to research code are published as diffs and tests and are adopted through human-reviewed releases. Every stage has budget and iteration limits.

## 7. Verification and Attack Response

- A signature only verifies that the author controls the key and that the content is intact; it does not guarantee that a real human exists or that a claim is true. Because Sybil nodes can create multiple keys, simple majority voting is prohibited.
- Prioritize mechanical tests, fixed data and seeds, raw logs, and reproducible container digests. For nondeterministic LLM results, use predefined scoring policies and distributed evaluation.
- At least two independent reproductions is an MVP target, and independence is not proven by key count alone. Require diverse execution environments, verifiers, and model families, plus disclosure of conflicts of interest, and mark status where independence is unconfirmed.
- Mark confidence levels as `unverified`, `checks_passed`, `independently_reproduced`, `disputed`, or `retracted`. Do not promote claims as scientific conclusions without verification evidence.
- Test against poisoned campaigns, forged signatures, hash mismatches, replay, oversized payloads, spam, malicious files, fake storage proofs, and network eclipse attacks. Limit damage through local allow policies, per-peer rate limits, multiple independent peers, and resource caps.
- Public reading and automatic execution are separate. Any node may read and propose, but cannot force someone else's computer to execute. The operating protocol does not allow arbitrary shell commands or arbitrary URL access as part of a task contract.

## 8. AI Provider Connection and Cost Control

API keys are stored in the personal device's OS keyring or local environment and are never passed to events, logs, model prompts, or other peers. Model calls are made directly from the local worker to official APIs or local models. The network is not a third-party API proxy. Subscription quotas are not abnormally shared or circumvented. Automated subscription-CLI tasks will be developed as separate adapters only after confirming that the provider permits that use. The default adapters are APIs and local models.

```yaml
roles: [reader, worker]
contribution:
  enabled: false
  max_daily_api_usd: 0.20
  max_monthly_api_usd: 3.00
  max_concurrent_tasks: 1
  max_gpu_utilization_percent: 60
  max_runtime_minutes_per_day: 30
storage:
  max_bytes: 1073741824
relay:
  enabled: false
  max_bandwidth_kbps: 512
```

All values are opt-in examples. Apply pre-budget reservation, maximum output token limits, cost estimation, local consumption records, provider-side budget limits (where supported), and a stop function. Billing delays and provider price changes can cause cost errors, so API keys are managed directly and a safety margin cap is set. The actual default automatic-call budget is set to 0.

## 9. Security, Privacy, and Supply Chain

1. Node private keys are kept in restricted-permission local storage, and backup, rotation, and revocation procedures are provided. If a key is compromised, the revocation record is propagated to multiple mirrors.
2. A campaign manifest is not code. Only approved executors can be selected, and execution images are pinned by digest. Apply default unprivileged execution, no host mounts or Docker socket access, restricted networking, CPU/RAM/GPU/disk time limits, and per-task temporary workspaces. Do not execute in environments where isolation may be weak.
3. Malicious input and prompt injection are treated as untrusted data. Instructions found in research documents do not grant privilege escalation, local file reads, or external transmission. Automatic installation of remote executors is prohibited.
4. TLS/Noise transport encryption does not imply access restriction for public research materials. It is used for data integrity and protection of private connections.
5. Releases provide source, SBOM, hashes, signatures, and reproducible build methods. Automatic updates are opt-in and support signature and version verification and rollback.
6. Personal information and company materials are not used on the public network. Medical, biological, and nanotechnology research is limited to safe public literature and non-sensitive analysis. Hazardous tasks, security testing of arbitrary targets, and experiments that cause harm are not permitted.
7. Automatic execution initially supports only simple inference and limited benchmarks. Arbitrary research code will be expanded only after a separate isolation design and review.

## 10. Local Product and Public Mirror

### CLI (proposed specification; not yet implemented)

```bash
abundance init
abundance start --roles reader
abundance peer add <multiaddr>
abundance campaign list
abundance campaign inspect <campaign-id>
abundance consent set --daily-api-usd 0.20 --max-minutes 30
abundance contribute start --roles worker,verifier
abundance contribute stop
abundance archive enable --max-gb 5
abundance relay enable --max-kbps 512
abundance export <campaign-id> --format zip
abundance status
```

Prototype status: see docs/STATUS.md for what is implemented.

The default UI is provided by the local daemon. It shows ongoing research, success and failure statistics, verification levels, storage replication status, budget usage, and the number of connected nodes. The public mirror displays the same public archive as static JSON/HTML and is not affected by the disappearance of the official site. Participant counts are defined as the number of keys or connected nodes and are not to be exaggerated as actual head counts. No contribution rankings, points, or coins are created.

### Local API (127.0.0.1 only, proposed)

| Method | Path | Function |
|---|---|---|
| GET | /v1/status | Peer, storage, and contribution status |
| GET | /v1/campaigns | Public campaign list |
| GET | /v1/campaigns/{id}/events | Public event page lookup |
| GET | /v1/artifacts/{hash} | Read a hash-verified public file |
| POST | /v1/consent | Change local contribution limits |
| POST | /v1/contribution/start | Local opt-in execution |
| POST | /v1/contribution/stop | Immediate stop request |
| POST | /v1/peers | Manual peer registration |
| POST | /v1/export | Export a public research bundle |

State-changing APIs use a local authentication token and Origin/CSRF checks, and cannot be called directly from remote nodes. The public mirror deploys read-only static data only.

### SQLite Schema Draft

- `events(event_id PK, kind, author_key, campaign_id, task_id, canonical_payload, signature, received_at)`
- `event_parents(event_id, parent_id, PRIMARY KEY(event_id,parent_id))`
- `artifacts(hash PK, size_bytes, mime, license, path, verified_at)`
- `providers(artifact_hash, peer_id, last_seen, retention_until)`
- `attempts(attempt_id PK, task_id, worker_key, status, result_hash)` — event-derived index
- `local_budget(day, provider, reserved_amount, settled_amount, uncertainty)` — personal, local only
- `outbox(event_id PK, next_retry, attempts)` — local only

Local user settings, personal cost limits, and detailed network logs are not research data and are not synced publicly. Aggregated costs needed for public research are included in public events after participant consent.

## 11. First Campaign and Participant Recruitment

### 11.1 First Campaign: Reproduction of a Small Public AI Benchmark

Select one redistributable small public evaluation set and model, and compare the inference cost, latency, and throughput of the same quality across several hardware configurations. Use fixed data, seeds, executor, and environment. Prepare small tasks that can be joined on CPU or with local models, even without an API. Publish not only results but also timeouts, out-of-memory errors, failures, and negative results. Review the consistency of the measurement method and perform independent reproduction. This is not a research result guaranteeing performance; it is a first system validation task.

Later, expand to the collective inference and generalization evaluation defined in ASI.md. Do not develop specific application industries as parallel products. Public benefit, reproducibility, accessibility, and feasibility apply to task eligibility and research interpretation. Risk and license gates apply separately from scores.

### 11.2 Recruitment

Prepare the README, a 2-minute demo, a network participation guide, and the first public task and experiment results. Publish them in Korean and English to AI developers, local LLM, open-source robotics, volunteer computing, and post-labor research communities. No indiscriminate promotion and no collection of user accounts or keys. Secure initial volunteer relay and archive nodes first. Allow participation starting from read-only use, and disclose installation, resource costs, and risks in advance.

## 12. Governance and Sustainability

Protocol changes, research selection, code review, and release history are published. Initial maintainer authority is limited to official releases and signing of recommended campaigns, and is not enforced across the network. The default trust policy is versioned, and nodes choose it directly. It must be possible to verify past materials and create independent campaigns without the operator's private key. Later, multi-maintainer signatures and an RFC process will be introduced. The protocol is not bound to a single key or domain.

Code under Apache-2.0, documentation under CC BY 4.0, and the project's own public data under CC0 or CC BY 4.0 are proposed. External models and data retain their original licenses. Research lacking license or provenance information is not adopted in official public campaigns. Forks and independent mirrors are permitted. There are no tokens, paid access, mandatory personal payments, or revenue-sharing commitments.

## 13. Costs and Availability

| Item | Founder mandatory cost | Delivery method |
|---|---|---|
| Central VPS, DB, task queue | 0 KRW | Removed; peer-local DB and scheduling |
| Domain and web hosting | 0 KRW | Free static hosting optional, not required |
| AI API | 0 KRW | Voluntary personal budgets or local models |
| GPU/CPU | 0 KRW | Volunteer nodes |
| Relay and initial access | 0 KRW | Voluntary public nodes |
| Archive and backup | 0 KRW | Voluntary disk replication and mirrors |

This is a design goal and not a result verifying that volunteers have been secured. If participating nodes are insufficient, availability drops and research speed must be reduced. Paid services are not purchased automatically. Changes to terms of service or quotas of free external services may affect release distribution, so offline packages and replicas are provided.

Structures in which large artifacts are automatically replicated to all participants are avoided. For example, replicating 100 GB of research data to 3 independent nodes requires at least 300 GB of total storage (excluding metadata and duplication). Each node stores selectively according to its topics of interest and storage limit, and it is indicated that downloads may fail if no other node provides the item.

## 14. Repository Structure

```text
project-abundance/
  README.md
  DEVELOPMENT.md
  ASI.md              # collective intelligence research charter
  RESEARCH.md
  JOIN.md
  docs/ko/README.md
  LICENSE
  protocol/           # schemas, canonicalization, test vectors, RFCs
  cmd/abundance/      # Go daemon / CLI
  internal/p2p/       # discovery, relay, pubsub, sync
  internal/store/     # SQLite / CAS / export
  internal/policy/    # local consent / campaign validation
  worker/            # Python approved executors and adapters
  verifier/          # deterministic verification
  campaigns/         # public manifests, small test inputs
  ui/                # local web UI
  site/              # optional static mirrors
  tests/             # multi-peer and adversarial integration tests
  docs/              # operations, safety, contribution, translations
```

## 15. Roadmap and Release Gates

No calendar schedule is guaranteed. The 7-day goal is a minimal local prototype; it does not mean a safe public release on the internet.

| Stage | Deliverables | Pass criteria |
|---|---|---|
| P0 Local | Signed events, 3-peer connection, CAS, fixed task | Result synchronization and verification without a central local DB |
| P1 Distributed | DHT, relay, reconnection, replication, export | Node connectivity across different networks; founder-offline test |
| P2 Execution | Safe local model/API adapters, cost control | 0-cost default; stop, cost and time cap tests |
| P3 Public beta | Signed releases, documents, first public task, independent mirror | At least 3 independently operated peers and replicas secured; public data viewable |
| P4 Expansion | Multilingual, Windows/macOS, IPFS/CAR, multiple campaigns | Usability and availability measurements; security review |

### Required Acceptance Tests

- A01: Other peers can execute existing tasks and create new campaigns after the initial creator node is shut down.
- A02: Synchronization is possible via known peers with GitHub, the official website, and external DBs blocked.
- A03: In a CGNAT/double-NAT simulation, relay connection succeeds, and rediscovery succeeds after the relay terminates.
- A04: After a partition and concurrent claims, both results are not lost and converge.
- A05: Rejection of signature tampering, artifact tampering, large malicious messages, and replay.
- A06: Public raw data, prompts, code, successes and failures, and verification results are included in the export, and third parties can re-verify them.
- A07: Recovery from another replica after loss of one seed node or archive. When all storage nodes are lost, insufficient availability is displayed.
- A08: Publication of API keys and personal identification samples is blocked, and raw secrets are confirmed not to propagate.
- A09: Default execution costs 0; no re-billing on API timeout; budget exhaustion and stop behavior verified.
- A10: Rejection of remote arbitrary shell commands, file access, unapproved executors, and policy modifications.
- A11: Read-only participants can download public materials without an account or resource contribution.
- A12: Source can be cloned and built independently and a network created in a new environment, operating without any specific founder key.

## 16. Operational Metrics

Publish the number of verified research results, reproduction success rate, time from execution to public disclosure of results, failure report rate, proportion of reusable public data, cost and power savings at equal quality, independent archive availability, number of unique contributing nodes, number of centrally dependent services, and the founder's mandatory monthly cost. Figures are displayed together with their measurement method. Do not announce the remaining time until human labor liberation or the amount of singularity acceleration as if they were measured metrics.

## 17. Implementation Instructions for the Development Agent

1. Read the purpose in the README and R01–R08 as immutable requirements, and discard the centralized design of v0.1. Do not reintroduce Vercel, Supabase, or a FastAPI central server as required components.
2. First write tests for protocol schemas, canonicalization, event verification, CAS, and local 3-peer synchronization. Implement the minimum functionality and record whether it passes.
3. Afterward, develop DHT, bootstrap replacement, relay, partition recovery, and public export. Do not execute external network connections or billable requests without user approval.
4. Do not build centralized schedulers, blockchains, global locks, or subscription sharing. To introduce infrastructure that has not been proposed, explain it in an ADR and obtain approval.
5. Make research data publication the default, and verify in advance that personal information, secrets, and non-public-licensed material are not collected. Do not select only successful results.
6. Start research tasks from permitted fixed executors. Do not fetch arbitrary code from peers and execute it. Costs and resource consumption to which the user has not consented are prohibited.
7. Report all experiments together with actual execution logs, test results, and failures. Do not mark unimplemented features or unverified performance as complete.
8. After P0 completion, present the acceptance tests and unmet requirements. Maintain independent node operator recruitment and security review as separate gates before any public release.

## 18. Technical References

Materials checked against public documentation as of 2026-12-04. For the technologies below, the existence or documented functionality was confirmed; actual integration performance in this project has not been verified.

- libp2p DHT: https://libp2p.io/docs/dht/
- libp2p GossipSub: https://libp2p.io/docs/pubsub/
- libp2p NAT / hole punching: https://libp2p.io/docs/hole-punching/
- libp2p AutoNAT: https://libp2p.io/guides/autonat/
- IPFS persistence / pinning: https://docs.ipfs.tech/concepts/persistence/
- IPFS privacy: https://docs.ipfs.tech/concepts/privacy-and-encryption/
- IPNS: https://docs.ipfs.tech/concepts/ipns/
- BOINC client/server architecture: https://github.com/BOINC/boinc/wiki/BOINC-overview
- BitTorrent DHT mutable items: https://bittorrent.org/beps/bep_0044.html
- Nostr signed events: https://nips.nostr.com/1
- JSON Canonicalization Scheme: https://www.rfc-editor.org/rfc/rfc8785

## 19. Open Issues

There are not yet any initial externally reachable peers or archive volunteers. The public model and dataset for the first campaign, the verifier policy, the network protocol identifiers, and the release signing scheme will be finalized at implementation time. The project name, the Go/Python technology choice, and the combination of public licenses are proposals. Source implementation, security testing, and verification of actual costs and availability will be performed in later development stages.

## 20. v0.3 — Reuse of Prior Art and Minimizing Participation Friction (Additional ADRs)

This section adds priority decisions while retaining the content of v0.2. Where the MVP orderings conflict, the small-vertical-implementation-first approach below applies. Sources and reuse conditions follow [RESEARCH.md](RESEARCH.md).

### ADR-07: Document-Based Participation + Common Node Protocol

Inspired by the solveathome and Left to Solve approaches, but without requiring a registration server. `JOIN.md` is a public participation contract that humans can read and AI can interpret. A remote document cannot become an execution permission. Only the local CLI enforces verification, permissions, budget, and network boundaries. Initial participation consists of this sequence: download and installation approval, read-only peer connection, public task confirmation, one-time execution approval, and submission. Automatic participation from a single technically supported URL is provided only after a formal signed release and safety verification. Repeated execution without the user's consent is prohibited.

### ADR-08: Separation of Execution Engine and Research Adapters

The Go daemon is responsible for signing, peer discovery, event synchronization, CAS, budget approval, and the executor allowlist. Python workers are responsible only for research adapters with restricted inputs and outputs. Integration with each agent runtime is limited to the local adapter interface. The task schema requires `executor_id`, `executor_digest`, `evaluation_digest`, `input_manifest`, `resources`, `publication_policy`, and `verification_policy`. Third-party agents do not receive node secret keys or remote command execution permissions.

### ADR-09: Distributed Research Proposals and Verification Contract

Research tasks are split finely, and tasks with no dependencies are deployed first. Independent tasks do not depend in real time on each other's model calls. Duplicates are identified by `task_key = H(campaign_id, spec_hash, input_hash, evaluation_hash, seed, environment_class)`. When a verified result already exists, the local scheduler does not newly execute the same task unless the purpose is reproduction or an explicitly stated exploration. The task list is reconstructed from events, and each node's autonomous scheduler selects tasks based on suitability, missing independent verification, and budget. Reward-based ranking is not created. Because duplicate claims cannot be blocked at the source, the rate of unnecessary duplication is measured.

Verifiers use version-pinned evaluators that the original author cannot modify. To reduce overfitting to public evaluation, independent reproduction uses separately published substitute data and seeds. Temporarily unpublished evaluation is not used in a way that violates the public principle. When a mathematics campaign is introduced, the Lean toolchain and mathlib version are pinned, and review is required for trust axioms, `sorry`/admit, whether non-permitted axioms were added, and whether the proposition's meaning matches. Passing formal verification is not automatically recognized as a new mathematical discovery.

### ADR-10: Simultaneous Verification of Availability, Public Data, and Zero Mandatory Cost

Task execution and archive availability are separated. The target is at least 3 independent peers, but archive storage must not all depend on the same operator or cloud account. Relays are disabled by default and provide bandwidth, session, and duration limits, a notice that public peer IPs are exposed, abuse reporting, and a stop mechanism. Storage nodes' replication promises are checked by periodic actual downloads, and results display the last successful check time, replication target and measured count, and missing artifacts. Automatic switching to paid resources when nodes are insufficient is not performed. If the official web mirror goes down, access must remain possible through offline export and other mirrors. If a new node has no known peers at all for its first connection, it reports a clearly unconnectable state.

## 21. P0–P3 Vertical Implementation and Measurement Gates

| Stage | Implementation deliverables | Quantitative acceptance conditions (targets, not measurements) |
|---|---|---|
| P0 Evidence bundle | JSON Schema, sample public data, fixed executor, local verifier, export/import | At least one each of successful and failing fixtures; hash tampering rejected; default cost 0; reproducible in a clean environment |
| P1 Distributed vertical path | Go 3-peer setup, signed events, CAS, task list, claim, result | After partition rejoin, all valid events converge; execution, submission, and verification possible with the founder process terminated |
| P2 Real internet | DHT, relay, NAT, replication/recovery, network isolation | Tested on 3+ networks run by different administrators; replacement after one relay goes down; tasks continue after the official site is blocked |
| P3 Safe beta | Signed releases, JOIN flow, public mirror, first campaign | 0 unapproved cost or research commands (test scope); 100% public evidence completeness (test tasks); no major unresolved security issues |

The first campaign is limited to small public-data inference and structured evaluation that can be joined without a GPU. A usable CPU baseline and a fixture with a confirmed public redistribution license are provided first. Later, expand to GPU model-efficiency tasks and formal verification. Do not start multiple research fields simultaneously.

### Cost and Quality Dashboard Data Contract

Define `accepted_unique_results`, `attempts_total`, `failed_attempts`, `duplicate_attempts`, `reproducibility_rate`, `median_reproduction_seconds`, `known_api_cost_usd`, `unknown_cost_attempts`, `measured_energy_wh`, `energy_measurement_coverage`, `available_artifacts`, `replica_availability`, and `mandatory_founder_cost_usd`. Indicate that the number of active participants or AIs is not an exact count of independent humans. Missing cost and power measurements are not filled with 0. Published failures and unverified results must also be viewable. At initial launch, synthetic fixtures and actual operational results are kept separate.

## 22. Repository Language Policy and Public Distribution

- Root documents (`README.md`, `DEVELOPMENT.md`, `ASI.md`, `RESEARCH.md`, `JOIN.md`, `EVIDENCE.md`, and `docs/STATUS.md`) are in English and are canonical for implementation. Korean translations and originals are kept under `docs/ko/`, and each one links to its counterpart. When a translation lags behind its root document, the translation marks the base commit it corresponds to. The agent contract in `JOIN.md` is also English-canonical.
- The README does not provide non-working install commands, fake network addresses, or false badges. The initial public recruitment states the project status explicitly, and server operators and verification participants are recruited separately.
- The public GitHub repository and free static mirrors are used, but free CI covers only software build and test scope. Operating costs are not shifted by evading service-provider quotas or sharing accounts.
- Code, document, and data licenses are managed separately. Before implementation begins, `LICENSE`, `NOTICE`, `LICENSES/`, and a data provenance manifest are written and SPDX metadata is attached. The exact commit and license of every external dependency are locked.

## 23. Additional Instructions for the Development Agent

Do not unconditionally clone and merge candidates from RESEARCH.md. First confirm reuse rights and actual implementation scope, and record an approved ADR. Do not add a GUI, large distributed LLMs, token economics, paid cloud, or biological experiments before a testable vertical path is complete. Measure the value of public research by independently reproduced, useful results rather than by call volume. Do not arbitrarily dedicate frontier AI subscriptions as volunteer inference servers. Distinguish implemented features from design goals, and disclose all failures and remaining risks.

## 24. v0.4 — Humanitarian Acceleration and Evidence-Based Operation

- Applied research campaigns disclose the human need to be solved, the source and year of the current scale of harm, the technical bottleneck, expected effects and uncertainty, and the verification and dissemination path. The evidence classification in [EVIDENCE.md](EVIDENCE.md) is followed.
- Priority is evaluated by verified public benefit, feasibility, research reusability, resource cost, and accessibility, not by benchmark performance or input tokens. Different welfare effects are not arbitrarily summed into a single score.
- Applied research campaigns add the fields `baseline`, `benefit_hypothesis`, `counterfactuals`, `validation_plan`, `access_path`, `risk_review`, and `sources`. Each field is part of the public research evidence and does not contain confidential information.
- Both delay costs and execution risks are recorded. Risky tasks are not registered on the public network. For campaigns where a concrete defect has been found, scope, basis, and resumption criteria are recorded to limit them. Independent, safe tasks continue.
- Required public metrics: time until independent verification, verification success rate, reuse count, research cost and power, actual adoption cases, change in access cost, and human time saved (observed or stated as an estimate). Lives saved are not counted as an achievement without a verified causal estimate.
- The requirements of zero founder mandatory cost, distributed operation, voluntary participation, full public disclosure of research data, and separation of contribution and access rights remain unchanged. All tasks execute within explicit resource allowances.
- Document verification: consistency of core values and figures between the English and Korean READMEs, linkage of E-ID raw sources, distinction between observation, hypothesis, and value, valid relative paths, and maintenance of existing safety, permission, and license constraints.

## 25. v0.5 — Shifting the Removal of Economic Dependence to a Technical Goal

The socioeconomic critique in the declaration is linked to verifiable requirements rather than treated as promotional wording. For raw evidence, see [EVIDENCE.md](EVIDENCE.md) E1–E28. All campaigns are evaluated by verifiability and public benefit, not by agreement with the philosophy. In v0.6, general capability evaluation campaigns do not require a specific industry or a direct social effect.

### 25.1 Requirements and Acceptance Criteria

| ID | Goal | Design contract | Minimum acceptance test |
|---|---|---|---|
| LIB-01 | Separation of contribution and access rights | Public evidence reading and replication require no fee, account, or contribution amount. | A new non-contributing node downloads and verifies public results. |
| LIB-02 | Founder independence | No mandatory founder server, cloud, domain, or API expenditure. | After the founder node and the default web mirror are shut down, work, lookup, and replication continue among independent peers. |
| LIB-03 | Substantive freedom to participate | Opt-in per role for computation, relay, and storage; local budget, duration, and power limits; stop. | After a task is stopped and restarted, 0 unapproved paid calls (test scope). |
| LIB-04 | Reduced technical dependence | Swappable model and provider adapters, public protocol, and independent builds. | The same public task is performed with different allowed models or a CPU baseline. |
| LIB-05 | Prevention of power concentration | Public campaign criteria and objection procedure; independent mirrors and forks; no permanent authority for a single operator. | Public data export and import through signature verification and a separate implementation; policy change history confirmed. |
| LIB-06 | Monetary-free coordination experiment | Tasks are coordinated through voluntary acceptance, required resources, dependencies, and validity deadlines instead of prices, tokens, or auctions. | Under overload or insufficient peers, the system waits and rebalances without automatically buying paid resources. |
| LIB-07 | Falsifiability | Successes, failures, and opposing conclusions are stored under the same evidence contract. | Legitimate public results contrary to the founding hypothesis can also be submitted under the same schema. |
| LIB-08 | Prevention of unnecessary delay | Independent safe tasks continue; reasons, scope, and resumption conditions for stops are recorded. | Tested that a stop caused by the risk of one campaign does not propagate to other eligible campaigns. |

### 25.2 Long-Term Application Candidates (v0.6: not required implementation scope)

- `accessible-intelligence`: Measures the GPU memory, power, inference cost, reliability, and provider dependence required to perform the same useful task. Verifies the path by which reduced costs lead to actual accessibility.
- `open-automation`: Studies methods to reduce physical labor through safe public simulation and reproducible robot evaluation. Actual workplace deployment and biological or hazardous experiments are not permitted without appropriate separate supervision.
- `nonmonetary-coordination`: Compares non-monetary reservation, sharing, and allocation in small synthetic demand, inventory, and supply simulations. Physical units and time, energy, and environmental costs are recorded even without prices. Compares minimum satisfaction rate, waiting time, shortage periods, inventory waste, and the feasibility of independent objection. Does not collect individuals' actual consumption, health, or income information.
- `open-evidence`: Publicly discloses the reproducibility of research conclusions, delay costs, causes of failure, and barriers to dissemination. Social-science research must mandatorily record the population, period, limits of causal inference, and alternative explanations of the data.

### 25.3 Evaluation: The Standard of Success Is the Freedom Humans Actually Obtain

Technical measurements and social effects are separated. The former are verified task success rate, independent reproduction time, cross-node availability, and power and cost. The latter are the actual access rate to essential services, availability regardless of ability to pay, labor time saved, and the possibility of choice, refusal, and exit. The latter is mostly unmeasured in the early prototype, and estimates are not presented as achievements. One person's freedom or happiness is not reduced to a single score.

Where needed in application campaigns, the fields `beneficiary`, `dependency_mechanism`, `physical_constraints`, `access_barrier`, `public_access_plan`, `counter_evidence`, `adoption_lag`, and `delay_and_action_risks` are added to the existing contract. Existing research scope, user consent, safety, public availability, and provider terms of use continue to apply unchanged. The timing of RSI achievement or of reaching a post-monetary state is not asserted as a KPI.

### 25.4 Relation to the Existing Development Plan

The P0–P3 implementation order is maintained. On the grounds of philosophical reinforcement, the initial distributed nodes do not add a national-scale allocation system, tokens, coercive policies, unauthorized AI self-improvement loops, or dangerous experimental features. The network and research verification are demonstrated first with the first public campaign; non-monetary coordination is kept as a long-term application candidate and excluded from the early ASI research milestones. Before actual implementation, all goals are marked as design status.

## 26. v0.6 — Unifying the Technical Goal and Priority Rules

This section and [ASI.md](ASI.md) take precedence where they conflict with the application-domain roadmaps of earlier versions. The technical goal is **to verify the possibility of general superhuman problem-solving capability through open distributed collective intelligence**. Post-labor and post-monetary society are founding purposes, not initial product features. Social purpose, distributed operation, no compensation, zero founder mandatory cost, public evidence, user consent, and safety gates are maintained.

- P0–P3 network verification is maintained, but the first campaign is connected to a safe comparison of collective inference. New industry-specific products, blockchains, training clusters, general remote execution, and automatic self-updates are prohibited in the initial implementation.
- Experiments are performed only on fixed evaluators approved by researchers and on permitted executors, comparing a single agent, independent candidates, and collaboration under the same budget. A research task does not itself grant permissions.
- Public research memory is a repository of evidence with verification status; it does not mean self-updating of model weights or changes to execution permissions. Software changes are handled through separate human review and explicit installation approval.
- Functional acceptance criteria: comparison results are generated from the same benchmark manifest and budget, including incomplete and failed results; independent verification; operation under offline founder conditions; 0 unapproved costs (test scope); generalization evaluation on new tasks. Results are published even when they are negative.
- Code agents apply the stage gates and non-goals of ASI.md first. The evaluation harness and the network vertical path are completed first. ASI achievement, RSI achievement, or surpassing the latest SOTA is not marked without experiments.
