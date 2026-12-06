// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestStartTelemetryFlagWritesJSONLines starts two nodes through the binary's
// entry point. Node B dials node A, so A records a connection stage line, and
// that line must land in the file named by --telemetry.
func TestStartTelemetryFlagWritesJSONLines(t *testing.T) {
	dirA := filepath.Join(t.TempDir(), "A")
	dirB := filepath.Join(t.TempDir(), "B")
	for _, dir := range []string{dirA, dirB} {
		if code, _, errOut := runCLI(context.Background(), "init", "--data-dir", dir); code != 0 {
			t.Fatalf("init %s: %s", dir, errOut)
		}
	}
	telemetryA := filepath.Join(t.TempDir(), "telemetry-A.jsonl")
	addrA := tcpAddr(t)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	var outA, errA syncBuffer
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		run(ctxA, []string{"start", "--data-dir", dirA, "--listen", addrA, "--telemetry", telemetryA}, &outA, &errA)
	}()
	defer wg.Wait()
	defer cancelA()
	waitForOutput(t, &outA, "listen ")

	ctxB, cancelB := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelB()
	if code, _, errOut := runCLI(ctxB, "start", "--data-dir", dirB, "--listen", tcpAddr(t), "--peer", addrA+"/p2p/"+peerIDOf(t, dirA)); code != 0 {
		t.Fatalf("B exited %d: %s", code, errOut)
	}

	waitForFile(t, telemetryA, `"stage":"connection"`)
	cancelA()
	wg.Wait()

	data, err := os.ReadFile(telemetryA)
	if err != nil {
		t.Fatalf("reading telemetry file: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			t.Fatalf("telemetry line is not a JSON object: %q", line)
		}
	}
}

// TestStartTelemetryAndPrivateRelayFlagsAreOffByDefault checks the default
// state: no telemetry file is created, and the lab-only relay flag prints
// its warning only when it is given.
func TestStartTelemetryAndPrivateRelayFlagsAreOffByDefault(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "node")
	if code, _, errOut := runCLI(context.Background(), "init", "--data-dir", dir); code != 0 {
		t.Fatalf("init: %s", errOut)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _, errOut := runCLI(ctx, "start", "--data-dir", dir, "--listen", tcpAddr(t))
	if strings.Contains(errOut, "lab-only") {
		t.Fatalf("the lab warning printed without the flag:\n%s", errOut)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "*telemetry*"))
	if len(matches) != 0 {
		t.Fatalf("telemetry file created without --telemetry: %v", matches)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel2()
	_, _, errOut = runCLI(ctx2, "start", "--data-dir", dir, "--listen", tcpAddr(t), "--allow-private-relay-addrs")
	if !strings.Contains(errOut, "lab-only") {
		t.Fatalf("--allow-private-relay-addrs printed no lab-only warning:\n%s", errOut)
	}
}

func waitForOutput(t *testing.T, b *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(b.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("never saw %q in output:\n%s", want, b.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitForFile(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never contained %s; contents:\n%s", path, want, data)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
