# R2-D — Campaign publish, imported results in eval, submission generator

## Task

R2-D (see `tasks/V07_ROUND2.md`, row R2-D): (1) `abundance campaign publish --dir DIR [--yes]`; (2) imported manual results scored by `abundance eval run` with provenance marks; (3) `abundance eval generate` that calls only the worker's fixed adapters for arms S1-S4; (4) tests with the `none` adapter and a 127.0.0.1 fake Ollama.

## Commit

Base `e380947`, uncommitted working-tree changes. Nothing was committed. Other agents' changes in the same tree (`internal/contribute/ledger*.go`, `internal/p2p/p2p_test.go`, `scripts/netns/`, `docs/RELEASE.md`, `.github/workflows/*`, `tests/netlab/`) are not part of this record.

## Status

PASS for the implemented scope, verified with the `none` adapter and a 127.0.0.1 fake Ollama. Real model outputs: NOT RUN. No provider, paid API, or real Ollama model was called. Campaign publish is local only: it writes signed events into the node index and does not talk to peers.

## Scope

1. **`campaign publish`** (`internal/participate/publish.go`, `cmd/abundance/publish.go`).
   - Checks: `eval.LoadCampaign` (manifest and file digests, split overlap); manifest schema; non-empty license and canary; no `private/` path anywhere in the tree or in the manifest's file list; no held-out answer file (any name containing `heldout_answers`, or any `heldout/*answer*` file). The public commitment file `heldout_answers.sha256` is exempt.
   - Prints digests, license, dev task count and dataset digest, then requires `y` or `--yes`. Without confirmation nothing is signed.
   - Publishes only the dev split, as `{id, question, answer}` records, through the existing `contribute.PublishCampaign` (adapter `none`, cost 0). That writes `campaign.create` and `task.create`.
2. **Imported results scored by `eval run`** (`internal/eval/manual.go`, `run.go`, `score.go`, `report.go`, `submission.go`; `cmd/abundance/eval.go`).
   - `--import-bundle FILE` (repeatable) checks each bundle with `participate.CheckResult` (the same checks as `result import`, no storage) and scores it as the `manual` arm, one attempt per task, aggregation `single`.
   - The manual arm is written into the bundle as `manual/results.jsonl` plus artifacts, so rescoring the bundle's `submissions/` gives the same report.
   - Report: per-arm `provenance` (`fixture`, `generated`, `manual-import`), label `mixed-provenance` when both kinds are present, `manual-import` for manual only.
3. **Submission generator** (`worker/abundance_worker/eval_gen.py`, `worker/abundance_worker/__main__.py` dispatch, `internal/eval/generate.go`, `cmd/abundance/eval_generate.go`).
   - Go builds a plan from the dev split (id and public prompt only; the plan has no answer field and the Python side refuses any item carrying one). Arm sizes come from `preregistration.json` (S1 1, S2 3, S3 3, S4 1).
   - Python runs every attempt through `cli.build_adapter` (the worker's own adapters, consent re-check, outbound scrub and `Budget`). It adds only the schedule and prompt text.
   - S1: plain prompt. S2: the same plain prompt, k times. S3: k prompts with declared prefix `[variant i] `. S4: one review whose question lists the S3 candidate answers and never the reference.
   - Token budget: `ceil(len(prompt)/4) + max_output_tokens` estimated per call, checked before each call. A refused call is recorded `failed`/`budget_exceeded` and not sent.
   - Consent: `eval.GenerateCost` reuses `policy.Consent.Validate`, `ErrExternalModelScope`, `ErrPaidAdapterNoBudget` and `MicrosFromUSD`. Free adapters cost 0. Paid needs the scope, a daily budget, and `--max-api-cost-micros`; the smaller cap is recorded.
   - Output: `origin.json` (`fixture` for `none`, `model` otherwise), `<arm>/results.jsonl` for the requested arms, `artifacts/`, `generation.json` (arms, token budget, calls, refusals, tokens observed = null).
   - Records carry real `elapsed_ms` and `cost_micros` (known 0 for free adapters). Token counts stay null because no adapter reports them.

## Changed files

| File | Change |
|---|---|
| `worker/abundance_worker/eval_gen.py` (new) | Plan validation, arm schedule, prompt variants, token budget, output |
| `worker/abundance_worker/__main__.py` | `eval-gen` dispatch before the existing `run` entry point; `cli.py` and `adapters.py` untouched |
| `worker/tests/test_eval_gen.py` (new) | 8 tests on a `FakeProvider` 127.0.0.1 server |
| `internal/eval/generate.go` (new) | `GenerateCost`, `Generate`, plan, output checks, submission writer |
| `internal/eval/generate_test.go` (new) | Cost table, arm checks, fake Ollama tests, reference-leak test, budget test, import reproducibility |
| `internal/eval/manual.go` (new) | `Imported`, `addImported` (manual arm files) |
| `internal/eval/eval.go` | `ManualArm`, `GenerationFile` constants |
| `internal/eval/submission.go` | Optional `manual/` arm loaded; `decodeRecords` helper; whitelist for `manual/results.jsonl` and `generation.json` |
| `internal/eval/score.go` | Manual arm scored with spec 1 attempt, `single` |
| `internal/eval/report.go` | Label for mixed and manual runs, per-arm `provenance`, manual row |
| `internal/eval/run.go` | `Options.Imported`, merge step |
| `internal/participate/publish.go` (new), `publish_test.go` (new) | `PlanPublish`, public-only checks, dev dataset, `Publish` |
| `cmd/abundance/publish.go` (new), `publish_test.go` (new) | `campaign publish`, confirmation, CLI and end-to-end tests |
| `cmd/abundance/eval.go` | `--import-bundle`, `eval generate` dispatch |
| `cmd/abundance/eval_generate.go` (new) | `eval generate` flags, worker config, consent |
| `cmd/abundance/participate.go` | `cmdCampaign` takes stdin and dispatches `publish`; `confirmPrompt` shared with `result import` |
| `cmd/abundance/participate_test.go` | Call updated for the new `cmdCampaign` signature |
| `cmd/abundance/main.go` | Passes stdin to `cmdCampaign`; usage lines for publish and generate |

## Commands executed

```
gofmt -l .                                   -> (empty)
go vet ./...                                 -> exit 0
go test -count=1 ./...                       -> all packages ok (cmd/abundance, internal/eval, internal/participate, and the rest)
python -m pytest -q                          -> 60 passed in 12.07s
```

Line endings: two files were written by Python in text mode and came out CRLF; they were converted back to LF (`git ls-files --eol` shows `i/lf w/lf`). No CRLF remains in files this record touches.

## Tests

- Python (`worker/tests/test_eval_gen.py`, 8 tests): all arms produce the declared attempt counts; S4 sees only S3 candidates; no request carries the reference answer; an item with an `answer` key is refused before any call; S4 without S3 is refused; token budget enforced and recorded; a paid adapter without consent is refused with no request; CLI writes the output file.
- Go `internal/eval`: cost rules (consent scope, budget, caps, unknown adapter); arm plan (unknown, duplicate, S4 without S3); generation with `none` produces 192 attempts and a fixture label; two runs give the same report digest; with `ollama` against a 127.0.0.1 `httptest` server, no prompt carries a reference answer as a token (question and scaffolding removed first), and 24 S4 prompts list candidates; token budget of 2000 refuses calls and the recorded call count equals the requests the server saw; non-empty output dir refused; imports of all 24 gold answers score as manual, reproduce the same digest, and rescoring the bundle gives the same digest; manual arm refuses a second copy.
- Go `internal/participate`: public copy publishes only 24 dev records with no held-out task ids; `private/` refused; a held-out answer file refused, wherever it sits; the public commitment file does not block.
- Go `cmd/abundance`: publish without confirmation stores nothing; `--yes` stores exactly 2 events (campaign.create, task.create); a campaign with `private/` is refused even with `--yes`; `confirmPrompt` accepts only y/yes; `eval generate` (none) then `eval run --import-bundle` twice gives the same label and report digest; a bundle with a wrong licence is refused before scoring.

## Evidence

- Report digest for the mixed run (generated `none` + 24 imported gold answers) is identical across runs and across rescoring of the bundle's `submissions/`. Asserted in `TestImportedManualResultsAreScoredAndReproduce` and `TestEvalGenerateThenScoreWithImportsReproducesReport`.
- The manual arm of that run is `manual-import` with 24/24 correct; generated arms are `fixture`; label `mixed-provenance`.
- Reference-answer leakage: `TestGenerateNeverSendsReferenceAnswersAndS4SeesOnlyCandidates` captures every request body at the fake server and checks it. The first version of the check matched digits inside `reply-10`; it now strips the question and scaffolding and matches whole tokens.

## Security, licensing, cost

- No paid call was made. The `openai-compatible` path is covered only by the consent refusal test; no request was sent to any paid endpoint.
- Generation calls the worker adapters only; no tools, no shell, no loops beyond the declared arm sizes.
- Reference answers never enter a plan. The Python side refuses items with an `answer` key, and Go's `generatorItems` sends only `id` and `question`.
- Publish writes only the dev split and refuses any `private/` or held-out answer path. It stores no credential.
- Licence: publish takes the manifest licence; import requires it to match the campaign (existing `CheckResult`).
- Cost: free adapters record `cost_micros` 0; paid spend would be recorded from the worker's `Budget`.

## Limitations

- **Real model runs NOT RUN.** Only `none` and a fake Ollama were exercised.
- **Token budget is an estimate.** Adapters do not return token counts, so the budget uses `ceil(chars/4)+max_output_tokens` per call and `tokens_observed` is null everywhere.
- **S3 diversity is a declared prompt prefix, not a seed.** The adapters have no seed parameter and `adapters.py` is outside this task. With a temperature-0 model, S2 and S3 samples may be identical.
- **Publish is local.** It writes events to the node index only; no network publication.
- **Publish dataset includes dev answers.** The dev split is public by design in this campaign; held-out answers are never read.
- **Campaign directory must be a public copy** (no `private/`). The operator's working copy cannot be published as is.
- **Import is from bundle files only.** Querying the local index for imported results is not implemented. Import-scored runs need every dev task answered once.
- **`eval run` needs all four arms in `--submissions`** (the existing loader requires them). A generated set with only some arms cannot be scored alone.
- **`eval generate` supports the dev split only** in this release.
- **Consent for free adapters** checks no scope; `AllowedAdapters` is not consulted for local generation.
- **Reference-leak test is heuristic.** It checks whole-token matches after removing known scaffolding. It cannot detect a reference answer that was paraphrased.
- **`-race` NOT RUN** (no gcc on this machine).

## Remaining

1. Real Ollama smoke with an approved model (R2-F), recorded under its own task id.
2. Index query for imported manual results, so `eval run` can read them without bundle files.
3. Distinct declared seeds for S3 if the adapters gain a seed parameter.
4. Observed token counts from Ollama (`prompt_eval_count`, `eval_count`) if the adapter returns them.

## Rollback

- Revert the modified files listed above to `e380947` (`cmd/abundance/eval.go`, `main.go`, `participate.go`, `participate_test.go`; `internal/eval/eval.go`, `report.go`, `run.go`, `score.go`, `submission.go`; `worker/abundance_worker/__main__.py`).
- Delete the new files: `worker/abundance_worker/eval_gen.py`, `worker/tests/test_eval_gen.py`, `internal/eval/generate.go`, `internal/eval/generate_test.go`, `internal/eval/manual.go`, `internal/participate/publish.go`, `internal/participate/publish_test.go`, `cmd/abundance/publish.go`, `cmd/abundance/publish_test.go`, `cmd/abundance/eval_generate.go`, and this file.
- Events written by `campaign publish` are normal `campaign.create` and `task.create` events in the node index. Deleting the node's index removes them.
