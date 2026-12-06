// SPDX-License-Identifier: Apache-2.0

//go:build windows || linux

package contribute

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// memoryHogScript allocates 1 MiB chunks until it has 1 GiB or until Python raises
// MemoryError. It exits 1 with MemoryError on stderr if the cap stopped it, and 0
// if it allocated everything (meaning no cap was applied).
const memoryHogScript = `import sys
chunks = []
try:
    for _ in range(1024):
        chunks.append(b"x" * (1 << 20))
except MemoryError:
    sys.stderr.write("MemoryError: worker reached its memory cap\n")
    sys.exit(1)
sys.exit(0)
`

// hogWorker writes a fake worker package whose __main__ is the memory hog.
func hogWorker(t *testing.T) WorkerConfig {
	t.Helper()
	cfg := fakeWorker(t)
	pkg := filepath.Join(cfg.Dir, "abundance_worker")
	if err := os.WriteFile(filepath.Join(pkg, "__main__.py"), []byte(memoryHogScript), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestMemoryHogIsStoppedAtTheCapAndReportedAsMemoryLimit runs a worker that
// allocates far beyond a 256 MiB cap. The run must fail with ErrWorkerMemoryLimit,
// not succeed and not be reported as an ordinary failure. Windows enforces the cap
// with a job object (JOB_OBJECT_LIMIT_JOB_MEMORY); Linux with RLIMIT_AS via prlimit.
func TestMemoryHogIsStoppedAtTheCapAndReportedAsMemoryLimit(t *testing.T) {
	cfg := hogWorker(t)
	job := workerJob{
		dataset:        []byte("hog"),
		config:         map[string]any{"adapter": "none"},
		timeout:        120 * time.Second,
		maxMemoryBytes: 256 << 20,
	}
	_, _, err := runWorker(context.Background(), cfg, job)
	if !errors.Is(err, ErrWorkerMemoryLimit) {
		t.Fatalf("hog run: err %v, want ErrWorkerMemoryLimit", err)
	}
}

// TestWithoutACapTheSameHogIsNotReportedAsMemoryLimit shows the cap, not the
// script, causes the failure: with no cap the hog exits 0 and writes no result,
// so the run is an ordinary missing-result failure.
func TestWithoutACapTheSameHogIsNotReportedAsMemoryLimit(t *testing.T) {
	cfg := hogWorker(t)
	job := workerJob{
		dataset: []byte("hog"),
		config:  map[string]any{"adapter": "none"},
		timeout: 120 * time.Second,
	}
	_, _, err := runWorker(context.Background(), cfg, job)
	if errors.Is(err, ErrWorkerMemoryLimit) {
		t.Fatalf("uncapped hog: err %v, must not be ErrWorkerMemoryLimit", err)
	}
	if !errors.Is(err, ErrWorkerFailed) {
		t.Fatalf("uncapped hog: err %v, want ErrWorkerFailed (no result written)", err)
	}
}
