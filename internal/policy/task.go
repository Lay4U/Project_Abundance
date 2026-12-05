// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/project-abundance/abundance/protocol"
)

// Limits for one task. Runtime and cost are the stricter of the local consent
// and the task. A campaign can lower a limit but never raise one.
const (
	maxTaskRuntimeSeconds = 3600
	maxTaskAPICostMicros  = 100 * microsPerUSD
	// maxTaskPayloadBytes bounds the canonical JSON of a task.create payload.
	// A task is a small fixed record; anything larger is refused before decoding.
	maxTaskPayloadBytes = 16 * 1024
)

// forbiddenTaskFields names keys a task must never carry. A task that asks for a
// command, a file path, a URL or a policy change is refused by name, so the
// error says what was asked for. Any other unknown key is refused by the strict decode.
var forbiddenTaskFields = []string{
	// execution: commands, code, interpreters and executor locations
	"argv", "command", "cmd", "code", "exec", "executable", "file", "input_path",
	"path", "script", "shell", "binary", "interpreter", "executor_path", "entrypoint",
	// environment and credentials
	"env", "environment", "env_vars", "api_key", "key", "token", "secret", "headers",
	// network targets
	"url", "endpoint", "base_url", "host",
	// tool calls
	"tools", "tool_calls", "functions",
	// policy and permission changes
	"policy", "consent", "allowlist", "allow", "permissions", "permission", "grant", "roles",
}

var (
	ErrForbiddenTaskField = errors.New("policy: task asks for a forbidden field")
	ErrInvalidTask        = errors.New("policy: task payload is invalid")
	ErrAdapterUnapproved  = errors.New("policy: adapter is not approved for this executor")
	ErrArtifactRefInvalid = errors.New("policy: task input is not a sha256 artifact hash")
)

// TaskSpec is the only shape a remote task.create payload may take. It names an
// approved executor and the artifact hashes it reads. It holds no code, no
// paths, no commands and no URLs. Money is integer micro-USD because the
// protocol rejects fractional numbers.
type TaskSpec struct {
	Executor          string   `json:"executor"`
	ExecutorSHA256    string   `json:"executor_sha256"`
	Adapter           string   `json:"adapter"`
	ArtifactHashes    []string `json:"artifact_hashes"`
	MaxRuntimeSeconds int      `json:"max_runtime_seconds"`
	MaxAPICostMicros  int64    `json:"max_api_cost_micros"`
}

// Limits is the effective, already-clamped budget for one run. Every field is
// the smaller of the task's request and the local consent; a task cannot raise any.
type Limits struct {
	Runtime        time.Duration
	APICostMicros  int64
	MaxInputBytes  int64
	MaxOutputBytes int64
	MemoryMB       int
	DiskBytes      int64
}

// ValidateTask decodes and checks a task.create payload. It fails closed on any
// unknown key, forbidden key, unapproved executor, hash mismatch or bad input.
func ValidateTask(payload map[string]any) (TaskSpec, error) {
	for _, key := range forbiddenTaskFields {
		if _, ok := payload[key]; ok {
			return TaskSpec{}, fmt.Errorf("%w: %q", ErrForbiddenTaskField, key)
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return TaskSpec{}, fmt.Errorf("%w: %w", ErrInvalidTask, err)
	}
	if len(raw) > maxTaskPayloadBytes {
		return TaskSpec{}, fmt.Errorf("%w: payload is %d bytes, limit %d", ErrInvalidTask, len(raw), maxTaskPayloadBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var spec TaskSpec
	if err := dec.Decode(&spec); err != nil {
		return TaskSpec{}, fmt.Errorf("%w: %w", ErrInvalidTask, err)
	}
	if _, err := ApprovedExecutor(spec.Executor, spec.ExecutorSHA256); err != nil {
		return TaskSpec{}, err
	}
	exec, _ := approvedByID(spec.Executor)
	if !slices.Contains(exec.Adapters, spec.Adapter) {
		return TaskSpec{}, fmt.Errorf("%w: %q for %s", ErrAdapterUnapproved, spec.Adapter, spec.Executor)
	}
	if len(spec.ArtifactHashes) != 1 {
		return TaskSpec{}, fmt.Errorf("%w: exactly one input artifact is required", ErrInvalidTask)
	}
	for _, h := range spec.ArtifactHashes {
		if len(h) != 2*32 || !protocol.IsLowerHex(h) {
			return TaskSpec{}, fmt.Errorf("%w: %q", ErrArtifactRefInvalid, h)
		}
	}
	if spec.MaxRuntimeSeconds < 1 || spec.MaxRuntimeSeconds > maxTaskRuntimeSeconds {
		return TaskSpec{}, fmt.Errorf("%w: max_runtime_seconds must be 1..%d", ErrInvalidTask, maxTaskRuntimeSeconds)
	}
	if spec.MaxAPICostMicros < 0 || spec.MaxAPICostMicros > maxTaskAPICostMicros {
		return TaskSpec{}, fmt.Errorf("%w: max_api_cost_micros out of range", ErrInvalidTask)
	}
	return spec, nil
}

// EffectiveLimits clamps a task's limits to this node's consent. The consent
// wins on every axis, and a paid adapter needs a non-zero daily budget.
func EffectiveLimits(c Consent, t TaskSpec) (Limits, error) {
	if !c.ContributionEnabled {
		return Limits{}, ErrContributionDisabled
	}
	if !slices.Contains(c.AllowedExecutors, t.Executor) {
		return Limits{}, fmt.Errorf("%w: %s", ErrExecutorNotAllowed, t.Executor)
	}
	if !slices.Contains(c.AllowedAdapters, t.Adapter) {
		return Limits{}, fmt.Errorf("%w: %s", ErrAdapterNotAllowed, t.Adapter)
	}
	daily := MicrosFromUSD(c.DailyAPIUSD)
	if t.Adapter == AdapterOpenAICompatible {
		if daily == 0 {
			return Limits{}, ErrPaidAdapterNoBudget
		}
		if !c.ExternalModel {
			return Limits{}, ErrExternalModelScope
		}
	}
	if err := c.Validate(); err != nil {
		return Limits{}, err
	}
	runtime := min(t.MaxRuntimeSeconds, c.MaxMinutes*60)
	cost := min(daily, t.MaxAPICostMicros)
	if t.Adapter != AdapterOpenAICompatible {
		cost = 0 // a free adapter spends nothing, whatever the task allows
	}
	return Limits{
		Runtime:        time.Duration(runtime) * time.Second,
		APICostMicros:  cost,
		MaxInputBytes:  int64(c.MaxInputKB) * 1024,
		MaxOutputBytes: int64(c.MaxOutputKB) * 1024,
		MemoryMB:       c.MaxMemoryMB,
		DiskBytes:      int64(c.MaxDiskMB) * 1024 * 1024,
	}, nil
}
