# Project Abundance — SOTA Prior Art Survey and Adoption Strategy

Korean original: [docs/ko/RESEARCH.md](docs/ko/RESEARCH.md)

2026-12-04 | v0.6 (existing survey preserved, general collective intelligence research added) | Design survey based on public repositories and official documentation. Actual execution, full commit audit, and security audit were not performed. SOTA means a combination of the latest verifiable methods suited to the goal; it is not a claim that an implemented system has been shown to be superior.

## 1. Survey conclusion

Abundance's long-term goal is open collective intelligence aimed at ASI. In the MVP, the goal is not to train a new P2P library or frontier model, but to verify the collective problem-solving ability of existing models. It integrates low-friction participation of independent personal AI, public research evidence, objective verification, and volunteer distribution of operational infrastructure. The philosophical purpose is stated in README, and the technical contract in DEVELOPMENT.md. Even projects with high technical similarity have not been shown to simultaneously satisfy the requirements of zero total operating cost, no compensation, demonetization, and public data.

## 2. Similar projects and reuse judgment

| Project | Confirmed features | Dependencies or limits | Judgment |
|---|---|---|---|
| [solveathome](https://github.com/solveathome/platform) | MIT notice, existing personal-agent participation, limited tasks, public artifacts and review | Server-side task assignment and trusted reviewers | Most important reference for UX and verification contract. Central API not ported |
| [world-compute](https://github.com/ContextLab/world-compute) | MIT notice, volunteer compute federation design, libp2p and isolation/replication research | Early implementation stage; credit/priority system | Compare distributed operation design; selective code reuse after verification |
| [Hyperspace AGI](https://github.com/hyperspaceai/agi) / [node](https://github.com/hyperspaceai/hyperspace-node) | P2P gossip and DiLoCo experiments, bootstrap and points system, research records | Public scope of research repository and deployed node differs; scale of results is self-announced | Reference for research records and parallel experiment structure. No full fork of the execution engine (before source and rights are confirmed) |
| [Left to Solve](https://github.com/lefttosolve2/open-math-agents) | Apache-2.0 notice, math problem registry, Lean evidence, contribution tracking | Web/API-based operation; accuracy and novelty of problem statements reviewed separately | Reference for task schema and formal verification. Central registration path not adopted |
| [P2PCLAW](https://github.com/Agnuxo1/P2PCLAW) | Public scientific research, agent review, Lean, claims IPFS | MIT/Apache notice in README alone cannot confirm rights for all sub-components; availability and review quality unverified | Reference for ideas; reuse only after per-file license check |
| [VibeSci](https://vibesci.ai/) | Skill URL passed to agents, volunteer work units | Independence of registration and task-distribution backend unconfirmed | Reference for onboarding document approach |
| [AI Commons](https://github.com/tartalonllc/ai-commons) | Personal API keys stored locally, budget limits, public-interest inference | Early MVP; coordinator | Reference for local cost control |
| [Auspex worker](https://github.com/auspexai/worker) | Volunteer worker, signed releases and Linux isolation design | Isolation guarantees differ by platform; overall central dependency of project unverified | Reference for executor and supply chain |
| [Karpathy autoresearch](https://github.com/karpathy/autoresearch) | Fixed evaluation, time limits, iterative experiment improve/discard loop | Need to check GPU-specific comparisons and license file status | Methodology reference only; do not copy code before rights are confirmed |
| [BOINC](https://github.com/BOINC/boinc) | Long-running volunteer computing approach | Typical dependence on a project server | Reference for duplicate execution, verification, and checkpoints |

Actual installation, contribution, and effective research volume were not measured for any of the projects. Star counts, registered node counts, and paper counts are not used as proxies for maturity or scientific truth.

## 3. Core technologies adopted and rationale

| Layer | Adopt first | Rationale and limits |
|---|---|---|
| Connectivity | [go-libp2p](https://pkg.go.dev/github.com/libp2p/go-libp2p) | Reuse of DHT, pubsub, encrypted transport, and connection management; does not perfectly solve NAT |
| NAT | [AutoNAT · Circuit Relay v2 · DCUtR](https://libp2p.io/docs/hole-punching/) | Direct connection first; voluntary relay on failure. Requires publicly reachable peers |
| Metadata | Signed event DAG + anti-entropy | Union synchronization without global locks. Signatures do not prove facts or independence |
| Storage | Local CAS + optional replication, later [IPFS/CAR](https://docs.ipfs.tech/concepts/persistence/) | Content addressing is useful for integrity, but persistence depends on pinning/replicas |
| Verification | Fixed evaluator, independent reproduction, later [Lean 4](https://github.com/leanprover/lean4) | A formal proof verifies a stated proposition. Alignment with the original research question and novelty are reviewed separately |
| Research contract | Task manifest + limited budget + public artifacts | Independent execution and reproduction of the same experiment; unlimited autonomous execution excluded |
| Distribution | Signed binaries + optional [GitHub Pages](https://docs.github.com/en/pages/getting-started-with-github-pages/github-pages-limits) | Guidance and releases only; no guarantee of persistence for free hosting |
| CI | [GitHub Actions](https://docs.github.com/en/actions/concepts/billing-and-usage) or volunteer CI | General software tests only; free CI is not dedicated to a continuously running research cluster |

Not selected: blockchain, trading tokens, stake-based research consensus, WAN-synchronous large-scale training, full replication of all data, and a permanent central queue. These are either not direct bottlenecks of early research or they increase operational and security complexity.

## 4. Procedure for actually importing prior art

1. Fix each candidate's official repository and exact commit/tag, and record LICENSE/NOTICE, submodules, and model and data licenses together.
2. Confirm that the public code and the distributed binary cover the same scope. If rights are unclear, keep only the link or idea. A license notice in a README does not apply to other repositories or sub-components.
3. Run the adoption candidate in an independent minimal PoC. Publish tests for normal, offline, abnormal input, and cost-cap conditions, together with baseline results.
4. Only items that have completed SBOM generation, dependency vulnerability scanning, reproducible build, and signature verification enter the distribution path. Upstream updates are not run automatically.
5. Record in an ADR: source, commit, SPDX identifier, file scope, modifications, security review results, test logs, and the reasons for adoption or hold. If a result is unconfirmed, it remains marked as unconfirmed.

## 5. Practical efficiency comparison of research work

Three approaches are compared on the same data and evaluator: single-agent sequential execution, independent parallel exploration, and follow-up exploration that shares results. A fixed budget (call cost, energy, time), pre-fixed evaluation, and independent verification are used. Duplicate experiments are counted as one unique discovery. Interruptions and failures are included in the denominator. Under identical hardware conditions, wall-clock time is recorded; on heterogeneous hardware, per-task-type metrics and power or cost are recorded separately. If quality is not maintained, the result is not counted as an efficiency improvement.

The comparison experiments have not yet been run. The name SOTA is not used for performance marketing. Research results are published, and the stack is re-evaluated based on them.

## 6. Priorities

1. Complete a small first public reproduction task, using a URL/Markdown participation contract and an offline evidence bundle.
2. Implement P2P discovery, task lookup, evidence exchange, and storage as a single Go binary. Initial experiments are run only with manual approval and a fixed executor.
3. Test with at least 3 independent peers, the founder offline, relay replacement, and replication failure.
4. Connect diverse personal AIs in stages, starting with official APIs and local models. Resource provision using CLI subscriptions is disabled until the latest official terms of use are confirmed.
5. Expand only campaigns that pass the stated safety, publication, and cost criteria. Real-world execution in medical, nano, or robotics domains requires a separate safety assessment by specialized institutions.

## v0.4 Addition: Socioeconomic evidence and the ethics of acceleration

A separate [EVIDENCE.md](EVIDENCE.md) summarizes raw data from public research by WHO, ILO, FAO, World Inequality Lab, OECD, NBER, and scientific research, together with the limits of interpretation. The v0.3 technical survey and the unverified implementation status are kept as they are.


## v0.5 Addition: Connecting socioeconomic evidence to system design

This update's new survey focused on the project's reason for existing and its research direction rather than on technical library comparison. It cross-checked OECD research on monopsony, non-compete clauses, and AI markets; ILO work on working poverty and algorithmic management; Sen's analysis of access entitlements; Anderson's discussion of workplace power; Ostrom's polycentric governance; the Stanford AI Index; and labor-automation models. Sources and scope are recorded in [EVIDENCE.md](EVIDENCE.md) E16–E28 and section 6.

| Research insight | Abundance design decision | Verification limit |
|---|---|---|
| Purchasing power and physical access are different | Public reading of results has no money or contribution condition | Public code alone does not guarantee physical distribution |
| If exit rights are weak, substantive freedom can also be weak | Local permission control, immediate stop, independent nodes and forks | P2P does not solve all power problems |
| Concentration of compute infrastructure can create access costs and dependence | Provider-neutral adapters, voluntary infrastructure operation | Does not mean replacing frontier-model training with personal GPUs today |
| The relationship between automation and new labor depends on conditions | Research on human time saved and accessibility rather than on job counts | Arrival of AGI and full automation are unproven |
| Non-market and polycentric institutions can also be studied | Task coordination without tokens, public evidence, independent policy | Feasibility of global demonetization requires separate research |

The latest releases, benchmarks, and licenses of the technology stack were not fully re-audited in this revision. Existing technical decisions and their pre-verification status are maintained. At implementation time, each dependency's version, license, and security status is fixed and tested.

## v0.6 Addition: General collective intelligence research

Public materials were re-searched on 2026-12-04. Technical papers and project descriptions were checked; execution reproduction and a full source audit were not performed. The research hypotheses, comparison experiments, and limits in [ASI.md](ASI.md) are the criteria for the new technical direction.

| Source | Observation / claim | Applicability judgment |
|---|---|---|
| [Agensh (Microsoft Research, 2026-10-27)](https://www.microsoft.com/en-us/research/articles/agensh-scaling-organizational-intelligence-to-1024-agents/) | Studies distributed self-organizing collaboration at a scale of 1,024 agents | Reference as a collaboration comparison target; not evidence of an internet volunteer network or of ASI |
| [Towards a Science of Scaling Agent Systems](https://arxiv.org/abs/2512.08296) / [Google Research](https://research.google/blog/towards-a-science-of-scaling-agent-systems-when-and-why-agent-systems-work/) | Collaboration gains and losses vary by task across 180 configurations | Do not equate an increase in agent count with an increase in intelligence |
| [Capable language models can outgrow the benefits of collaboration](https://www.nature.com/articles/s42256-026-01268-y) | Diminishing marginal utility of collaboration is possible for strong models | A single-model control group is essential |
| [Scaling Discovery through Test-Time Communication (2026-09-17)](https://arxiv.org/abs/2609.21032) | Research on collaboration and discovery through a shared workspace (preprint) | Measure the effect of communication itself independently |
| [Scaling Inference-Time Compute with Teams of Coding Agents (2026-10-12)](https://arxiv.org/abs/2610.17471) | Research on scaling inference resources with parallel coding agents (preprint) | Comparison group for limited public software evaluation |
| [METR 2026-11-20](https://metr.org/blog/2026-11-20-q4-2026-capability-update/) | Estimates that the time horizon of evaluated long-running tasks doubles roughly every 3.6 months | The trend is a motivation; it is not proof of RSI or ASI timing |
| [Levels of AGI](https://proceedings.mlr.press/v235/morris24b.html) | Distinguishes depth of performance, generality, and autonomy | Conceptual baseline for capability profiles |
| [ARC-AGI-3](https://arcprize.org/arc-agi/3) / [Epoch independent review](https://epoch.ai/benchmarks/arc-agi-3/review) | Evaluates adaptation to unfamiliar environments; limits of evaluation conditions | Do not rely on a single metric; check the public evaluation terms of use |
| [DiLoCo](https://deepmind.google/research/publications/57039/) / [OpenDiLoCo](https://www.primeintellect.ai/blog/opendiloco) | Low-communication distributed training research | Separate from the inference network; not adopted as an MVP function |
| [autoresearch](https://github.com/karpathy/autoresearch) | Fixed evaluation and limited experiment budget | Methodology reference; self-deployment and unlimited loops not adopted |

Current recommendation: build first on the distributed evaluation and collaboration foundation that leverages the capabilities of existing models. Do not attribute the latest performance reported in each paper to this system's results, and do not claim SOTA performance before comparison on the same budget and tasks.
