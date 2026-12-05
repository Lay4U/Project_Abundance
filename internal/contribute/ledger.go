// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// LedgerFileName keeps local paid-spend totals per UTC day. It is node-local
// state, never an event, so a remote peer cannot reset it.
const LedgerFileName = "budget-ledger.json"

// StopFileName is written by `contribute stop` and read between tasks by a running `contribute start`.
const StopFileName = "contribute.stop"

// ledger is one day's spend. A new UTC day starts at zero.
type ledger struct {
	Day           string `json:"day"`
	SpentMicros   int64  `json:"spent_micros"`
	UnknownMicros int64  `json:"unknown_micros"`
}

func loadLedger(dir, day string) (ledger, error) {
	data, err := os.ReadFile(filepath.Join(dir, LedgerFileName))
	if errors.Is(err, os.ErrNotExist) {
		return ledger{Day: day}, nil
	}
	if err != nil {
		return ledger{}, fmt.Errorf("contribute: reading ledger: %w", err)
	}
	var l ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return ledger{}, fmt.Errorf("contribute: ledger is corrupt: %w", err)
	}
	if l.Day != day {
		return ledger{Day: day}, nil
	}
	return l, nil
}

func saveLedger(dir string, l ledger) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("contribute: encoding ledger: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, LedgerFileName), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("contribute: writing ledger: %w", err)
	}
	return nil
}

// RequestStop asks a running `contribute start` on dir to stop before its next task.
func RequestStop(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, StopFileName), []byte("stop\n"), 0o600); err != nil {
		return fmt.Errorf("contribute: writing stop request: %w", err)
	}
	return nil
}

func clearStop(dir string) error {
	err := os.Remove(filepath.Join(dir, StopFileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("contribute: clearing stale stop request: %w", err)
	}
	return nil
}

func stopRequested(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, StopFileName))
	return err == nil
}
