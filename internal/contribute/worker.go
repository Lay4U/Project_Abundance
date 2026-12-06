// SPDX-License-Identifier: Apache-2.0

// Package contribute runs approved work for a campaign on this node and records
// the claim, the result and an independent verification as signed events. It
// never runs code that an event supplied: the only executable is the approved
// Python worker, started with a scrubbed environment and a hard time limit.
package contribute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// WorkerResultSchema is the schema of the hashed result the Python worker writes.
// Schema 1 (run facts inside the hashed bytes) is still verified; see verify.go.
const WorkerResultSchema = "abundance-worker-result/2"

// runMetadataSchema is the schema of the unsigned run metadata file.
const runMetadataSchema = "abundance-worker-run-metadata/1"

// WorkerConfig says how to start the Python worker. Python is the interpreter
// name or path; Dir is the directory that contains the abundance_worker package.
type WorkerConfig struct {
	Python string
	Dir    string
}

// DefaultWorkerConfig reads ABUNDANCE_PYTHON and ABUNDANCE_WORKER_DIR, and
// otherwise uses "python" and a "worker" directory next to the working directory.
func DefaultWorkerConfig() WorkerConfig {
	cfg := WorkerConfig{Python: "python", Dir: "worker"}
	if v := os.Getenv("ABUNDANCE_PYTHON"); v != "" {
		cfg.Python = v
	}
	if v := os.Getenv("ABUNDANCE_WORKER_DIR"); v != "" {
		cfg.Dir = v
	}
	return cfg
}

var (
	// ErrWorkerTimeout means the worker was stopped at its runtime limit.
	ErrWorkerTimeout = errors.New("contribute: worker exceeded its runtime limit")
	// ErrWorkerFailed means the worker could not start or exited without a result.
	ErrWorkerFailed = errors.New("contribute: worker did not produce a result")
	// ErrWorkerCancelled means the run was stopped by `contribute stop`, Ctrl+C or the session limit.
	ErrWorkerCancelled = errors.New("contribute: worker was cancelled")
	// ErrOutputTooLarge means the result file is larger than the consent output cap.
	ErrOutputTooLarge = errors.New("contribute: worker result exceeds the output size limit")
	// ErrWorkerMemoryLimit means the worker reached its memory cap (best effort, see runGuard).
	ErrWorkerMemoryLimit = errors.New("contribute: worker reached its memory limit")
)

// workerJob is one run: the dataset bytes, the config the worker reads, the only
// extra environment variables it may see, and its wall-clock limit.
type workerJob struct {
	dataset        []byte
	config         map[string]any
	env            map[string]string
	timeout        time.Duration
	maxOutputBytes int64
	// maxMemoryBytes caps the worker tree's memory; 0 means no cap.
	maxMemoryBytes int64
}

// secrets lists every value this job holds that must not appear in output or errors.
func (j workerJob) secrets() []string {
	out := make([]string, 0, len(j.env))
	for _, v := range j.env {
		out = append(out, v)
	}
	return out
}

// costReport mirrors the worker's cost section (integer micro-USD).
type costReport struct {
	SpentMicrosThisRun   int64 `json:"spent_micros_this_run"`
	UnknownMicrosThisRun int64 `json:"unknown_micros_this_run"`
	ReservedMicrosOpen   int64 `json:"reserved_micros_open"`
}

// RunMetadata holds the run-environment facts the worker reports beside the
// hashed result. It is local and unsigned: no verifier reproduces it.
type RunMetadata struct {
	Schema             string  `json:"schema"`
	TimeoutS           float64 `json:"timeout_s"`
	ObservedCostMicros *int64  `json:"observed_cost_micros"`
	FailureCause       string  `json:"failure_cause"`
	Limits             struct {
		BudgetMicros int64 `json:"budget_micros"`
	} `json:"limits"`
	Cost costReport `json:"cost"`
	// RuntimeS is the wall-clock time this node observed for the run.
	RuntimeS float64 `json:"runtime_s"`
}

// WorkerResult is the hashed part of the worker's result document that Go reads.
// Run holds the unsigned run metadata of the same run; it is never hashed.
type WorkerResult struct {
	Schema         string      `json:"schema"`
	Executor       string      `json:"executor"`
	ExecutorSHA256 string      `json:"executor_sha256"`
	Adapter        string      `json:"adapter"`
	DatasetSHA256  string      `json:"dataset_sha256"`
	Status         string      `json:"status"`
	FailureCode    string      `json:"failure_code"`
	Total          int64       `json:"total"`
	Completed      int64       `json:"completed"`
	Correct        int64       `json:"correct"`
	ScorePPM       int64       `json:"score_ppm"`
	Run            RunMetadata `json:"-"`
}

// runWorker writes the job into a private temporary workspace, runs the worker
// as a subprocess with a scrubbed environment, and returns its parsed result,
// the exact hashed bytes it wrote, and (in WorkerResult.Run) the run metadata.
// The workspace is removed on return.
func runWorker(ctx context.Context, cfg WorkerConfig, job workerJob) (WorkerResult, []byte, error) {
	ws, err := os.MkdirTemp("", "abundance-job-*")
	if err != nil {
		return WorkerResult{}, nil, fmt.Errorf("contribute: workspace: %w", err)
	}
	defer os.RemoveAll(ws)

	datasetPath := filepath.Join(ws, "dataset.jsonl")
	configPath := filepath.Join(ws, "config.json")
	outPath := filepath.Join(ws, "result.json")
	metaPath := filepath.Join(ws, "meta.json")
	if err := os.WriteFile(datasetPath, job.dataset, 0o600); err != nil {
		return WorkerResult{}, nil, fmt.Errorf("contribute: writing dataset: %w", err)
	}
	configBytes, err := json.Marshal(job.config)
	if err != nil {
		return WorkerResult{}, nil, fmt.Errorf("contribute: encoding worker config: %w", err)
	}
	if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
		return WorkerResult{}, nil, fmt.Errorf("contribute: writing worker config: %w", err)
	}

	jobCtx, cancel := context.WithTimeout(ctx, job.timeout)
	defer cancel()
	// The guard exists before the worker starts, so a cancel always has a handle to kill.
	guard, err := newRunGuard(job.maxMemoryBytes)
	if err != nil {
		return WorkerResult{}, nil, fmt.Errorf("%w: %v", ErrWorkerFailed, err)
	}
	defer guard.close()
	cmd := exec.CommandContext(jobCtx, cfg.Python, "-B", "-m", "abundance_worker", "run",
		"--dataset", datasetPath, "--config", configPath, "--out", outPath, "--meta", metaPath)
	cmd.Dir = cfg.Dir
	cmd.Env = childEnv(job.env)
	// The worker and every child it starts are one tree: a cancel must reach all of it.
	setProcessGroup(cmd)
	cmd.Cancel = func() error { return guard.killTree(cmd) }
	cmd.WaitDelay = killGrace
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return WorkerResult{}, nil, fmt.Errorf("%w: %v", ErrWorkerFailed, err)
	}
	if err := guard.attach(cmd); err != nil {
		// Fail closed: a worker that is not limited does not run.
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return WorkerResult{}, nil, fmt.Errorf("%w: memory limit not applied: %v", ErrWorkerFailed, err)
	}
	runErr := cmd.Wait()
	elapsed := time.Since(started)
	// The parent context is checked first: a stop or Ctrl+C also cancels the job context.
	if ctx.Err() != nil {
		return WorkerResult{}, nil, fmt.Errorf("%w: %v", ErrWorkerCancelled, ctx.Err())
	}
	if errors.Is(jobCtx.Err(), context.DeadlineExceeded) {
		return WorkerResult{}, nil, fmt.Errorf("%w after %s", ErrWorkerTimeout, job.timeout)
	}
	if guard.memoryLimitHit(stderr.Bytes(), runErr != nil) {
		return WorkerResult{}, nil, fmt.Errorf("%w: cap %d bytes", ErrWorkerMemoryLimit, job.maxMemoryBytes)
	}
	if runErr != nil {
		msg := scrubText(strings.TrimSpace(stderr.String()), job.secrets()...)
		return WorkerResult{}, nil, fmt.Errorf("%w: %v: %s", ErrWorkerFailed, runErr, msg)
	}
	if info, err := os.Stat(outPath); err == nil && job.maxOutputBytes > 0 && info.Size() > job.maxOutputBytes {
		return WorkerResult{}, nil, fmt.Errorf("%w: %d bytes, limit %d", ErrOutputTooLarge, info.Size(), job.maxOutputBytes)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		return WorkerResult{}, nil, fmt.Errorf("%w: no result file: %v", ErrWorkerFailed, err)
	}
	var res WorkerResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return WorkerResult{}, nil, fmt.Errorf("%w: result is not JSON: %v", ErrWorkerFailed, err)
	}
	run, err := readRunMetadata(metaPath)
	if err != nil {
		return WorkerResult{}, nil, err
	}
	run.RuntimeS = elapsed.Seconds()
	res.Run = run
	return res, raw, nil
}

// readRunMetadata reads the worker's run metadata. Without it the run's cost is
// unknown, so the run is a failure rather than a result with a guessed cost.
func readRunMetadata(path string) (RunMetadata, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return RunMetadata{}, fmt.Errorf("%w: no run metadata: %v", ErrWorkerFailed, err)
	}
	var run RunMetadata
	if err := json.Unmarshal(raw, &run); err != nil {
		return RunMetadata{}, fmt.Errorf("%w: run metadata is not JSON: %v", ErrWorkerFailed, err)
	}
	if run.Schema != runMetadataSchema {
		return RunMetadata{}, fmt.Errorf("%w: unexpected run metadata schema %q", ErrWorkerFailed, run.Schema)
	}
	return run, nil
}

// childEnv is the only environment a worker sees: a few system variables, UTF-8
// and no bytecode, plus the explicitly named API key variable. Nothing else from
// this process (including other secrets) is inherited.
func childEnv(extra map[string]string) []string {
	env := []string{
		"PYTHONIOENCODING=utf-8",
		"PYTHONDONTWRITEBYTECODE=1",
	}
	for _, name := range []string{"PATH", "SYSTEMROOT", "TEMP", "TMP"} {
		if v := os.Getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	for name, value := range extra {
		env = append(env, name+"="+value)
	}
	return env
}

// checkResult verifies that a worker result is the one this task asked for.
func checkResult(res WorkerResult, executorSHA, datasetSHA string) error {
	switch {
	case res.Schema != WorkerResultSchema:
		return fmt.Errorf("contribute: unexpected result schema %q", res.Schema)
	case res.ExecutorSHA256 != executorSHA:
		return fmt.Errorf("contribute: worker ran executor %s, expected %s", res.ExecutorSHA256, executorSHA)
	case res.DatasetSHA256 != datasetSHA:
		return fmt.Errorf("contribute: worker read dataset %s, expected %s", res.DatasetSHA256, datasetSHA)
	}
	return nil
}

// pythonMemoryError reports whether a failed worker printed Python's MemoryError.
func pythonMemoryError(stderr []byte, failed bool) bool {
	return failed && bytes.Contains(stderr, []byte("MemoryError"))
}
