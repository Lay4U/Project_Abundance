# Ollama smoke test (manual, user-approved model only)

Status: instructions only. Nothing in this file has been run. V07-05 did not
execute a real model.

## Preconditions (all required)

1. The user names one exact local model (for example `name:tag`) and approves
   running it. Do not pick a model yourself.
2. Ollama listens on loopback only (`127.0.0.1` or `localhost`). The worker
   refuses any other host.
3. The input is a public, non-sensitive dev task from a campaign, never a
   held-out task and never anything under `private/`.
4. The node's key exists (`abundance init --data-dir DIR`).
5. Paid adapters stay off. This smoke uses `ollama` only; API cost is 0 and
   electricity is not measured.

## Steps

```sh
# 1. Start the local server yourself, bound to loopback (default port 11434).
ollama serve

# 2. Confirm the approved model is present. Do not pull a different one.
ollama list

# 3. Allow the ollama adapter for this node, naming the exact model.
abundance consent set --data-dir DIR --contribute \
  --adapters none,ollama --ollama-url http://127.0.0.1:11434 --ollama-model APPROVED_MODEL

# 4. Inspect what the node will run; nothing is sent yet.
abundance consent show --data-dir DIR
```

To run a task, a campaign task must have been published with adapter
`ollama`. There is no CLI command to publish a campaign yet, so this step needs
the Go API (`contribute.PublishCampaign`) and is a known gap. Run it only when
that exists and the user has approved the task.

```sh
abundance contribute start --data-dir DIR
```

## Expected evidence to keep

- The result document (`abundance-worker-result/1`) with `model_id` equal to
  the approved model, `provider` `ollama`, `provider_version` null,
  `observed_cost_micros` 0, and `failure_cause` `none`.
- Timing (`timeout_s`) and any failure cause. A timeout must not be retried.
- The model name and the approval reference, recorded in the verification note.

## Stop

- `abundance contribute stop --data-dir DIR` ends a running session.
- Revert the adapter with `abundance consent set --data-dir DIR --adapters none`.
