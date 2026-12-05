// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
)

// TestStatusProbeReportsAvailability runs status against a saved peer that is a
// live node. The client's index references one artifact. When the peer holds a
// copy, status reports availability ok; when it does not, status reports
// availability insufficient, which is the A07 state.
func TestStatusProbeReportsAvailability(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		peerHas  bool
		wantText string
	}{
		{name: "peer holds a copy", peerHas: true, wantText: "availability ok"},
		{name: "no reachable holder", peerHas: false, wantText: "availability insufficient"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "client")
			if code, _, errOut := runCLI(ctx, "init", "--data-dir", dir); code != 0 {
				t.Fatalf("init: %s", errOut)
			}
			client := openTestIndex(t, dir)
			data := []byte("artifact the client references")
			hash, err := client.PutArtifact(ctx, data)
			if err != nil {
				t.Fatalf("client PutArtifact: %v", err)
			}
			_ = client.Close()

			seedDir := t.TempDir()
			seedIndex := openTestIndex(t, seedDir)
			defer func() { _ = seedIndex.Close() }()
			if tc.peerHas {
				if _, err := seedIndex.PutArtifact(ctx, data); err != nil {
					t.Fatalf("seed PutArtifact: %v", err)
				}
			}
			seed, err := p2p.NewNode(ctx, p2p.Config{
				Index:            seedIndex,
				ListenAddrs:      []string{"/ip4/127.0.0.1/tcp/0"},
				DisablePubSub:    true,
				DisableReconnect: true,
			})
			if err != nil {
				t.Fatalf("seed NewNode: %v", err)
			}
			defer func() { _ = seed.Close() }()

			book, err := p2p.OpenPeerBook(filepath.Join(dir, peerFileName))
			if err != nil {
				t.Fatalf("opening the peer book: %v", err)
			}
			if _, err := book.AddMultiaddr(seed.Addrs()[0]); err != nil {
				t.Fatalf("adding the seed: %v", err)
			}
			if err := book.Save(); err != nil {
				t.Fatalf("saving the peer book: %v", err)
			}

			code, out, errOut := runCLI(ctx, "status", "--data-dir", dir)
			if code != 0 {
				t.Fatalf("status: %s", errOut)
			}
			if !strings.Contains(out, tc.wantText) {
				t.Fatalf("status lacks %q (artifact %s):\n%s", tc.wantText, hash[:12], out)
			}
		})
	}
}

// openTestIndex opens the index and CAS of a node directory.
func openTestIndex(t *testing.T, dir string) *store.Index {
	t.Helper()
	cas, err := store.NewCAS(filepath.Join(dir, casName))
	if err != nil {
		t.Fatalf("NewCAS: %v", err)
	}
	index, err := store.OpenIndex(context.Background(), filepath.Join(dir, indexName), cas)
	if err != nil {
		t.Fatalf("OpenIndex: %v", err)
	}
	return index
}
