// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/project-abundance/abundance/internal/p2p"
)

// TASK_P1-a item 5: the CLI slice is `init`, `start --listen --peer` and
// `status`. These tests call run() directly, so they exercise the same code path
// the binary does without spawning a process, and they hold to the acceptance
// rule that nothing here reaches outside 127.0.0.1.

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a loopback port: %v", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

func tcpAddr(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", freePort(t))
}

// runCLI runs one command and returns its exit code and both streams.
func runCLI(ctx context.Context, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(ctx, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// syncBuffer is a buffer a test can read while the command writing it is still
// running, which is what a started node is: it blocks until asked to stop.
// bytes.Buffer would be raced here.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestInitCreatesOneNodeDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	code, out, errOut := runCLI(context.Background(), "init", "--data-dir", dir)
	if code != 0 {
		t.Fatalf("init exited %d: %s", code, errOut)
	}

	key := filepath.Join(dir, "node.key")
	st, err := os.Stat(key)
	if err != nil {
		t.Fatalf("init did not write %s: %v", key, err)
	}
	// The key must be 0600, and on a filesystem that cannot express it the node
	// has to say so rather than report a permission it does not have.
	if perm := st.Mode().Perm(); perm != p2p.KeyFileMode {
		if runtime.GOOS != "windows" {
			t.Fatalf("key file mode is %04o, want %04o: a node key is not world readable", perm, p2p.KeyFileMode)
		}
		if !strings.Contains(out, "readable by others") {
			t.Fatalf("a key file at mode %04o was reported without a warning:\n%s", perm, out)
		}
	}
	for _, name := range []string{"index.db", "peers.json", "cas"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("init did not create %s: %v", name, err)
		}
	}
	for _, want := range []string{"peer id", "author", "network", "index", "cas", "peers"} {
		if !strings.Contains(out, want) {
			t.Fatalf("init output does not report %s:\n%s", want, out)
		}
	}

	// init twice keeps the identity: the peer id a network already knows this
	// node by must not change because a command was re-run.
	code, out2, errOut := runCLI(context.Background(), "init", "--data-dir", dir)
	if code != 0 {
		t.Fatalf("second init exited %d: %s", code, errOut)
	}
	if !strings.Contains(out2, "already existed") {
		t.Fatalf("second init replaced the key instead of loading it:\n%s", out2)
	}
	if firstID, secondID := idLine(out), idLine(out2); firstID == "" || firstID != secondID {
		t.Fatalf("init changed the peer id from %q to %q", firstID, secondID)
	}
}

func TestStatusReportsIdentityPeersAndIndex(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	if code, _, errOut := runCLI(context.Background(), "init", "--data-dir", dir); code != 0 {
		t.Fatalf("init: %s", errOut)
	}

	book, err := p2p.OpenPeerBook(filepath.Join(dir, "peers.json"))
	if err != nil {
		t.Fatalf("opening the peer book: %v", err)
	}
	other, err := p2p.NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	raw := "/ip4/127.0.0.1/tcp/41001/p2p/" + other.ID.String()
	if _, err := book.AddMultiaddr(raw); err != nil {
		t.Fatalf("adding a peer to the book: %v", err)
	}
	if err := book.Save(); err != nil {
		t.Fatalf("saving the peer book: %v", err)
	}

	code, out, errOut := runCLI(context.Background(), "status", "--data-dir", dir)
	if code != 0 {
		t.Fatalf("status exited %d: %s", code, errOut)
	}
	for _, want := range []string{"peer id", "author", "0 events", "1 saved", other.ID.String(), "/ip4/127.0.0.1/tcp/41001/p2p/"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output is missing %q:\n%s", want, out)
		}
	}

	// status on a directory that was never initialised says how to initialise it
	// instead of reporting an empty node.
	code, _, errOut = runCLI(context.Background(), "status", "--data-dir", filepath.Join(t.TempDir(), "fresh"))
	if code == 0 {
		t.Fatal("status succeeded on a directory that holds no node key")
	}
	if !strings.Contains(errOut, "init") {
		t.Fatalf("status error does not point at init: %s", errOut)
	}
}

func TestStartRunsTwoNodesThatExchangePeers(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "A")
	dirB := filepath.Join(t.TempDir(), "B")
	for _, dir := range []string{dirA, dirB} {
		if code, _, errOut := runCLI(context.Background(), "init", "--data-dir", dir); code != 0 {
			t.Fatalf("init %s: %s", dir, errOut)
		}
	}

	addrA, addrB := tcpAddr(t), tcpAddr(t)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	var outA, errA syncBuffer
	var codeA int
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		codeA = run(ctxA, []string{"start", "--data-dir", dirA, "--listen", addrA}, &outA, &errA)
	}()

	// Wait for A to report its listen address: B dialling a node that is not up
	// yet would test the backoff path instead of this one.
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(outA.String(), "listen ") && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(outA.String(), "listen ") {
		t.Fatalf("A never reported a listen address:\n%s", outA.String())
	}

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	go func() {
		time.Sleep(2 * time.Second)
		cancelB()
	}()
	codeB, outB, errOutB := runCLI(ctxB, "start", "--data-dir", dirB, "--listen", addrB, "--peer", addrA+"/p2p/"+peerIDOf(t, dirA))
	if codeB != 0 {
		t.Fatalf("B exited %d: %s\n%s", codeB, errOutB, outB)
	}
	if !strings.Contains(outB, "peer ") {
		t.Fatalf("B did not report the peer it added:\n%s", outB)
	}

	cancelA()
	wg.Wait()
	if codeA != 0 {
		t.Fatalf("A exited %d: %s", codeA, errA.String())
	}

	// A saved address survives the run: the peer file is what makes a restarted
	// node reach the network again without being told who to call.
	bookB, err := p2p.OpenPeerBook(filepath.Join(dirB, "peers.json"))
	if err != nil {
		t.Fatalf("opening B's peer book: %v", err)
	}
	if bookB.Len() != 1 {
		t.Fatalf("B saved %d peers, want the 1 peer it was started with", bookB.Len())
	}
	wantA, err := peer.Decode(peerIDOf(t, dirA))
	if err != nil {
		t.Fatalf("decoding A's peer id: %v", err)
	}
	if info := bookB.Info(wantA); len(info.Addrs) == 0 {
		t.Fatalf("B's peer book does not hold A's address")
	}

	// status on B now reports the peer it learned about.
	code, out, errOut := runCLI(context.Background(), "status", "--data-dir", dirB)
	if code != 0 {
		t.Fatalf("status on B: %s", errOut)
	}
	if !strings.Contains(out, wantA.String()) {
		t.Fatalf("status on B does not list A (%s):\n%s", wantA, out)
	}
}

func TestStartKeepsAnUnreachablePeerAndStillRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	if code, _, errOut := runCLI(context.Background(), "init", "--data-dir", dir); code != 0 {
		t.Fatalf("init: %s", errOut)
	}
	deadID, err := p2p.NewIdentity()
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	// A peer address carries the peer id: without /p2p/<id> there is no peer to
	// dial, only a port.
	dead := fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", freePort(t), deadID.ID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(1500 * time.Millisecond)
		cancel()
	}()
	code, _, errOut := runCLI(ctx, "start", "--data-dir", dir, "--listen", tcpAddr(t), "--peer", dead)
	if code != 0 {
		t.Fatalf("a node died on an unreachable peer (exit %d): %s", code, errOut)
	}
	if !strings.Contains(errOut, "retried with backoff") {
		t.Fatalf("an unreachable peer was not reported as retried: %s", errOut)
	}
	book, err := p2p.OpenPeerBook(filepath.Join(dir, "peers.json"))
	if err != nil {
		t.Fatalf("opening the peer book: %v", err)
	}
	if book.Len() != 1 {
		t.Fatalf("the unreachable peer was not kept for a later attempt: %d saved", book.Len())
	}
}

func TestUnknownCommandAndNoCommand(t *testing.T) {
	code, _, errOut := runCLI(context.Background(), "teleport")
	if code != 2 {
		t.Fatalf("`abundance teleport` exited %d, want a usage exit 2", code)
	}
	if !strings.Contains(errOut, "unknown command") {
		t.Fatalf("unknown command reported: %s", errOut)
	}
	code, out, _ := runCLI(context.Background())
	if code != 2 {
		t.Fatalf("no command exited %d, want 2", code)
	}
	for _, want := range []string{"abundance init", "abundance start", "abundance status"} {
		if !strings.Contains(out, want) {
			t.Fatalf("usage does not list %s:\n%s", want, out)
		}
	}
}

// peerIDOf reads the peer id a node directory was initialised with.
func peerIDOf(t *testing.T, dir string) string {
	t.Helper()
	id, err := p2p.LoadIdentity(filepath.Join(dir, "node.key"))
	if err != nil {
		t.Fatalf("%s: reading the node key: %v", dir, err)
	}
	return id.ID.String()
}

func idLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "peer id") {
			return strings.TrimSpace(strings.SplitAfter(line, "peer id")[1])
		}
	}
	return ""
}
