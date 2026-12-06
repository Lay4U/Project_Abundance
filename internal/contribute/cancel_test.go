// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/policy"
)

// fakeWorkerScript is a stand-in worker package. Its behaviour is chosen by the
// dataset bytes: "sleep" starts a child and blocks (the parent and child pids go
// to pids.txt next to the package), "big" writes an oversized result, "leak"
// prints the fake secret to stderr and exits 1, and anything else exits 0 with no result.
const fakeWorkerScript = `import os, subprocess, sys, time
from pathlib import Path

def arg(name):
    return sys.argv[sys.argv.index(name) + 1]

mode = Path(arg("--dataset")).read_text(encoding="utf-8").strip()
out = Path(arg("--out"))
here = Path(__file__).resolve().parent
if mode == "sleep":
    child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(600)"])
    (here / "pids.txt").write_text(f"{os.getpid()} {child.pid}\n", encoding="utf-8")
    time.sleep(600)
elif mode == "big":
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_bytes(b"x" * (2 * 1024 * 1024))
elif mode == "leak":
    sys.stderr.write("provider rejected key " + os.environ.get("ABUNDANCE_FAKE_SECRET", "") + "\\n")
    sys.exit(1)
`

// fakeWorker writes the fake package into a temp dir and returns a config that runs it.
// The real Python interpreter runs it as a real subprocess. Skips with a reason when Python is absent.
func fakeWorker(t *testing.T) WorkerConfig {
	t.Helper()
	py := os.Getenv("ABUNDANCE_PYTHON")
	if py == "" {
		py = "python"
	}
	if _, err := exec.LookPath(py); err != nil {
		t.Skipf("python interpreter %q not available, real subprocess tests not run: %v", py, err)
	}
	dir := t.TempDir()
	pkg := filepath.Join(dir, "abundance_worker")
	if err := os.MkdirAll(pkg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "__init__.py"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "__main__.py"), []byte(fakeWorkerScript), 0o600); err != nil {
		t.Fatal(err)
	}
	return WorkerConfig{Python: py, Dir: dir}
}

func pidsFile(cfg WorkerConfig) string {
	return filepath.Join(cfg.Dir, "abundance_worker", "pids.txt")
}

// waitForPids waits until the fake worker has started, then returns its parent and child pids.
func waitForPids(t *testing.T, cfg WorkerConfig) (int, int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(pidsFile(cfg))
		if err == nil && strings.Count(string(raw), " ") == 1 && strings.HasSuffix(string(raw), "\n") {
			fields := strings.Fields(string(raw))
			parent, _ := strconv.Atoi(fields[0])
			child, _ := strconv.Atoi(fields[1])
			return parent, child
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("fake worker never started its child")
	return 0, 0
}

// requireDead fails unless both pids are gone within a few seconds.
func requireDead(t *testing.T, pids ...int) {
	t.Helper()
	for _, pid := range pids {
		deadline := time.Now().Add(10 * time.Second)
		for processAlive(pid) && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if processAlive(pid) {
			t.Fatalf("process %d is still running after cancel", pid)
		}
	}
}

// Real subprocess cancel: the context is cancelled while the worker runs. The
// worker and its child must both be gone, and the error must say cancelled.
func TestCancelKillsTheWorkerProcessTree(t *testing.T) {
	cfg := fakeWorker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		waitForPidsQuiet(cfg)
		cancel()
	}()
	job := workerJob{dataset: []byte("sleep\n"), config: map[string]any{}, timeout: time.Minute}

	start := time.Now()
	_, _, err := runWorker(ctx, cfg, job)
	if !errors.Is(err, ErrWorkerCancelled) {
		t.Fatalf("err = %v, want ErrWorkerCancelled", err)
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("cancel took %s", time.Since(start))
	}
	parent, child := readPids(t, cfg)
	requireDead(t, parent, child)
}

// A runtime limit kills the whole tree too, and reports TIMEOUT rather than cancel.
func TestRuntimeLimitKillsTheWorkerProcessTree(t *testing.T) {
	cfg := fakeWorker(t)
	// The limit leaves room for Python to start and spawn its child on a loaded
	// machine; a 2s limit sometimes killed the worker before it wrote pids.txt.
	job := workerJob{dataset: []byte("sleep\n"), config: map[string]any{}, timeout: startupMargin}
	_, _, err := runWorker(context.Background(), cfg, job)
	if !errors.Is(err, ErrWorkerTimeout) {
		t.Fatalf("err = %v, want ErrWorkerTimeout", err)
	}
	parent, child := readPids(t, cfg)
	requireDead(t, parent, child)
}

// Stop during a run: `contribute stop` cancels the worker, the result is a
// single CANCELLED failure, and a restart submits nothing new for that task.
func TestStopCancelsTheRunningTaskAndRestartSubmitsNothingTwice(t *testing.T) {
	cfg := fakeWorker(t)
	author := newTestNode(t)
	worker := newTestNode(t)
	cid, tid := publishRaw(t, author, "sleep\n", policy.AdapterNone, 60)
	syncFrom(t, worker, author)
	optIn(worker, cid)
	worker.Worker = cfg

	type ran struct {
		sum Summary
		err error
	}
	done := make(chan ran, 1)
	go func() {
		sum, err := worker.Contribute(context.Background())
		done <- ran{sum, err}
	}()
	parent, child := waitForPids(t, cfg)
	if err := RequestStop(worker.DataDir); err != nil {
		t.Fatal(err)
	}
	var r ran
	select {
	case r = <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("Contribute did not return after stop")
	}
	if r.err != nil {
		t.Fatalf("Contribute: %v", r.err)
	}
	if !strings.Contains(r.sum.Stopped, "cancelled") || r.sum.Attempted != 1 || r.sum.Failed != 1 {
		t.Fatalf("summary = %+v", r.sum)
	}
	requireDead(t, parent, child)

	result := resultPayloadOf(t, worker, cid, tid)
	if result.Payload["status"] != "failed" || result.Payload["failure_code"] != codeCancelled {
		t.Fatalf("cancelled payload = %v", result.Payload)
	}
	if intField(t, result, "api_cost_micros") != 0 {
		t.Fatal("a local adapter must report API cost 0")
	}
	if result.Payload["energy_joules"] != nil || result.Payload["energy_measured"] != false {
		t.Fatalf("energy must be unmeasured (null), payload = %v", result.Payload)
	}
	if stopRequested(worker.DataDir) {
		t.Fatal("the stop request that cancelled the run was not consumed")
	}

	// Restart: the task is still listed as available, but this node already has its result.
	sum, err := worker.Contribute(context.Background())
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	if sum.Attempted != 0 || sum.Stopped != "no approved task available" {
		t.Fatalf("restart summary = %+v, want nothing attempted", sum)
	}
	_ = resultPayloadOf(t, worker, cid, tid) // fails if a second result exists
}

// A stop request written before a start is reported and consumed. Nothing runs.
func TestStopRequestPresentAtStartIsReportedNotSilentlyCleared(t *testing.T) {
	author := newTestNode(t)
	worker := newTestNode(t)
	cid, _ := publishRaw(t, author, "sleep\n", policy.AdapterNone, 60)
	syncFrom(t, worker, author)
	optIn(worker, cid)
	worker.Worker = WorkerConfig{Python: "python-not-used", Dir: "not-used"}
	if err := RequestStop(worker.DataDir); err != nil {
		t.Fatal(err)
	}
	sum, err := worker.Contribute(context.Background())
	if err != nil {
		t.Fatalf("Contribute: %v", err)
	}
	if sum.Attempted != 0 || !strings.Contains(sum.Stopped, "stop request found before start") {
		t.Fatalf("summary = %+v", sum)
	}
	if stopRequested(worker.DataDir) {
		t.Fatal("the reported stop request should be consumed once it has been honoured")
	}
}

// A paid run that times out settles its whole reservation as unknown, never as zero,
// and the child process is gone.
func TestPaidTimeoutSettlesTheReservationAsUnknown(t *testing.T) {
	cfg := fakeWorker(t)
	t.Setenv("ABUNDANCE_TEST_OPENAI_KEY", "test-only-not-a-real-key-0123456789")
	author := newTestNode(t)
	worker := newTestNode(t)
	cid, tid := publishRawPaid(t, author, "sleep\n", int(startupMargin/time.Second), 1000)
	syncFrom(t, worker, author)
	optIn(worker, cid)
	worker.Consent.AllowedAdapters = []string{policy.AdapterNone, policy.AdapterOpenAICompatible}
	worker.Consent.ExternalModel = true
	worker.Consent.DailyAPIUSD = 0.001 // 1000 micro-USD
	worker.Consent.OpenAI = &policy.OpenAIConfig{
		BaseURL: "https://api.example.com/v1", Model: "m", APIKeyEnv: "ABUNDANCE_TEST_OPENAI_KEY",
		PriceInUSDPerMTok: 1, PriceOutUSDPerMTok: 1, MaxOutputTokens: 8,
	}
	worker.Worker = cfg

	if _, err := worker.Contribute(context.Background()); err != nil {
		t.Fatalf("Contribute: %v", err)
	}
	result := resultPayloadOf(t, worker, cid, tid)
	if result.Payload["failure_code"] != codeTimeout {
		t.Fatalf("payload = %v, want TIMEOUT", result.Payload)
	}
	if got := intField(t, result, "cost_unknown_micros"); got != 1000 {
		t.Fatalf("unknown cost = %d, want the whole 1000 reservation", got)
	}
	if got := intField(t, result, "cost_spent_micros"); got != 1000 {
		t.Fatalf("spent = %d, want the reservation charged", got)
	}
	l, err := readLedger(worker.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Open) != 0 || l.UnknownMicros != 1000 || l.SpentMicros != 1000 {
		t.Fatalf("ledger = %+v, want settled unknown 1000", l)
	}
	parent, child := readPids(t, cfg)
	requireDead(t, parent, child)
}

func TestWorkerOutputOverTheCapIsRefused(t *testing.T) {
	cfg := fakeWorker(t)
	job := workerJob{dataset: []byte("big\n"), config: map[string]any{}, timeout: time.Minute, maxOutputBytes: 1024}
	_, _, err := runWorker(context.Background(), cfg, job)
	if !errors.Is(err, ErrOutputTooLarge) {
		t.Fatalf("err = %v, want ErrOutputTooLarge", err)
	}
}

// The worker's stderr is scrubbed before it can reach an error message.
func TestSecretsNeverAppearInWorkerErrors(t *testing.T) {
	cfg := fakeWorker(t)
	const secret = "test-only-secret-value-0123456789abcdef"
	job := workerJob{
		dataset: []byte("leak\n"),
		config:  map[string]any{},
		env:     map[string]string{"ABUNDANCE_FAKE_SECRET": secret},
		timeout: time.Minute,
	}
	_, _, err := runWorker(context.Background(), cfg, job)
	if !errors.Is(err, ErrWorkerFailed) {
		t.Fatalf("err = %v, want ErrWorkerFailed", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("secret appeared in error: %v", err)
	}
	if !strings.Contains(err.Error(), redacted) {
		t.Fatalf("error should show the redaction marker: %v", err)
	}
}

func readPids(t *testing.T, cfg WorkerConfig) (int, int) {
	t.Helper()
	raw, err := os.ReadFile(pidsFile(cfg))
	if err != nil {
		t.Fatalf("pids: %v", err)
	}
	fields := strings.Fields(string(raw))
	parent, _ := strconv.Atoi(fields[0])
	child, _ := strconv.Atoi(fields[1])
	return parent, child
}

// waitForPidsQuiet polls for the pid file without failing the test, for use in a goroutine.
func waitForPidsQuiet(cfg WorkerConfig) {
	for i := 0; i < 600; i++ {
		if raw, err := os.ReadFile(pidsFile(cfg)); err == nil && strings.HasSuffix(string(raw), "\n") {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// publishRaw publishes a one-task campaign whose input is the given bytes, with a free adapter.
func publishRaw(t *testing.T, n *Node, dataset string, adapter string, maxRuntimeSecs int) (string, string) {
	t.Helper()
	cid, tid, err := PublishCampaign(context.Background(), n, CampaignSpec{
		Title:          "contribute test fixture",
		Manifest:       []byte(`{"title":"contribute test fixture"}`),
		Dataset:        []byte(dataset),
		Adapter:        adapter,
		TaskName:       "cancel-task",
		MaxRuntimeSecs: maxRuntimeSecs,
	})
	if err != nil {
		t.Fatalf("PublishCampaign: %v", err)
	}
	return cid, tid
}

// publishRawPaid is publishRaw with the openai-compatible adapter and a paid cap.
func publishRawPaid(t *testing.T, n *Node, dataset string, maxRuntimeSecs int, maxCostMicros int64) (string, string) {
	t.Helper()
	cid, tid, err := PublishCampaign(context.Background(), n, CampaignSpec{
		Title:            "contribute test fixture (paid)",
		Manifest:         []byte(`{"title":"contribute test fixture (paid)"}`),
		Dataset:          []byte(dataset),
		Adapter:          policy.AdapterOpenAICompatible,
		TaskName:         "cancel-task",
		MaxRuntimeSecs:   maxRuntimeSecs,
		MaxAPICostMicros: maxCostMicros,
	})
	if err != nil {
		t.Fatalf("PublishCampaign: %v", err)
	}
	return cid, tid
}

// startupMargin is a runtime limit long enough for the fake worker to start its
// child and write pids.txt before the limit kills it, even on a loaded machine.
const startupMargin = 10 * time.Second
