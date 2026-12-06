// Command seed publishes one campaign into a stopped node's data directory.
//
// The abundance CLI cannot create events yet, so the netns lab
// (scripts/netns/lab.sh) uses this helper to make a founder's campaign. It uses
// the same calls as seedCampaign in tests/netlab/harness_test.go. The node must
// not be running: the index is opened for writing here.
//
// usage: seed -data-dir DIR -title TITLE
// stdout: the campaign id on one line.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/project-abundance/abundance/internal/contribute"
	"github.com/project-abundance/abundance/internal/p2p"
	"github.com/project-abundance/abundance/internal/store"
	"github.com/project-abundance/abundance/protocol"
)

// File names inside a node data directory, as written by `abundance init`.
const (
	keyFile   = "node.key"
	indexFile = "index.db"
	casDir    = "cas"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	dir := fs.String("data-dir", "", "node data directory (must exist and not be running)")
	title := fs.String("title", "", "campaign title; also used in the manifest and dataset")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *title == "" {
		return fmt.Errorf("-data-dir and -title are required")
	}
	ctx := context.Background()
	cas, err := store.NewCAS(filepath.Join(*dir, casDir))
	if err != nil {
		return fmt.Errorf("cas: %w", err)
	}
	index, err := store.OpenIndex(ctx, filepath.Join(*dir, indexFile), cas)
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	defer func() { _ = index.Close() }()
	id, err := p2p.LoadIdentity(filepath.Join(*dir, keyFile))
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	node := &contribute.Node{Index: index, Signer: id, DataDir: *dir, NetworkID: protocol.DefaultNetworkID}
	campaignID, _, err := contribute.PublishCampaign(ctx, node, contribute.CampaignSpec{
		Title:          *title,
		Manifest:       []byte(fmt.Sprintf(`{"title":%q,"lab":"R2-E"}`, *title)),
		Dataset:        []byte(fmt.Sprintf("dataset for %s\n", *title)),
		Adapter:        "none",
		TaskName:       "task-" + *title,
		MaxRuntimeSecs: 60,
	})
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	fmt.Println(campaignID)
	return nil
}
