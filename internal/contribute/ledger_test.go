// SPDX-License-Identifier: Apache-2.0

package contribute

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

var ledgerDay1 = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

// Concurrent runs on one data directory share the cap: 25 reservations of 100 against 1000 grant exactly 10.
func TestLedgerCapHoldsAcrossConcurrentReservations(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	granted := 0
	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := reserveSpend(dir, ledgerDay1, fmt.Sprintf("attempt-%02d", i), 100, 1000, ledgerDay1.Add(time.Hour))
			switch {
			case err == nil:
				mu.Lock()
				granted++
				mu.Unlock()
			case errors.Is(err, ErrBudgetExceeded):
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if granted != 10 {
		t.Fatalf("granted %d reservations, want exactly 10 under a 1000 cap", granted)
	}
	l, err := readLedger(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.reservedMicros() != 1000 {
		t.Fatalf("open reservations total %d, want 1000", l.reservedMicros())
	}
}

func TestLedgerRefusesDuplicateAttemptAndSettlesOnce(t *testing.T) {
	dir := t.TempDir()
	if _, err := reserveSpend(dir, ledgerDay1, "a1", 300, 1000, ledgerDay1.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveSpend(dir, ledgerDay1, "a1", 300, 1000, ledgerDay1.Add(time.Hour)); !errors.Is(err, ErrDuplicateAttempt) {
		t.Fatalf("duplicate reservation: err = %v", err)
	}
	if err := settleSpend(dir, ledgerDay1, "a1", 120, 0); err != nil {
		t.Fatal(err)
	}
	// A repeated settle must not charge again.
	if err := settleSpend(dir, ledgerDay1, "a1", 120, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveSpend(dir, ledgerDay1, "a1", 10, 1000, ledgerDay1.Add(time.Hour)); !errors.Is(err, ErrDuplicateAttempt) {
		t.Fatalf("reusing a settled attempt: err = %v", err)
	}
	l, _ := readLedger(dir)
	if l.SpentMicros != 120 || len(l.Open) != 0 {
		t.Fatalf("ledger = %+v, want spent 120 and nothing open", l)
	}
}

// An unknown outcome is charged at its full reservation and counted as unknown, never as zero.
func TestUnknownOutcomeIsNeverRecordedAsZero(t *testing.T) {
	dir := t.TempDir()
	if _, err := reserveSpend(dir, ledgerDay1, "u1", 500, 1000, ledgerDay1.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := settleSpend(dir, ledgerDay1, "u1", 500, 500); err != nil {
		t.Fatal(err)
	}
	l, _ := readLedger(dir)
	if l.SpentMicros != 500 || l.UnknownMicros != 500 {
		t.Fatalf("ledger = %+v, want spent 500 unknown 500", l)
	}
}

// A new UTC day starts at zero spend. A reservation still open from the previous day keeps counting.
func TestDayRolloverResetsSpendButKeepsOpenReservations(t *testing.T) {
	dir := t.TempDir()
	day1 := ledgerDay1
	day2 := time.Date(2026, 12, 6, 0, 30, 0, 0, time.UTC)
	if _, err := reserveSpend(dir, day1, "d1", 100, 1000, day1.Add(36*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := settleSpend(dir, day1, "d1", 40, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := reserveSpend(dir, day1, "open", 300, 1000, day1.Add(36*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := withLedger(dir, day2, func(*ledger) error { return nil }); err != nil {
		t.Fatal(err)
	}
	l, _ := readLedger(dir)
	if l.Day != "2026-12-06" || l.SpentMicros != 0 || l.UnknownMicros != 0 {
		t.Fatalf("after rollover ledger = %+v, want zero spend on the new day", l)
	}
	if l.reservedMicros() != 300 {
		t.Fatalf("open reservation dropped at rollover: %+v", l.Open)
	}
	// Day two has the full cap minus the carried reservation.
	if _, err := reserveSpend(dir, day2, "d2-fits", 700, 1000, day2.Add(time.Hour)); err != nil {
		t.Fatalf("700 should fit after rollover: %v", err)
	}
	if _, err := reserveSpend(dir, day2, "d2-too-big", 1, 1000, day2.Add(time.Hour)); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("cap must still hold across the rollover: %v", err)
	}
}

// A reservation whose run died is settled as unknown at its full value once it expires.
func TestAbandonedReservationSettlesAsUnknownAfterExpiry(t *testing.T) {
	dir := t.TempDir()
	if _, err := reserveSpend(dir, ledgerDay1, "dead", 400, 1000, ledgerDay1.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	later := ledgerDay1.Add(2 * time.Minute)
	if err := withLedger(dir, later, func(*ledger) error { return nil }); err != nil {
		t.Fatal(err)
	}
	l, _ := readLedger(dir)
	if len(l.Open) != 0 || l.SpentMicros != 400 || l.UnknownMicros != 400 {
		t.Fatalf("ledger = %+v, want abandoned 400 settled unknown", l)
	}
}

// A lock that changes hands is a queue that is moving, not a stuck holder. Here
// the lock is handed over every 200 ms for longer than ledgerLockWait in total,
// then released; the waiter must get it once the handoffs stop.
func TestLedgerLockWaitFollowsAMovingQueue(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, ledgerLockName)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		end := time.Now().Add(ledgerLockWait + time.Second)
		for time.Now().Before(end) {
			time.Sleep(200 * time.Millisecond)
			// A new holder takes the lock: a new file with a new modification time.
			_ = os.WriteFile(lock, nil, 0o600)
		}
		_ = os.Remove(lock)
	}()
	unlock, err := acquireLedgerLock(dir)
	wg.Wait()
	if err != nil {
		t.Fatalf("waiter timed out behind a queue that kept moving: %v", err)
	}
	unlock()
}

// A lock file left by a crashed process (older than the stale limit) is taken over.
func TestStaleLedgerLockIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, ledgerLockName)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireLedgerLock(dir)
	if err != nil {
		t.Fatalf("stale lock not taken over: %v", err)
	}
	unlock()
}
