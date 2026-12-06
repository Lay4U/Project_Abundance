# collective-eval-v1

Synthetic exact-match tasks for the S1-S4 collective evaluation harness. CC0-1.0. Fixture-only: no real model result exists. See `preregistration.json` (including amendment A1) for metrics, arms and rules.

## Splits

| Split | Path | Status |
|---|---|---|
| dev | `dev/` | public tasks and answers |
| heldout | `heldout/tasks.jsonl` | active; 24 reading tasks (`reading_order`, `reading_count`, `reading_code`); answers private |
| heldout-v1 | `heldout-v1-compromised/` | **compromised**, kept for history only; not scored |

## Held-out v1 is compromised

All 24 answers were computable from the public prompts (arithmetic, boolean logic and substring counting expressions), and the commitment was an unsalted hash, so anyone could confirm guesses offline. `commitment: unsalted (compromised)`. The split carries no evidential value and is not loaded by the harness.

## Held-out v2 commitment

`heldout_answers.sha256` holds `sha256(nonce || canonical answers)` (scheme `salted-v2`). The nonce is at least 32 random bytes. It stays in `private/heldout_answers.jsonl` (gitignored) together with the answers, and is published with them at reveal time. Reveal file: first line `{"nonce":"<hex>"}`, then one `{"answer","task_id"}` line per task. Canonical answers are one RFC 8785 line per answer, ordered by task id, each ending in a newline. Without the nonce a correct guess cannot be confirmed.

The tasks can be solved by reading the prompt, as any gradable task can; secrecy of the answers, not hidden information, is what the split relies on. After reveal the split is spent.
