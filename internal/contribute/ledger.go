// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// LedgerFileName keeps local paid-spend totals and open reservations. It is
// node-local state, never an event, so a remote peer cannot reset it.
const LedgerFileName = "budget-ledger.json"

// StopFileName is written by `contribute stop` and read by a running `contribute start`.
const StopFileName = "contribute.stop"

const (
	ledgerLockName  = "budget-ledger.lock"
	ledgerLockWait  = 10 * time.Second
	ledgerLockStale = 30 * time.Second // a lock held this long belongs to a crashed process
	ledgerLockPoll  = 5 * time.Millisecond
	ledgerDayLayout = "2006-01-02"
)

var (
	// ErrBudgetExceeded means a reservation would push today's paid spend above the cap.
	ErrBudgetExceeded = errors.New("contribute: daily paid budget would be exceeded")
	// ErrDuplicateAttempt means a reservation names an attempt this ledger already holds or settled.
	ErrDuplicateAttempt = errors.New("contribute: attempt is already reserved or settled")
)

// reservation is worst-case budget held for one run before its call is made.
// It stays open until settled. One that outlives its expiry belongs to a run
// that died, and is settled as unknown: the spend may have happened.
type reservation struct {
	AttemptID string    `json:"attempt_id"`
	Micros    int64     `json:"micros"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ledger is the paid-spend record. Spent includes unknown. Unknown is never
// counted as zero: an outcome that cannot be read is charged at its reservation.
type ledger struct {
	Day           string        `json:"day"`
	SpentMicros   int64         `json:"spent_micros"`
	UnknownMicros int64         `json:"unknown_micros"`
	Open          []reservation `json:"open_reservations"`
	Settled       []string      `json:"settled_attempts"`
}

func (l ledger) reservedMicros() int64 {
	var sum int64
	for _, r := range l.Open {
		sum += r.Micros
	}
	return sum
}

// withLedger runs fn on the ledger under an exclusive lock file, then saves it.
// Concurrent `contribute` processes on one data directory therefore see each
// other's reservations. A new UTC day starts with zero spend, but open
// reservations carry over, so a run that crosses midnight still counts.
func withLedger(dir string, now time.Time, fn func(l *ledger) error) error {
	unlock, err := acquireLedgerLock(dir)
	if err != nil {
		return err
	}
	defer unlock()

	l, err := readLedger(dir)
	if err != nil {
		return err
	}
	today := now.UTC().Format(ledgerDayLayout)
	if l.Day != today {
		l.Day, l.SpentMicros, l.UnknownMicros, l.Settled = today, 0, 0, nil
	}
	expireReservations(&l, now)
	if err := fn(&l); err != nil {
		return err
	}
	return saveLedger(dir, l)
}

// readLedger loads the file. A missing file is an empty ledger.
func readLedger(dir string) (ledger, error) {
	data, err := os.ReadFile(filepath.Join(dir, LedgerFileName))
	if errors.Is(err, os.ErrNotExist) {
		return ledger{}, nil
	}
	if err != nil {
		return ledger{}, fmt.Errorf("contribute: reading ledger: %w", err)
	}
	var l ledger
	if err := json.Unmarshal(data, &l); err != nil {
		return ledger{}, fmt.Errorf("contribute: ledger is corrupt: %w", err)
	}
	return l, nil
}

// expireReservations settles abandoned reservations as unknown, at full value.
func expireReservations(l *ledger, now time.Time) {
	kept := l.Open[:0]
	for _, r := range l.Open {
		if now.Before(r.ExpiresAt) {
			kept = append(kept, r)
			continue
		}
		l.SpentMicros += r.Micros
		l.UnknownMicros += r.Micros
		l.Settled = append(l.Settled, r.AttemptID)
	}
	l.Open = kept
}

// reserveSpend takes worst-case budget for one attempt if it fits under the
// daily cap. It returns today's spend as it was before the reservation.
func reserveSpend(dir string, now time.Time, attemptID string, micros, dailyCapMicros int64, expires time.Time) (int64, error) {
	var before int64
	err := withLedger(dir, now, func(l *ledger) error {
		if slices.Contains(l.Settled, attemptID) || hasOpen(l, attemptID) {
			return ErrDuplicateAttempt
		}
		remaining := dailyCapMicros - l.SpentMicros - l.reservedMicros()
		if micros > remaining {
			return fmt.Errorf("%w: need %d micro-USD, %d remain today", ErrBudgetExceeded, micros, max(remaining, 0))
		}
		before = l.SpentMicros
		l.Open = append(l.Open, reservation{AttemptID: attemptID, Micros: micros, ExpiresAt: expires})
		return nil
	})
	return before, err
}

// settleSpend closes one reservation with the spend the run actually produced.
// spent includes unknown; unknown is the part whose outcome cannot be read.
// Settling an attempt that is already settled does nothing.
func settleSpend(dir string, now time.Time, attemptID string, spent, unknown int64) error {
	return withLedger(dir, now, func(l *ledger) error {
		i := slices.IndexFunc(l.Open, func(r reservation) bool { return r.AttemptID == attemptID })
		if i < 0 {
			return nil
		}
		l.Open = slices.Delete(l.Open, i, i+1)
		l.SpentMicros += spent
		l.UnknownMicros += unknown
		l.Settled = append(l.Settled, attemptID)
		return nil
	})
}

func hasOpen(l *ledger, attemptID string) bool {
	return slices.ContainsFunc(l.Open, func(r reservation) bool { return r.AttemptID == attemptID })
}

func saveLedger(dir string, l ledger) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("contribute: encoding ledger: %w", err)
	}
	path := filepath.Join(dir, LedgerFileName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("contribute: writing ledger: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("contribute: replacing ledger: %w", err)
	}
	return nil
}

// acquireLedgerLock creates the lock file exclusively. A lock older than
// ledgerLockStale is taken over: the ledger is held for milliseconds, so an
// old lock means a crashed holder.
func acquireLedgerLock(dir string) (func(), error) {
	path := filepath.Join(dir, ledgerLockName)
	deadline := time.Now().Add(ledgerLockWait)
	var seen time.Time // modification time of the lock file this waiter last saw
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if errors.Is(err, os.ErrExist) {
			if fi, statErr := os.Stat(path); statErr == nil {
				// A new holder means the queue is moving. The wait budget bounds a stuck
				// holder, so it restarts whenever the lock changes hands.
				if !fi.ModTime().Equal(seen) {
					seen = fi.ModTime()
					deadline = time.Now().Add(ledgerLockWait)
				}
				if time.Since(fi.ModTime()) > ledgerLockStale {
					_ = os.Remove(path)
					continue
				}
			}
		}
		// On Windows a create can fail with "access denied" while another process is
		// deleting the lock file, so every failure is retried until the deadline.
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("contribute: ledger is locked by another process (%s): %w", path, err)
		}
		time.Sleep(ledgerLockPoll)
	}
}

// RequestStop writes the stop request. A running `contribute start` on dir
// cancels its current worker; a start that begins later reports the request.
func RequestStop(dir string) error {
	if err := os.WriteFile(filepath.Join(dir, StopFileName), []byte("stop\n"), 0o600); err != nil {
		return fmt.Errorf("contribute: writing stop request: %w", err)
	}
	return nil
}

// consumeStop removes a stop request once the run that acted on it has ended.
func consumeStop(dir string) error {
	err := os.Remove(filepath.Join(dir, StopFileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("contribute: consuming stop request: %w", err)
	}
	return nil
}

func stopRequested(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, StopFileName))
	return err == nil
}
