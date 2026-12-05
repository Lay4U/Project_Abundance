//go:build netlab

// Package netlab drives separate `abundance` OS processes on 127.0.0.1 to rehearse
// the V07-04 network scenarios that can be run on one machine. It is behind the
// netlab build tag so `go test ./...` stays fast; scripts/test_network.sh runs it.
//
// Nothing here proves real-network behaviour (N1, N3, N5, and real N2/N4/N6/N7
// across independent operators). See docs/verification/V07-04.md.
package netlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

const (
	keyFile   = "node.key"
	indexFile = "index.db"
	casDir    = "cas"
	listenTCP = "/ip4/127.0.0.1/tcp/0"
	startWait = 30 * time.Second
	syncWait  = 60 * time.Second
)

var (
	buildOnce sync.Once
	binPath   string
	buildErr  error
	countRe   = regexp.MustCompile(`\((\d+) events\)`)
)

// binary builds cmd/abundance from the current tree once per test run. The build
// is a plain `go build` of the existing command: this package never edits it.
func binary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			buildErr = err
			return
		}
		dir, err := os.MkdirTemp("", "netlab-bin-")
		if err != nil {
			buildErr = err
			return
		}
		name := "abundance"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		binPath = filepath.Join(dir, name)
		cmd := exec.Command("go", "build", "-o", binPath, "./cmd/abundance")
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("go build: %w\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatalf("building abundance: %v", buildErr)
	}
	return binPath
}

// lab owns the data directories and running processes of one scenario, and
// records what each step observed so the run can be written out as JSON.
type lab struct {
	t       *testing.T
	bin     string
	root    string
	procs   map[string]*proc
	steps   []step
	started time.Time
}

type step struct {
	At     string         `json:"at"`
	Name   string         `json:"name"`
	Detail map[string]any `json:"detail,omitempty"`
}

func newLab(t *testing.T) *lab {
	t.Helper()
	return &lab{
		t:       t,
		bin:     binary(t),
		root:    t.TempDir(),
		procs:   map[string]*proc{},
		started: time.Now(),
		steps:   nil,
	}
}

func (l *lab) dir(name string) string { return filepath.Join(l.root, name) }

// record stores one observation and logs it, with a timestamp relative to the
// scenario start so recovery times can be read straight from the report.
func (l *lab) record(name string, detail map[string]any) {
	l.steps = append(l.steps, step{At: time.Since(l.started).Round(time.Millisecond).String(), Name: name, Detail: detail})
	l.t.Logf("%s %v", name, detail)
}

// writeReport writes the steps as JSON when NETLAB_OUT names a directory. It is
// how a run's evidence leaves the temp dir for docs/verification/V07-04.md.
func (l *lab) writeReport(scenario string) {
	out := os.Getenv("NETLAB_OUT")
	if out == "" {
		return
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		l.t.Logf("report dir: %v", err)
		return
	}
	data, err := json.MarshalIndent(map[string]any{"scenario": scenario, "steps": l.steps}, "", "  ")
	if err != nil {
		l.t.Logf("report encode: %v", err)
		return
	}
	if err := os.WriteFile(filepath.Join(out, scenario+".json"), data, 0o644); err != nil {
		l.t.Logf("report write: %v", err)
	}
}

// proc is one running `abundance start`. Its stdout is scanned for the listen
// lines that give its dialable addresses.
type proc struct {
	name  string
	cmd   *exec.Cmd
	buf   *lineBuf
	addrs []string
	done  chan struct{}
}

// lineBuf collects a process's output and signals when a listen line appears.
type lineBuf struct {
	mu     sync.Mutex
	all    bytes.Buffer
	listen chan string
}

func (b *lineBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.all.Write(p)
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if rest, ok := strings.CutPrefix(line, "listen  "); ok {
			select {
			case b.listen <- strings.TrimSpace(rest):
			default:
			}
		}
	}
	return len(p), nil
}

func (b *lineBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.all.String()
}

// start runs `abundance start` on the node's data dir with TCP on a random
// loopback port, dials each given address, and returns once it is listening.
// Dialling happens inside start, which also pulls from each peer it reaches.
func (l *lab) start(name string, peers ...string) *proc {
	return l.spawn(name, nil, peers...)
}

// spawn is start with extra flags, such as --relay, passed through unchanged.
func (l *lab) spawn(name string, extra []string, peers ...string) *proc {
	l.t.Helper()
	dir := l.dir(name)
	args := []string{"start", "--data-dir", dir, "--listen", listenTCP, "--quiet"}
	args = append(args, extra...)
	for _, p := range peers {
		args = append(args, "--peer", p)
	}
	cmd := exec.Command(l.bin, args...)
	buf := &lineBuf{listen: make(chan string, 8)}
	stdoutLog := logFile(l.t, dir, "start.stdout.log")
	stderrLog := logFile(l.t, dir, "start.stderr.log")
	cmd.Stdout = io.MultiWriter(buf, stdoutLog)
	cmd.Stderr = stderrLog
	if err := cmd.Start(); err != nil {
		l.t.Fatalf("starting %s: %v", name, err)
	}
	p := &proc{name: name, cmd: cmd, buf: buf, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		// Close the logs before done is signalled, so a caller can delete the
		// data dir as soon as kill returns (Windows will not remove open files).
		_ = stdoutLog.Close()
		_ = stderrLog.Close()
		close(p.done)
	}()
	l.procs[name] = p

	deadline := time.After(startWait)
	for {
		select {
		case a := <-buf.listen:
			p.addrs = append(p.addrs, a)
			if len(p.addrs) == 1 {
				// The first listen line is the TCP address; later lines are the same
				// node's other transports. One is enough to dial.
				return p
			}
		case <-p.done:
			l.t.Fatalf("%s exited before listening:\n%s", name, buf.String())
		case <-deadline:
			l.t.Fatalf("%s did not listen within %s:\n%s", name, startWait, buf.String())
		}
	}
}

// addr is the dialable address (with /p2p/ID) of a running node.
func (l *lab) addr(name string) string {
	l.t.Helper()
	p := l.procs[name]
	if p == nil || len(p.addrs) == 0 {
		l.t.Fatalf("no running process for %s", name)
	}
	return p.addrs[0]
}

// kill stops a node's process without a graceful shutdown, which is what a
// crashed or powered-off operator looks like to its peers.
func (l *lab) kill(name string) time.Time {
	l.t.Helper()
	p := l.procs[name]
	if p == nil {
		l.t.Fatalf("kill %s: not running", name)
	}
	at := time.Now()
	_ = p.cmd.Process.Kill()
	select {
	case <-p.done:
	case <-time.After(15 * time.Second):
		l.t.Fatalf("%s did not exit after kill", name)
	}
	delete(l.procs, name)
	return at
}

// cli runs a short-lived abundance command and returns its combined output.
func (l *lab) cli(args ...string) (string, error) {
	cmd := exec.Command(l.bin, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// mustCLI runs a command that must succeed.
func (l *lab) mustCLI(args ...string) string {
	l.t.Helper()
	out, err := l.cli(args...)
	if err != nil {
		l.t.Fatalf("abundance %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// initNode creates a node's key, index and peer list without starting it.
func (l *lab) initNode(name string) {
	l.t.Helper()
	l.mustCLI("init", "--data-dir", l.dir(name))
}

// events reads a node's event count through `status --no-probe`, which never
// dials anyone. It is safe while the node is running.
func (l *lab) events(name string) int {
	l.t.Helper()
	out, err := l.cli("status", "--data-dir", l.dir(name), "--no-probe")
	if err != nil {
		l.t.Fatalf("status %s: %v\n%s", name, err, out)
	}
	m := countRe.FindStringSubmatch(out)
	if m == nil {
		l.t.Fatalf("status %s: no event count in:\n%s", name, out)
	}
	var n int
	_, _ = fmt.Sscanf(m[1], "%d", &n)
	return n
}

// waitEvents polls until a node holds at least want events. It returns how
// long that took, which is the sync time the report needs.
func (l *lab) waitEvents(name string, want int) time.Duration {
	l.t.Helper()
	began := time.Now()
	deadline := began.Add(syncWait)
	for {
		if got := l.events(name); got >= want {
			return time.Since(began)
		}
		if time.Now().After(deadline) {
			l.t.Fatalf("%s: want %d events, have %d after %s", name, want, l.events(name), syncWait)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// seedCampaign writes a campaign.create and a task.create into a node's data dir
// with the same code path `contribute` uses. The node must not be running: the
// CLI has no command that creates campaigns or events, so this is the only way
// to put an event into a node's index without a worker run.
func (l *lab) seedCampaign(name, title string) string {
	l.t.Helper()
	dir := l.dir(name)
	ctx := context.Background()
	cas, err := store.NewCAS(filepath.Join(dir, casDir))
	if err != nil {
		l.t.Fatalf("seed %s: cas: %v", name, err)
	}
	index, err := store.OpenIndex(ctx, filepath.Join(dir, indexFile), cas)
	if err != nil {
		l.t.Fatalf("seed %s: index: %v", name, err)
	}
	defer func() { _ = index.Close() }()
	id, err := p2p.LoadIdentity(filepath.Join(dir, keyFile))
	if err != nil {
		l.t.Fatalf("seed %s: identity: %v", name, err)
	}
	node := &contribute.Node{Index: index, Signer: id, DataDir: dir, NetworkID: protocol.DefaultNetworkID}
	campaignID, _, err := contribute.PublishCampaign(ctx, node, contribute.CampaignSpec{
		Title:          title,
		Manifest:       []byte(fmt.Sprintf(`{"title":%q,"lab":"V07-04"}`, title)),
		Dataset:        []byte(fmt.Sprintf("dataset for %s\n", title)),
		Adapter:        "none",
		TaskName:       "task-" + title,
		MaxRuntimeSecs: 60,
	})
	if err != nil {
		l.t.Fatalf("seed %s: %v", name, err)
	}
	return campaignID
}

// eventIDs returns a node's event ids from its index. Call it only while the node
// is stopped, so the read is not racing a live writer.
func (l *lab) eventIDs(name string) []string {
	l.t.Helper()
	dir := l.dir(name)
	ctx := context.Background()
	cas, err := store.NewCAS(filepath.Join(dir, casDir))
	if err != nil {
		l.t.Fatalf("%s: cas: %v", name, err)
	}
	index, err := store.OpenIndex(ctx, filepath.Join(dir, indexFile), cas)
	if err != nil {
		l.t.Fatalf("%s: index: %v", name, err)
	}
	defer func() { _ = index.Close() }()
	ids, err := index.HaveIDs(ctx)
	if err != nil {
		l.t.Fatalf("%s: ids: %v", name, err)
	}
	return ids
}

// stopAll kills every process still running. Scenarios call it on exit so a
// failed assertion does not leave listeners behind.
func (l *lab) stopAll() {
	for name := range l.procs {
		_ = l.procs[name].cmd.Process.Kill()
		<-l.procs[name].done
		delete(l.procs, name)
	}
}

// logFile opens a log file in a node's data dir. The caller closes it once the
// process has exited. Failing to open it is fatal, because a silent scenario
// with no logs is hard to diagnose.
func logFile(t *testing.T, dir, name string) *os.File {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("log file: %v", err)
	}
	return f
}

// sameSet reports whether two id lists hold the same ids, each exactly once.
func sameSet(a, b []string) (bool, string) {
	seen := map[string]int{}
	for _, id := range a {
		seen[id]++
	}
	for id, n := range seen {
		if n != 1 {
			return false, fmt.Sprintf("duplicate id %s (%d copies)", id, n)
		}
	}
	if len(seen) != len(b) {
		return false, fmt.Sprintf("size %d vs %d", len(seen), len(b))
	}
	for _, id := range b {
		if seen[id] != 1 {
			return false, fmt.Sprintf("id %s missing on one side", id)
		}
	}
	return true, ""
}
