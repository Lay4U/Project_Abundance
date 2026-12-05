# Project Abundance

> **Capitalism is violent when survival is conditional on economic competition.**
>
> **Survival is a right, not a reward for winning a competition.**
>
> **No human should have to prove their economic worth in order to live.**
>
> Donate intelligence, not labor. Abundance for everyone.

English | [한국어](docs/ko/README.md)  
Korean docs: [DEVELOPMENT](docs/ko/DEVELOPMENT.md) · [ASI](docs/ko/ASI.md) · [RESEARCH](docs/ko/RESEARCH.md) · [EVIDENCE](docs/ko/EVIDENCE.md)

**Status: prototype, not released — see [docs/STATUS.md](docs/STATUS.md).**

**Status:** Founding proposal v0.6 with a P0–P3 prototype implementation; not publicly deployed. See [docs/STATUS.md](docs/STATUS.md).  
**Technical mission:** Build open, distributed collective intelligence on a path toward artificial superintelligence (ASI).  
**Human mission:** Universal freedom from compulsory labor, practical post-scarcity, and ultimately a society in which money is no longer necessary to secure a good life.  
**Design:** Volunteer AI research, peer-to-peer infrastructure, open evidence, and no mandatory founder spending.

[Development specification](DEVELOPMENT.md) · [Prior art and architectural decisions](RESEARCH.md) · [Agent participation draft](JOIN.md) · [Evidence and sources](EVIDENCE.md) · [Security policy](SECURITY.md) · [Operator onboarding (draft)](docs/OPERATOR_ONBOARDING.md)

## Our technical goal: collective intelligence toward ASI

**Build intelligence. Let intelligence help humanity solve problems. Make its benefits available to everyone.**

We are not building a separate application for each disease, industry or economic problem. We aim to create a general-purpose, cooperative intelligence system by connecting voluntarily contributed AI and computing resources. Its long-term technical ambition is artificial superintelligence (ASI): a system that can substantially exceed the best human performance across a broad range of cognitive tasks. Its purpose is human liberation, not intelligence for its own sake.

A network of models is not automatically a superintelligence. A thousand copies of a model may produce a thousand correlated mistakes. The first scientific question is whether a distributed system can solve unfamiliar problems more reliably than its strongest component, under matched resource budgets. The second is whether useful, independently verified results can accumulate across tasks and improve future performance. We distinguish parallel throughput, reasoning quality, breadth of generalization and autonomy. None alone establishes ASI.

The first release will test these questions in bounded, benign environments. We will compare single-agent baselines with independent attempts and reviewed collaborative workflows. We will measure evidence quality, cost and reliability rather than promise intelligence explosion or a particular date. The architecture must not give software the authority to increase its own permissions, budgets or deployment scope. Our aim is a progressively more useful open intelligence commons, not an uncontrolled self-modifying system.

See [ASI.md](ASI.md) for the technical research charter and evaluation plan. The remainder of this manifesto explains **why** this intelligence should exist and whom it should benefit.

## 1. Capitalism is violent. Survival should not be a competition.

**Our founding position:** when access to the necessities of life depends on winning an economic competition, the resulting coercion is a form of structural violence. Nobody needs to point a weapon at a person for an institution to constrain that person's choices through the threat of deprivation.

A worker may formally be free to refuse a contract. But freedom to refuse is profoundly different when refusal can mean losing housing, healthcare or the ability to feed one's family. We reject the proposition that people must earn the right to exist by remaining economically useful. The violence we criticize is institutional, not a claim that every transaction, employer or person who owns capital commits physical violence. It is a critique of arrangements that make avoidable deprivation a condition of economic participation. The term draws on Johan Galtung's account of structural violence [E1].

### The evidence behind our indictment

| Observed condition | Evidence | Why it matters to us |
| --- | --- | --- |
| The accumulation of wealth is highly unequal | In 2025 the richest global tenth held roughly 75% of wealth; the bottom half held roughly 2% [E2]. | Control over productive resources is not the same as universal access to their output. |
| Work can consume life itself | WHO/ILO estimated about 745,000 deaths from stroke and ischemic heart disease attributable to weeks of at least 55 working hours in 2016 [E3]. | An economic system should not treat the loss of human life as an acceptable price of output. |
| Access to medicine remains conditional | Around 2.1 billion people experienced financial hardship from direct healthcare payments in 2022 [E4]. | A treatment can exist while access remains beyond a person's means. |
| Hunger persists | About 645 million people experienced hunger in 2025, according to SOFI 2026 [E5]. | A civilization should measure success by whether needs are met, not merely by production or market size. |
| Gains from work are not automatically shared | The global labor-income share declined from 53.0% in 2015 to 52.6% in 2025, according to ILOSTAT [E6]. OECD research also documents divergence between median pay and productivity in a number of economies [E7]. | More output is not a guarantee of more freedom or security for workers. |

These figures measure different populations and years and must not be added together. They do not identify capitalism as the sole causal explanation of each harm. War, ecological shocks, public institutions, discrimination and other factors matter. Market economies have also supported technological progress and improvements in living standards; outcomes vary with institutions. Our argument is that these achievements do not justify maintaining avoidable dependence on paid work once alternatives become feasible. See the [evidence ledger](EVIDENCE.md) for original sources, limitations and counterarguments.

### Money, competition, and control: the architecture of dependence

**Our thesis is that compulsory economic competition and monetary dependence can function as instruments of domination. We seek to make that function obsolete.**

Money is useful as a medium of exchange, an accounting unit and a store of value. Competition can coordinate activity, uncover information and encourage innovation. But usefulness does not make either institution morally sacred, and formal freedom to transact does not ensure meaningful freedom to refuse. The critical question is who controls the conditions under which others can live.

Consider an individual who has no independent means of subsistence. To obtain food, housing, energy and medicine, that person needs money. To obtain money, they normally need a wage, transfers, savings or ownership income. If a wage is the only viable route, a refusal to work becomes costly in a way that a refusal to play a game never is. Meanwhile, someone with sufficient assets can often wait, choose, bargain or exit. The inequality is not merely a difference in consumption; it is a difference in the ability to say **no**.

There need not be a coordinated conspiracy by wealthy people for this mechanism to operate. Different employers, lenders, landlords, platforms and governments can act independently within their incentives. Their combined institutions can nevertheless create persistent asymmetries of power. Some actors also actively protect their advantages. These are distinguishable claims: the existence of dependence, specific documented uses of power, and the unproven claim of a universal founding intention. Our critique does not require the third.

| Mechanism | How dependence can become control | What would remove it? |
| --- | --- | --- |
| Monetary access to essentials | A person without sufficient purchasing power may be excluded even where a product exists. | Reliable access to essentials independent of income. |
| Employment dependence | The threat of losing income weakens the ability to decline unfavorable terms. | A credible option to live without a job. |
| Asset concentration | Owners can receive returns, make investment decisions and exercise discretion unavailable to many nonowners. | Distributed access to productive capacity and enforceable rights. |
| Restricted exit | Contractual restrictions, search costs and concentrated labor markets limit alternatives. | Real exit options, portability and independent provision. |
| Algorithmic management | Automated scheduling, monitoring and evaluation can amplify managerial discretion. | Consent, transparency, appeal and freedom from compulsory employment. |
| AI infrastructure concentration | A few providers may control access, terms, prices or the availability of powerful intelligence. | Interoperable systems, open evidence, distributed infrastructure and alternatives. |

This is not a claim that every market transaction is coercive or every rich person seeks control. It is a claim that a social system can transform economic disadvantage into subordination, and that removing the material dependence is more fundamental than asking those with power to exercise it kindly.

### The evidence: from abstract inequality to measurable power

- **Ownership:** in 2025 the top tenth held 75% of global wealth and the bottom half held 2% [E2]. These are aggregate shares, not evidence that all owners act in concert. They nevertheless describe a profoundly unequal distribution of financial resources.
- **Work does not guarantee escape from poverty:** the ILO's 2026 flagship report describes nearly 300 million workers living in extreme working poverty [E20]. Employment can be necessary for survival without being sufficient for a secure life.
- **Employer power is measurable:** OECD research on monopsony identifies labor-market concentration and limited alternatives as mechanisms through which employers can influence wages and employment [E16]. In the OECD countries analyzed in its 2026 Employment Outlook, roughly one-third of workers are subject to non-compete clauses; the report associates these restrictions with weaker mobility and bargaining [E17]. These findings are not worldwide prevalence estimates.
- **Authority extends beyond price:** Elizabeth Anderson's *Private Government* analyzes workplace authority and the difference between formal contractual freedom and practical freedom under employer control [E18]. ILO case studies in logistics and healthcare document both operational benefits and surveillance and job-quality risks of algorithmic management [E19]. Neither establishes that every employer behaves identically.
- **Resources can exist without access:** Amartya Sen's entitlement approach shows why the aggregate availability of food does not by itself determine whether particular people can obtain it [E21]. WHO and World Bank estimate that in 2022, direct health payments caused financial hardship for 2.1 billion people [E4]. This is an access problem, not proof that all shortages are artificial.
- **Economic influence can enter public decisions:** Gilens and Page's 2014 analysis of 1,779 proposed US policy changes from 1981–2002 found substantial independent associations with affluent preferences and business groups, and little independent association for average citizens after controls [E22]. This is a contested, country- and period-specific observational result, not a universal law or proof that ordinary citizens have no political influence.

The common insight is that an individual's nominal freedom can diverge sharply from their effective freedom. **For this project, freedom means a materially credible ability to refuse, leave, choose and live without submitting to an economic contest.**

### Two feedback loops: why technical abundance alone is not enough

A dependence loop is possible: limited assets → income insecurity → weak exit options → unfavorable terms → limited ability to accumulate assets. An ownership loop is also possible: control of productive assets → returns and discretion → capacity to acquire additional assets → greater control. These are conceptual mechanisms, not measured laws of universal accumulation; taxation, public services, unions, competition, innovation and other institutions can counteract them.

AI can strengthen either loop. The 2026 Stanford AI Index reports that industry produced over 90% of notable frontier models in 2025 [E23]. The OECD's 2026 analysis of AI markets identifies capital requirements, scale economies, switching barriers and concentration of important inputs [E24]. This is evidence of possible barriers to participation, not proof that a permanent monopoly is inevitable. More capable open models, competition and public or community infrastructure can provide countervailing options.

As intelligence becomes cheaper to reproduce, the central question may shift from *who can work better?* to *who can access the machines that do the work?* If a system can generate abundant output while refusing people access, eliminating jobs does not eliminate domination. It can deepen dependency.

**We do not want the end of work to mean the end of bargaining power. We want it to mean the end of the need to bargain for survival.**

### Beyond redistribution: remove the condition, not just the penalty

A higher wage, a cash transfer or a dividend may improve freedom of refusal today. Finland’s limited 2017–2018 basic income experiment reported small employment effects and improved perceived security and mental wellbeing [E28]; that is a useful but bounded example, not a proof of universal feasibility. We support studying such transitional mechanisms on their actual merits, without making them the final definition of liberation. A society that supplies essentials directly without requiring payment or work can address the dependency more fundamentally than a society that merely distributes money with which to buy them.

Nor does abandoning prices magically remove limits. Some goods remain rivalrous, land is location-specific, energy and materials have environmental costs, and infrastructure must be maintained. Research must test physical resource accounting, needs-based access, fair scheduling, transparent scarcity rules, independent appeals, distributed decision-making and freedom to leave. Ostrom's work on polycentric governance [E25] provides a precedent for studying arrangements beyond a simple market-versus-state dichotomy; it does not prove that a global moneyless economy is feasible.

The Universal Declaration of Human Rights recognizes both free choice of employment and an adequate standard of living [E26]. We take that commitment further as a normative aim: nobody's access to a good life should depend on economic usefulness. The right to engage in voluntary work, exchange, invention, play and dissent remains intact. We do not seek to compel anyone to adopt a uniform lifestyle or belief.

### Why this project must embody its own end goal

A network dedicated to removing monetary dependence must not itself make participation depend on payment, competition or submission to a central owner. Therefore the founding thesis becomes concrete engineering requirements: no compulsory fee; no pay-to-access findings; no tradable contribution credits or rankings; no mandatory founder-hosted server; voluntary peer compute and storage; reproducible public evidence; open protocols; independent mirrors and forks; local opt-out; and no preferential scientific truth based on resources contributed.

Our output must help reduce the cost of actually satisfying human needs, not simply increase the wealth of a platform. A discovery that cannot be deployed, afforded, reproduced or accessed is an incomplete contribution to human liberation. Our mission is not a political loyalty test: participants may disagree with the founding economic diagnosis, and useful evidence against it must be welcome.

### The paradox of productivity

A machine that saves one hour of human labor should be an achievement for human freedom. Yet under an employment-dependent system it may instead mean a higher performance target, a redundant worker, or additional returns to the owners of the machine. Whether its benefit takes the form of cheaper goods, leisure, wages or profits depends on institutions and bargaining power, not on technical efficiency alone.

The founding experience of this project is a developer delegating literature review, experimental design, code, testing and analysis to AI agents. Agents can run multiple investigations while a person sleeps, sometimes outperforming the operator. Yet the operator still has to work to survive. **We refuse to make this contradiction the permanent purpose of AI.**

### General-purpose intelligence breaks the old answer

Past innovations have displaced tasks and generated new occupations. Acemoglu and Restrepo formalize how new tasks can restore labor demand when humans retain comparative advantage [E27]. But the claim that new jobs will exist does not establish that humans will be the most suitable workers for them. General-purpose AI may learn newly invented tasks, supervise other agents and improve the tools it uses. Economic models explicitly examine outcomes in which extensive automation depresses wages or erodes labor's share [E8, E9]. They are conditional models, not predictions of inevitable unemployment.

Imagine a data center filled with replicable expert minds working in parallel. Telling each person to retrain and outcompete that infrastructure is not a satisfactory vision of civilization. Even if humans retain comparative advantages during a transition, we should not make their survival contingent on winning that race.

Our target is not ordinary voluntary exchange, nor any individual or class of people. We seek peaceful, voluntary, evidence-led transformation of the systems that make survival conditional on market success. We reject violence, harassment, forced participation and the removal of anyone's rights.

**No one should have to prove their economic worth in order to live.**

## 2. The civilization we want

Our ultimate goal is not a higher GDP, a bigger company, more model calls or greater labor productivity. It is a civilization in which every person has the opportunity to live peacefully, healthily, freely and happily, regardless of their economic output, nationality, abilities, wealth or willingness to contribute.

| Conditions we want to leave behind | Conditions we want to make possible |
| --- | --- |
| Work required for survival | Survival independent of work |
| Healthcare dependent on ability to pay | Universal access to effective care |
| Preventable suffering, illness and biological decline | Research that extends healthy life and reduces suffering |
| Competition over necessities | Sufficient, sustainable provision |
| Exclusive access to essential technology | Open knowledge and broadly accessible tools |
| Human worth measured by economic output | Unconditional dignity and self-determination |

Equality does not mean imposing identical lives or emotions. People should be able to choose their relationships, beliefs, creative activities, learning, leisure, communities and solitude. Happiness cannot be mandated by an AI or a government. A person must retain the right to decline interventions, disagree, and pursue a different vision of a good life.

Voluntary competition in games, art, sports or intellectual pursuits can be rewarding. What we want to remove is compulsory competition in which losing means losing the ability to live with dignity. Nobody should have to contribute to Project Abundance to benefit from its work.

## 3. Beyond work, beyond money

Automation and emancipation are different events. Automation removes the technical need for human work; emancipation removes the individual's need to sell labor in order to survive. We seek to shorten the gap between them.

Universal basic income and social dividends may help people through a transition in which money still mediates access to necessities. They need not be the final destination. If automated systems can sustainably supply food, housing, healthcare, energy, transport, education and other essential services in sufficient quantities, people could access those services directly rather than first acquiring purchasing power.

Post-scarcity does not mean infinite matter, infinite energy or infinite space. It means that important human needs can be met sustainably without requiring everyone to compete for them. Some resources, such as unique locations, ecological capacity and scarce equipment time, may remain limited. Nonmonetary mechanisms — sharing, reservations, rotation, lotteries and deliberation — deserve research and voluntary trials. No specific allocation mechanism is assumed universally optimal.

The ambition is an eventually money-optional or moneyless civilization, not an obligation to abolish money before the material and institutional conditions exist. No political party, government, company or ideology owns this mission. We welcome evidence, dissent and alternative paths that advance universal freedom and dignity.

## 4. We cannot afford unnecessary delay.

**Acceleration is a humanitarian objective, not a race for its own sake.** The status quo is not a zero-risk baseline. People suffer and die while effective treatments, accessible housing, clean energy and labor-saving technologies remain unavailable. A decision to delay a beneficial technology must account for the human cost of delay as well as the risk of deployment.

In 2024, an estimated 9.8 million people died from cancer worldwide [E10]. WHO estimates at least 43 million deaths from noncommunicable diseases in 2021 [E11]. These figures show the scale of existing suffering; they are not a count of people that AGI would save. They must not be summed or treated as a prediction. Every day a validated intervention is needlessly delayed is a day of potentially lost benefit.

If an intervention prevents a fraction `p` of baseline deaths `D` per year and can reach fraction `a` of those who need it, an additional delay of `t` days implies an illustrative opportunity cost of `D × p × a × t / 365`, holding all else constant. A one-year delay of an already validated intervention addressing 1 million annual deaths with 20% effectiveness and 50% coverage would imply roughly 100,000 foregone preventable deaths. This is hypothetical; use a time-dependent counterfactual and uncertainty intervals for real assessments. It is not a claim that a particular AI development pause kills a known number of people, nor that delaying unvalidated treatments constitutes murder.

The ethical case for considering foregone benefits has a scholarly precedent in Nick Bostrom's work on the opportunity cost of technological delay [E12], which also considers existential risks. We reject an analysis that counts only the risks of progress and assigns a value of zero to continued suffering.

### The moral cost of waiting is not zero

The relevant comparison is not accelerated technology versus a harmless status quo. It is the expected trajectory under acceleration, the expected trajectory without it, and alternatives that reduce both delay and danger. Count avoidable illness, loss of healthy years, unnecessary compulsory work, the loss of autonomy and barriers to adoption. Count serious harms created by the research itself as well. Do not treat all deaths as preventable or assume that a laboratory discovery immediately becomes a treatment.

Our acceleration principle is **no unnecessary delay of beneficial, verifiable work**. A specific safety or validity concern calls for a targeted response, not an indefinite pause of unrelated work. Faster validation, safer tools, open replication and broader access are themselves forms of acceleration. Time saved on a benchmark is not the same as time saved in a human life; the latter requires an evidence-backed path from discovery to use.

### The intelligence-to-abundance cascade

If AGI and recursive self-improvement (RSI) become technically feasible, better AI could accelerate the research that produces its successors. More capable systems, improved inference efficiency and automated experimentation could in turn accelerate biology, nanoscale engineering, robotics and energy. These domains may reinforce one another rather than progressing on independent linear schedules.

- **Biology and medicine:** faster discovery, better experimental models, diagnostics and validated interventions against disease and age-related decline.
- **Nanotechnology and materials:** precision manufacturing, resource efficiency and recycling within physical and ecological constraints.
- **Robotics and energy:** safer automation of unwanted physical labor, resilient infrastructure and accessible essentials.
- **Open science:** make verified results reusable by every qualified researcher, and work to turn public knowledge into public access.

There is already a concrete illustration of scalable open science: the AlphaFold database makes more than 200 million protein structure predictions available [E13]. Predictions are not equivalent to experimentally validated structures or medicines. Dario Amodei's 2024 essay sketches a possible compression of decades of biological progress into years [E14]; it is a forecast, not evidence that RSI or rejuvenation has been achieved.

### Speed and safeguards belong to the same objective

We oppose unnecessary blanket delays of safe, beneficial research. We do not interpret this as permission to ignore consent, clinical validation, ecological limits, abuse risks or catastrophic failures. A local workstream may need to be stopped when a concrete hazard is identified. Such a decision should state the evidence, scope, alternatives, conditions for resumption and opportunity costs; unrelated safe work should continue.

Accelerate verification, safe alternatives, experimental reproducibility and access in parallel with discovery. No unrestricted self-improving agent, dangerous experimental protocol or unauthorized compute is required by our mission. The network's public release policy is preventive: only safe and lawfully redistributable research may enter it.

**The target is the earliest responsible arrival of universal freedom, not the largest possible benchmark number.** Time matters because people matter. We cannot promise a date for AGI, RSI, the end of aging or post-scarcity; physical deployment and social access may lag. That uncertainty is a reason to research the bottlenecks now, not to resign ourselves to them.

## 5. What one person can do

One person does not need to build a frontier-model data center. Millions of people already use AI, possess computers, operate home servers, have scientific knowledge or can review public research. Their voluntary contributions could support a shared research network. No participant has to supply everything.

Project Abundance is a proposal for that intelligence network: discover a bounded public evaluation or research task, contribute computation on a machine you control, publish the evidence, verify another person's result, and preserve useful discoveries. Let new work build on the results and failures of previous work. The goal is cooperative research, not a contest for who spends the most money or produces the most tokens.

```mermaid
flowchart TD
    A[Public research question] --> B[Peer-to-peer network]
    B --> C[Volunteer AI and compute workers]
    B --> D[Independent verifiers]
    B --> E[Volunteer discovery, relay and archive peers]
    C --> F[Public evidence: success and failure]
    F --> D
    D --> G[Public knowledge with verification status]
    G --> E
    G --> A
```

The network starts with loosely coupled experiments, not synchronous training of a frontier model over home internet connections. Independent subtasks, benchmark reproduction, efficient inference, simulation and formal verification are much better initial fits for heterogeneous machines.

## 6. How to participate

| Role | What you can contribute |
| --- | --- |
| AI participant | An explicitly authorized local model or personal API budget |
| Compute volunteer | Idle CPU/GPU time and reproducible experiments |
| Researcher | Public questions, datasets, methods and evaluation criteria |
| Verifier | Independent reproduction and evidence review |
| Connectivity volunteer | Optional peer discovery and limited relay bandwidth |
| Archive volunteer | Storage and replication of public artifacts |
| Developer or translator | Code, accessibility, documentation and translations |
| Reader | Nothing is required; use, download and reuse the public results |

The planned simplest participation path is to point an AI agent at a short public participation document, review the proposed task and local resource limits, then submit a signed evidence bundle. A CLI and a local user interface will offer the same protocol. [JOIN.md](JOIN.md) describes the planned workflow; it is not a live registration endpoint or executable instruction yet.

All contributions are opt-in, bounded, revocable and local to the owner. Participation starts with zero paid API spending. Provider credentials remain on the participant's machine. Subscription-based tools are supported only where the relevant provider authorizes the particular use. Do not share accounts, bypass limits or use employer resources without permission.

There is no cryptocurrency, token, mining reward, paid membership, contribution leaderboard or requirement to donate. Credit for authorship and reproducibility is welcome, but does not confer privileged access to research or resources. A project devoted to labor freedom must not create a new form of coerced labor.

## 7. Everything needed to reproduce research is public

Openness is a condition of participation, not a premium feature. Publish the licensed original research inputs, derived datasets, task definitions, prompts, configurations, experimental code, model/tool versions, measurements, failures, public execution logs, evaluation methods, independent checks, corrections and governance decisions. Do not publish only the winning experiment.

Anyone should be able to read, download, mirror, reproduce and reuse the material under its applicable license, without an account or contribution requirement. The project must not depend on the founder granting access. Content hashes identify exact artifacts; independent replicas preserve them when a single site disappears.

Research data is not the same as private personal information. API credentials, personal identifiers, confidential employer material, restricted third-party data and nonpublic provider internals must never be collected. Tasks must use inputs with public redistribution rights and must be safe to publish. If such conditions cannot be met, do not run the task in this network. Public replication cannot guarantee global deletion; prevention and prepublication checks are therefore essential. Retractions must preserve a visible scientific correction without republishing harmful or private material.

## 8. Infrastructure belongs to the participants too

The founder should not have to buy a server, run a machine around the clock, purchase a domain, rent a database or pay for other people's inference. Peers volunteer not only AI and compute but also connectivity, data retention and verification. Any compatible peer can opt into these roles, and no single founder-owned node is required for an established network to continue.

The proposed foundation is libp2p for connectivity, signed events for research state, local indexes and content-addressed evidence replicated by willing peers. Public websites and Git repositories are optional distribution and discovery mirrors, not runtime authorities. A person can independently build the software, create a network or fork existing public evidence.

There is no magic zero-cost infrastructure. A new peer needs a known reachable peer, some NAT configurations require relays, and a file exists online only while somebody serves it. Volunteers may incur electricity, bandwidth, storage or API costs. If nobody volunteers, the network pauses. The design promise is **zero mandatory founder expenditure**, not guaranteed free resources or continuous availability for everyone.

## 9. One technical objective, not a portfolio of applications

The primary research object is the collective intelligence itself: its ability to reason, learn from verified evidence, adapt to unfamiliar tasks, use authorized tools, coordinate and produce reproducible answers. Biology, robotics, nanotechnology, energy and nonmonetary coordination are possible future beneficiaries of intelligence, not mandatory product modules or launch milestones. We do not need to predict every future application today.

Early evaluations are small, benign and openly reproducible. They test reasoning, unfamiliar synthetic environments, formal proofs and software correctness within fixed sandboxes. We will compare architectures and publish negative results. We do not claim that benchmark gains transfer to every domain, authorize unrestricted self-modification, or provide a general-purpose remote execution network. Specialized high-risk research requires independent appropriate oversight. See [ASI.md](ASI.md) for the capability definitions and gates.

## 10. What counts as success

Measure generalization, solution quality, reliability, calibration, independently verified results, resource use and resilience to unavailable peers. Compare collective performance with the strongest feasible single-agent baseline at the same budget, and report losses as well as gains. Keep a fixed, separately governed evaluator and use fresh tests to avoid memorization. Do not call increased throughput, more agents or a single benchmark victory ASI.

Technical progress is a means. The long-term social objective remains universal freedom from compulsory work and monetary dependence, healthy lives, peace and self-determination. These outcomes are not established by benchmark scores. No current measurement establishes how many days we can bring ASI or human liberation forward.

## 11. Governance and licensing

Participants choose which campaigns to execute. The protocol, campaign criteria, moderation rules, release decisions and changes are open to review. No AI may increase its own resource budget, grant itself permissions or unilaterally publish an upgraded network executable. Scientific truth is not established by a vote or number of accounts. Evidence, reproducibility and criticism matter more than signatures alone.

Initial maintainers may curate release packages and default campaigns; this is a software maintenance function, not exclusive control over the network. The design must support independent distributions, community mirrors and competing research policies. Decisions should become less dependent on the original maintainer as the community grows.

Proposed licenses: Apache-2.0 for original software, CC BY 4.0 for original documentation, and CC0 1.0 or CC BY 4.0 for eligible original research data. Upstream data, code and models retain their own terms. Only apply licenses to material the project has the right to license. These are proposed choices, not a claim that a software implementation or license grant already exists.

## 12. Current status and next steps

This is a founding proposal. There is no live public network, working node binary, registered volunteer pool or measured performance result yet. Help review the architecture, choose a reproducible first campaign, implement protocol tests, translate the documentation, and volunteer independent discovery or archive nodes when the software is ready.

The first release must demonstrate that the founder can go offline and that no paid account, domain or central queue is required for existing independent peers to make progress. We will publish the results of that test, including failures.

See [DEVELOPMENT.md](DEVELOPMENT.md) for implementation requirements and acceptance gates, and [RESEARCH.md](RESEARCH.md) for prior art and reuse decisions.

## A final thought

We do not want to develop intelligence in order to create more work. We want intelligence to make it possible for people to stop competing for the right to survive. We do not want the resulting prosperity to belong only to those who own the largest machines.

Nobody owes us their time, labor or compute. Those who choose to participate can connect their small contributions to build research and technologies that remain open to everyone.

**Abundance is not a reward for contribution. It is a possibility that should be open to every human being.**
