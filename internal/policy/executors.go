// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"errors"
	"fmt"
)

// Executor is an approved, fixed piece of code a node may run. Remote events can
// only name one by id; they can never supply code. The sha256 pins the exact
// bytes of the executor file, so a changed executor is refused until the
// allowlist here is updated by a reviewed release (DEVELOPMENT.md section 9.2).
type Executor struct {
	ID       string
	SHA256   string
	Adapters []string
}

// ExactMatchEvalID names the executor implemented by worker/abundance_worker/exact_match.py.
const ExactMatchEvalID = "exact-match-eval-v1"

var approvedExecutors = []Executor{
	{
		ID:       ExactMatchEvalID,
		SHA256:   "0ba21a4648d4062f1e798b9c3cf791ca2a22b193ab205fd6591f3ce301c5e52f",
		Adapters: []string{AdapterNone, AdapterOllama, AdapterOpenAICompatible},
	},
}

var (
	ErrUnknownExecutor      = errors.New("policy: executor id is not approved")
	ErrExecutorHashMismatch = errors.New("policy: executor sha256 does not match the approved code")
)

// ApprovedExecutors returns a copy of the allowlist.
func ApprovedExecutors() []Executor {
	out := make([]Executor, len(approvedExecutors))
	for i, e := range approvedExecutors {
		out[i] = Executor{ID: e.ID, SHA256: e.SHA256, Adapters: append([]string(nil), e.Adapters...)}
	}
	return out
}

// ApprovedExecutor returns the approved executor only when both id and sha256 match.
func ApprovedExecutor(id, sha256hex string) (Executor, error) {
	e, ok := approvedByID(id)
	if !ok {
		return Executor{}, fmt.Errorf("%w: %q", ErrUnknownExecutor, id)
	}
	if e.SHA256 != sha256hex {
		return Executor{}, fmt.Errorf("%w: %s declares %q", ErrExecutorHashMismatch, id, sha256hex)
	}
	return e, nil
}

func approvedByID(id string) (Executor, bool) {
	for _, e := range approvedExecutors {
		if e.ID == id {
			return e, true
		}
	}
	return Executor{}, false
}
