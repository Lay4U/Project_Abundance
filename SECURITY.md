# Security Policy

Project Abundance is a research prototype. It has not been released, and no public beta or release candidate exists yet. See [docs/STATUS.md](docs/STATUS.md) for the current state and [docs/THREAT_MODEL.md](docs/THREAT_MODEL.md) for the trust boundaries.

## Supported versions

| Version | Supported |
|---|---|
| `main` branch (prototype) | Security reports are welcome and reviewed on a best-effort basis |
| `0.1.0-prototype` (P0–P3, never published as a release) | Not supported; there is no release artifact to support |
| `Unreleased` (v0.7 round 1 work) | Not supported as a release; reports against it are still useful |

No version is currently covered by any security guarantee. Running the code is at your own risk, and the project does not yet recommend running it on a public network.

## Reporting a vulnerability

Please report vulnerabilities privately using GitHub Security Advisories:

1. Open the repository at <https://github.com/Lay4U/Project_Abundance>.
2. Go to the **Security** tab and choose **Report a vulnerability**.
3. Describe the issue, the affected files or commands, and the steps to reproduce it.

> Private vulnerability reporting must be enabled by the repository owner under the repository's security settings. Until it is enabled and confirmed, use the same Security tab path and, if the option is missing, open a public issue that says only "I have a security report, please enable a private channel". Do not put technical details in that issue.

## What not to post publicly

Do not post any of the following in public issues, pull requests, discussions, or chat:

- A working exploit, or a proof of concept that would let someone attack a running node.
- API keys, tokens, `api-token` files, `.env` values, private keys, or the contents of a key file.
- Personal data of any person, including peer identifiers linked to a real person or network address.
- The held-out evaluation answers or the campaign canary string. These live in a gitignored `private/` directory and must not be published before scoring is complete.
- Details of an unpatched issue in a third-party dependency, until the upstream advisory is public.

If a report contains any of these, we will ask you to redact it before we discuss it further.

## Scope

In scope:

- The Go CLI and node (`cmd/abundance`, `internal/...`), including the local HTTP API bound to loopback.
- The Python worker (`worker/abundance_worker`).
- The protocol and event verification code (`protocol/`).
- The CI workflow and scripts in this repository (`.github/`, `scripts/`).
- Published campaign artifacts and the static site output.

Out of scope:

- Denial of service by flooding a public peer from outside a test environment.
- Social engineering of maintainers or participants.
- Findings that require a modified local build or a compromised machine.
- Cost or billing issues with third-party model providers. Report those to the provider.

## Response expectations

These are goals, not guarantees. The project is maintained by volunteers.

- Acknowledge a private report within about 7 days.
- Give an initial assessment (valid, invalid, or needs more information) within about 14 days.
- Aim to fix confirmed high-severity issues before any public release, and to coordinate disclosure with the reporter.
- Credit the reporter in the advisory if they want credit.

No bug bounty or monetary reward is offered. Security reporting is voluntary and does not earn contribution points, rankings, or any other reward.

## Independent review status

No independent security review has been performed yet. The review is a release gate under V07-09 and is currently BLOCKED. Do not treat the absence of reported issues as evidence that the code is secure.
