// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/project-abundance/abundance/internal/p2p"
)

// settingsFileName holds the operator's standing policy for a node: the bootstrap
// list, whether it relays for others, and whether it archives artifacts. It is
// written by `relay enable` and `archive enable` and read by `start` and `status`.
// It holds no secrets.
const settingsFileName = "settings.json"

// gigabyte is the unit `archive enable --max-gb` counts in.
const gigabyte = 1 << 30

// settings is the on-disk policy. Zero values mean the feature is off.
type settings struct {
	Bootstrap    []string `json:"bootstrap,omitempty"`
	RelayStatic  []string `json:"relay_static,omitempty"`
	RelayService bool     `json:"relay_service,omitempty"`
	RelayMaxKbps int      `json:"relay_max_kbps,omitempty"`
	ArchiveMaxGB int      `json:"archive_max_gb,omitempty"`
}

// loadSettings reads the policy file. A missing file is the zero policy, because
// a node that was never configured for relaying or archiving is a valid node.
func loadSettings(path string) (settings, error) {
	var s settings
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return s, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("%s is not a settings file: %w", path, err)
	}
	return s, nil
}

// saveSettings writes the policy file.
func saveSettings(path string, s settings) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding settings: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// relayPolicy turns the saved settings into the node's relay configuration.
func (s settings) relayPolicy() p2p.RelayConfig {
	return p2p.RelayConfig{
		Service:      s.RelayService,
		MaxKbps:      s.RelayMaxKbps,
		StaticRelays: s.RelayStatic,
	}
}

// archiveBudget is the artifact byte budget, zero when archiving is off.
func (s settings) archiveBudget() int64 {
	return int64(s.ArchiveMaxGB) * gigabyte
}

// cmdRelay handles `abundance relay enable --max-kbps N`.
func cmdRelay(out, errOut io.Writer, args []string) int {
	if len(args) == 0 || args[0] != "enable" {
		fmt.Fprint(errOut, "usage: abundance relay enable [--data-dir DIR] --max-kbps N\n")
		return 2
	}
	fs := flag.NewFlagSet("relay enable", flag.ContinueOnError)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's settings")
	maxKbps := fs.Int("max-kbps", 0, "traffic budget for relayed connections, in kilobits per second (required)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *maxKbps <= 0 {
		return fail(errOut, errors.New("relay enable needs --max-kbps greater than zero: a relay with no budget is refused"))
	}
	path := filepath.Join(*dir, settingsFileName)
	s, err := loadSettings(path)
	if err != nil {
		return fail(errOut, err)
	}
	s.RelayService = true
	s.RelayMaxKbps = *maxKbps
	if err := saveSettings(path, s); err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "relay service enabled: %d kbps budget per relayed connection (%s)\n", *maxKbps, path)
	fmt.Fprintln(out, "takes effect on the next `abundance start`")
	return 0
}

// cmdArchive handles `abundance archive enable --max-gb N`.
func cmdArchive(out, errOut io.Writer, args []string) int {
	if len(args) == 0 || args[0] != "enable" {
		fmt.Fprint(errOut, "usage: abundance archive enable [--data-dir DIR] --max-gb N\n")
		return 2
	}
	fs := flag.NewFlagSet("archive enable", flag.ContinueOnError)
	dir := fs.String("data-dir", defaultDataDir(), "directory holding this node's settings")
	maxGB := fs.Int("max-gb", 0, "storage budget for pulled artifacts, in gigabytes (required)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *maxGB <= 0 {
		return fail(errOut, errors.New("archive enable needs --max-gb greater than zero"))
	}
	path := filepath.Join(*dir, settingsFileName)
	s, err := loadSettings(path)
	if err != nil {
		return fail(errOut, err)
	}
	s.ArchiveMaxGB = *maxGB
	if err := saveSettings(path, s); err != nil {
		return fail(errOut, err)
	}
	fmt.Fprintf(out, "archive enabled: up to %d GB of artifacts (%s)\n", *maxGB, path)
	fmt.Fprintln(out, "takes effect on the next `abundance start`")
	return 0
}
