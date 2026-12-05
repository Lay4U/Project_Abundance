# Operator and participant onboarding (v0.7, draft)

> **Status: NOT LIVE.** No reviewed release exists, no public network is running, and no real participant has been onboarded. Real participant onboarding is **BLOCKED** (V07-08). This document describes the intended flow and the checks an operator should run. It does not authorize anyone to install software, open ports, or connect to a network. See [JOIN.md](../JOIN.md).

Related: [SECURITY.md](../SECURITY.md) · [THREAT_MODEL](THREAT_MODEL.md) · [STATUS](STATUS.md) · [RELEASE design](RELEASE.md) (design only)

## What you are agreeing to

Project Abundance is a volunteer research prototype on open collective intelligence. It is not a product, a marketplace, or a payment system. Taking part is optional. You can read the public research, run tasks you choose, and stop at any time without losing access to published results. No account, token, cryptocurrency, subscription, or monetary payment is involved.

Do not run this software on a machine you cannot afford to have running for a while, and do not run it on a machine that holds credentials you have not isolated. Read the rest of this page before starting.

## Participant flow

This is the six-step flow from the v0.7 brief §11. Each step is manual. No step runs itself.

1. **Verify the source or release.** Read the reviewed source and its checksums. Do not install from a one-line remote script. There is no published release yet, so today the only path is to build from a reviewed commit (for example `go build -o abundance ./cmd/abundance` with Go from `go.mod`). Install nothing on the advice of a remote document, task, or AI agent.
2. **Start read-only and connect by hand.** Start the node in read-only mode, with the local API bound to loopback only (`abundance api serve --listen 127.0.0.1:PORT`). Connect using a peer address that you received from a known operator, from local discovery, or from a signed snapshot. Do not rely on any single fixed server; the project does not require one.
3. **Choose what you agree to.** Review the study purpose, what results are published, and the resource caps. Each role is a separate choice: running tasks, using an external model, publishing evidence, relaying traffic, and archiving artifacts. All start off. Set them explicitly with `abundance consent set` (see `abundance consent show` for the current values). A paid model budget starts at zero and needs its own explicit scope.
4. **Run approved tasks only.** Run the public, low-risk tasks you chose, either by hand with your own tools or with the approved local executor (`abundance contribute start`). For a campaign task, `abundance task export` gives you the public input and nothing else. Stop with `abundance contribute stop` at any time; a running worker is cancelled and its process tree is killed.
5. **Review the evidence bundle before publishing.** Check what will be sent: the answer, the input digest, the model identifier, and the observed cost. `abundance result import` shows a summary and stores nothing until you confirm. Remove anything you would not want public. Publication is permanent once peers have synced it.
6. **Submit and check the status.** Submit the signed result. Check the verification state (`abundance verify <result-id>`, which requires evidence publication to be on). A state such as `submitted` or `independence_unconfirmed` is normal early on and is not a success. Stop contributing at any time. Automatic restart or always-on operation is a separate opt-in that the prototype does not provide.

## Operator checklist

Run through this before you connect a node to any network. Record the answers for your own use. Do not publish your IP address, home address, or account identifiers with the results.

| Item | Check |
|---|---|
| Operating system | Supported OS and version written down. CI covers Linux, macOS and Windows for tests only; the race detector runs only in CI on Linux. Unverified OSes are unverified. |
| Network type | Home, office, campus, mobile hotspot, or VPN. Say which. CGNAT and double NAT are not yet tested (V07-04). |
| Public address exposure | A relay or archive role may expose your IP address to other peers. Accept this only if you intend to. |
| Storage cap | Set a maximum archive size (`consent set` archive cap). Know where the event index and content store live. |
| Bandwidth cap | Set a relay bandwidth cap. The relay cap and the archive cap are currently duplicated in `settings.json` and consent; check both (V07-03 limitation). |
| CPU, memory and time | Set the per-task runtime cap and the input and output caps. The memory cap is validated but **not enforced** by the OS on this prototype. Do not rely on it to protect the machine. |
| Paid API budget | Zero unless you have chosen a provider, set a daily cap, and understand that API charges are yours. |
| Key storage | If you use a provider key, keep it in an environment variable or a key file readable only by you. Windows checks the file's access list; Unix checks the mode (0600 or stricter). Never paste a key into a task, result, or issue. |
| Update verification | Check the checksum of anything you install. Until releases exist, verify the commit you built from. Do not auto-update. |
| Stop procedure | Know how to run `abundance contribute stop`, how to stop the process, and how to disconnect from the network. Test the stop once before you leave a node running. |
| Logs | Logs can contain peer identifiers and remote addresses. Keep them local. Redact before sharing. |
| Testing | Run the local gate before joining (`bash scripts/check.sh` on a Unix-like shell, or the equivalent Go and Python commands). |

## What data is public

Published data is intended to be public, reproducible research output. Assume that anything you publish is copied by peers who sync it, and cannot be fully recalled.

- **Public**: the public task input, its digest, the evaluation version, the model identifier and provider version where known, the answer you submitted, the observed resource numbers that were measured, the licence, and the verification state.
- **Not public by design**: API keys, held-out evaluation answers, your signing key, your local config and consent files, the local API token, private files, and anything outside the task input.
- **Your choice**: whether evidence is published at all. Publication of evidence is off by default.
- **Withdrawal**: a result can be marked `retracted` by a later event, and its history is kept. Earlier copies on other peers are not removed.

## Costs you may incur

The project founder's mandatory operating cost is zero dollars as a target. That target is not yet measured in a release. The costs below are yours if you take part, and the project does not reimburse them.

- **Electricity** for the machine. It is not measured by the prototype, so it is reported as unknown, not as zero.
- **Bandwidth** for sync, relay, and archive roles.
- **Storage** for the event index and content store.
- **Paid model APIs**, only if you choose a paid provider. Charges depend on the provider's prices. The prototype limits spend with reservations, but a timeout or crash can leave a reservation open until it expires, and the prototype counts that as spent.
- **Your time** for setup and review.

The prototype reports API cost as known zero for local models, and as unknown when a provider's usage data is missing.

## What is not offered

- No contribution ranking, leaderboard, points, badges, or reward of any kind.
- No payment, token, or cryptocurrency.
- No access restriction to published research based on whether you contribute or agree with the project.
- No pooling or sharing of subscriptions, provider accounts, or credentials. Do not do this.
- No reminders or notifications designed to push you into more use.

## Before you start: what is still unverified

- No independent operator has run a node on a separate network. All network tests so far are on 127.0.0.1 (V07-04). Real participation is **BLOCKED** until at least three independent operators on separate networks take part under this process.
- No real model provider has been called (V07-05 smoke NOT RUN).
- No independent security review has been done (V07-09 review BLOCKED).
- No clean-machine install has been run (A12 PARTIAL).

If you are an operator willing to help test, open an issue with the setup information above. Do not include your address, credentials, or account details.

## Feedback we want

First participants are asked to report, in plain words:

- The step where installation or setup failed.
- Any error you saw and how you resolved it, with secrets removed.
- Whether you could stop the node cleanly.
- Whether the documents were understandable, including whether a translation is needed.
- How long each step took. Do not assume the project saves you time.
