# Abundance Intelligence — ASI Research Charter

Korean original: [docs/ko/ASI.md](docs/ko/ASI.md)

> v0.6 · 2026-12-04 · Design and research hypotheses, not implemented
> [English manifesto](README.md) · [Korean manifesto](docs/ko/README.md) · [Distributed protocol](DEVELOPMENT.md) · [Prior art](RESEARCH.md)

## 1. Reduce the goal to one statement

**Build intelligence. Let intelligence help humanity solve problems. Abundance for everyone.**

The technical purpose of Abundance is to build open collective intelligence from intelligence and compute that people around the world provide voluntarily, and to study whether it can reach general superhuman problem-solving ability. The long-term goal is ASI (Artificial Superintelligence). Specific biotechnology, robots, a moneyless allocation system, and individual application services are possible uses of this intelligence; they are not a required product list of the project.

- **Why:** A civilization in which humans need not labor and compete for survival; conditions for health, peace, freedom, and happiness.
- **What:** Accessible collective intelligence and a verifiable public knowledge base.
- **How:** Voluntary contribution, distributed operation, a fixed evaluation contract, independent verification, and an open research process.

Achieving ASI is a hypothetical long-term goal. It cannot be guaranteed with current technology, and there is no basis to expect reaching it faster than other frontier companies. Achieving the goal while undermining human control and voluntary participation contradicts the founding purpose.

## 2. Separate intelligence from amount of compute

| Dimension | Definition | Verification |
|---|---|---|
| Throughput | Number of independent tasks completed per unit time | Completion count, valid-result rate, p50/p95 latency |
| Depth | Ability to solve hard tasks | Success rate by predefined difficulty level |
| Generality | Ability to adapt to new tasks and domains | Success on newly created tasks, per-domain performance, and worst domain |
| Reliability | Ability to deliver correct results repeatedly | Repeat success rate, error rate, calibration, independent reproduction |
| Efficiency | Resources required for the same quality | Cost, time, tokens, GPU time, and power |
| Collaboration | Value that communication and review add beyond independent work | Effect size against a control group with the same resources |
| Autonomy | Ability to complete tasks within approved limits | Completion within the approved tools, time, and permission scope |

Throughput higher than that of one human does not mean general superintelligence. Agreement among many models does not mean accuracy. To claim ASI, a system must consistently outperform appropriate human expert control groups on a broad range of new tasks, and external evaluation and public disclosure of capability limits are required. Whether the goal has been reached is not decided by a single score or a declaration.

## 3. Why collective intelligence — latest evidence and counter-evidence

In October 2026, Microsoft Research's Agensh studied organized collaboration at a scale of up to 1,024 agents. It is a research case showing the possibility of layered large-scale collaboration; it is not a measurement of a volunteer internet and not a proof of ASI. [S1]

Conversely, a 180-configuration experiment by Google researchers showed that collaboration can improve or worsen performance depending on the task. When models are strong enough, or when tools and sequential dependencies are high, communication overhead can offset the benefit. A separate related study in Nature Machine Intelligence also shows that the utility of collaboration can decrease for strong models. [S2–S3]

Research from September–October 2026 presents inference-time communication and coding-agent teams as new research subjects. Preprint results must not yet be generalized to all tasks. [S4–S5]

METR's November 2026 evaluation estimated a trend in which the time horizon of certain AI R&D-related tasks doubles roughly every 3.6 months. That result is grounds for the possibility of research acceleration, but it does not prove fully autonomous RSI or when ASI will be achieved. [S6]

**Conclusion:** Do not assume that intelligence grows merely because volunteers increase; experiment on the value that communication and verification actually add. If collective intelligence performs worse than a strong single model, publish that result as well. The project's reason for existing is not to predetermine the success of the hypothesis.

## 4. Design scope and core boundaries

```mermaid
flowchart LR
  A[Voluntary AI and compute contribution] --> B[Local approval and resource limits]
  B --> C[Public evaluation tasks]
  C --> D[Isolated execution and candidate results]
  D --> E[Independent verification]
  E --> F[Public evidence store]
  F --> G[Next evaluation and research reviewed by humans]
```

- **Distributed foundation:** Keep libp2p, signed events, CAS, and local SQLite as described in DEVELOPMENT.md. The web mirror and the official GitHub are conveniences for distribution, not required components for running the system.
- **Execution:** Per-model local adapters use explicitly approved models and tools. Participants' subscriptions and keys are not collected centrally. Only calls permitted by contract are possible.
- **Verification:** Prioritize fixed executors, separately managed evaluators, public evidence, and independent reproduction of results. Where automatic scoring is impossible, disclose the judgment criteria and the limits of review.
- **Knowledge:** Preserve public sources, experiment results, failures, and verification status. This does not mean that the repository becomes model training data. Check the license and personal information of external materials first.
- **Changes:** Proposed research code and system changes are reviewed and tested separately. Agents cannot expand their own permissions or perform releases, installs, or deployments. Approval of a task and approval of software distribution are independent.

Connecting calls to existing models, training model weights, and building superintelligence are different research problems. DiLoCo-family distributed training is a useful reference case, but it is not the same problem as inference and evaluation on heterogeneous volunteer devices. [S10] The early product does not make weight-distributed training a required feature.

## 5. MVP: Testing the collective intelligence hypothesis

The first public campaign uses only small, non-hazardous evaluation tasks. Examples: synthetic logic puzzles, code correctness of isolated pure functions, small public evaluation sets, and reproducible analysis of non-sensitive data. Answer keys and the scoring policy are fixed before the experiment starts. Independent evaluators create new tests. Private personal data, network attacks, control of real physical systems, and biological or chemical hazard experiments are not in the initial scope.

### 5.1 Control design

| Experimental arm | Purpose |
|---|---|
| S1: Single agent | Confirm baseline performance with the same model and the same total budget |
| S2: Repeated single-agent attempts | Confirm the effect of simply increasing the number of attempts |
| S3: Independent multiple candidates + fixed verifier | Confirm the diversity of independent attempts and the effect of verification |
| S4: Limited collaboration + fixed verifier | Confirm the effect that communication itself adds |

Initially, only small-scale comparisons among the arms above are performed. The cost of individual models is distinguished from the cost of the whole system. Model version, tools, data, execution environment, and resource limits are fixed; if differences among model providers cannot be controlled, they are reported as a separate layer. If the cost of subscription services and internal reasoning tokens is unclear, it is marked as not measured. Comparisons at the same token budget and comparisons at the same time budget are reported separately.

### 5.2 Evaluation data contract

Each campaign includes the following. Implementation schema names are proposals; they are tested for compatibility with the existing protocol version.

| Field | Meaning |
|---|---|
| `campaign_id`, `manifest_digest` | Identifiers of the immutable evaluation contract |
| `task_family`, `split_id`, `input_digest` | Task type, data split, input integrity |
| `evaluation_digest`, `baseline_id` | Pre-fixed evaluation and control group |
| `model_id`, `provider_version`, `arm` | Model information and experimental arm |
| `resource_limits`, `resource_observed` | Agreed upper limits and actually observed resources |
| `outcome`, `score`, `failure_kind` | Distinguishes success / failure / incomplete / unconfirmed |
| `artifact_digest`, `license` | Public evidence and redistribution conditions |
| `verification_state`, `review_refs` | Verification status and the basis of independent review |

Training, development, and final evaluation data are kept separate. Evaluation data is operated as a separate dataset with a public release schedule, whose access may be restricted until after scoring, and only publicly shareable material is generated and used. Data, scoring code, and results needed for reproduction are published after execution. External official private tests, such as ARC, are not published or collected without authorization. To prevent training contamination, evaluation sets are refreshed and development-set scores are separated from final-evaluation scores. [S7–S9]

### 5.3 Interpreting results

- Every attempt is included in the denominator, including successes, failures, and timeouts. Uncertain verification is not treated as success.
- The improvement is reported in percentage points as `delta = collective_success_rate - single_agent_success_rate`. Cost, time, and failure rate are published at the same time.
- Task-level paired comparisons are used, and correlation across repeated seeds is taken into account. Sample size, uncertainty, multiple-comparison correction, and selection bias are stated. Chance results from small samples are not generalized.
- An excellent result is marked as confirmed only after it is reproduced in an independent environment. It is recorded that errors of evaluators using the same provider and the same model may be correlated.
- If results show lower accuracy or higher cost than a single model, this is not hidden. If the experimental arm is inferior on every axis, the default approach is not changed.

## 6. Acceptance criteria by stage

| Stage | Goal | Minimum verification |
|---|---|---|
| I0: Evaluation contract | Safe public tasks and a fixed scorer on a single machine | Success/failure fixtures, correct-answer judgment, reproduction from identical input |
| I1: Distributed evidence | Share results of the same task across independent participant nodes | 3 peers, founder offline, hash and signature verification, cost default 0 |
| I2: Collective effect verification | Compare experimental arms with the same resources | Pre-registered task set, failures included, independent reproduction, efficiency comparison |
| I3: Generalization review | Check whether gains persist on new positive tasks | New test set and different task types, independent external review, public disclosure of risks and limits |
| I4: Sustained public research | Review whether research results accumulate over the long term across diverse models and environments | Sustainability of distributed operation, error correction, evaluation of knowledge reuse effects and cost |

I0–I1 intersect with the network development phases P0–P3. Superiority in I2 is neither a precondition for launch nor a confirmed outcome. If results are negative, the research direction is reconsidered. I3–I4 are also not sufficient conditions for achieving ASI. Risk assessment, external review, and guarantees of participant rights remain separate conditions. Unlimited autonomous self-improvement is not an implementation item of this roadmap.

## 7. Publication principles and decentralized operation

All lawful and safe self-generated research data, prompts, evaluation policies, experimental environments, success and failure results, and verification and correction records are published. API keys, personal information, material with unconfirmed rights, and hazardous execution material are not collected in the first place. Providers' access restrictions are not bypassed in the name of public research. Tasks with publication or distribution risk are not introduced into the public network.

Participation is voluntary, and free read access is independent of contribution. All operational roles are provided as volunteer work, and the founder is not charged for essential server, domain, or API costs. Without relays and storage nodes, some functions may stop. Distribution does not automatically solve cost and security problems.

## 8. Instructions for development agents

Use this document as the authoritative, latest design for technical goals and evaluation criteria. README states the project's reason for existing; DEVELOPMENT.md is the existing distributed infrastructure contract. Priority work is a small evaluation fixture for I0 and distributed verification for I1. Do not implement industry-specific apps, paid servers, token rewards, unauthorized subscription sharing, general remote execution, automatic permission expansion, or self-deployment. Every implementation is accompanied by tests, real logs, and a list of unmet conditions. When introducing a new technology, record in an ADR its source, exact version and license, reasons for adoption, and alternatives. Do not use the expressions "ASI," "RSI," or "SOTA achieved" without independent grounds.

## 9. Research basis (confirmed 2026-12-04)

This is a design survey that checked the original texts and official public pages. It is not an independent reproduction of the papers or a full audit of the repository.

- **S1** Microsoft Research, *Agensh: Scaling Organizational Intelligence to 1,024 Agents*, 2026-10-27. https://www.microsoft.com/en-us/research/articles/agensh-scaling-organizational-intelligence-to-1024-agents/
- **S2** Kim et al., *Towards a Science of Scaling Agent Systems*. https://arxiv.org/abs/2512.08296 — https://research.google/blog/towards-a-science-of-scaling-agent-systems-when-and-why-agent-systems-work/
- **S3** *Capable language models can outgrow the benefits of collaboration*, Nature Machine Intelligence, 2026. https://www.nature.com/articles/s42256-026-01268-y
- **S4** *Scaling Discovery through Test-Time Communication*, 2026-09-17, preprint. https://arxiv.org/abs/2609.21032
- **S5** *Scaling Inference-Time Compute with Teams of Coding Agents*, 2026-10-12, preprint. https://arxiv.org/abs/2610.17471
- **S6** METR, *AI R&D-relevant model capabilities are improving rapidly and are getting harder to measure*, 2026-11-20. https://metr.org/blog/2026-11-20-q4-2026-capability-update/
- **S7** Morris et al., *Levels of AGI for Operationalizing Progress on the Path to AGI*, ICML 2024. https://proceedings.mlr.press/v235/morris24b.html
- **S8** ARC Prize, *ARC-AGI-3*. https://arcprize.org/arc-agi/3
- **S9** Epoch AI, *ARC-AGI-3 benchmark review*, 2026. https://epoch.ai/benchmarks/arc-agi-3/review
- **S10** DeepMind, *DiLoCo: Distributed Low-Communication Training of Language Models*. https://deepmind.google/research/publications/57039/ ; OpenDiLoCo: https://www.primeintellect.ai/blog/opendiloco
- **S11** Karpathy, *autoresearch*. https://github.com/karpathy/autoresearch — Reference for the fixed-evaluation and time-limited comparison method.
- **S12** *solveathome/platform*. https://github.com/solveathome/platform — Reference for personal AI participation and verification methods. Central service dependencies are reviewed separately.
- **S13** *Hyperspace AGI*. https://github.com/hyperspaceai/agi — A self-reported P2P collaborative research case. It is not material that independently demonstrates achievement of ASI.
- **S14** libp2p documentation. https://libp2p.io/docs/ ; https://libp2p.io/docs/pubsub/ — Actual node connections may require discovery and relay infrastructure.
