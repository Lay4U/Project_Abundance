# SPDX-License-Identifier: Apache-2.0
"""Budget reservation: reserve before a paid call, settle after it.

All money is integer micro-USD so no float rounding can hide spend. A
reservation is taken before the request is sent. If the outcome is not known
(timeout, connection lost after sending, response without usage data), the
full reservation stays counted as spent and is recorded as unknown. Nothing is
refunded on a guess, and nothing is retried.
"""

from __future__ import annotations

from dataclasses import dataclass


class BudgetExceeded(RuntimeError):
    """The reservation would push spend above the limit. Nothing was sent."""


@dataclass
class Reservation:
    amount_micros: int
    settled: bool = False


class Budget:
    def __init__(self, limit_micros: int, spent_micros: int = 0) -> None:
        if limit_micros < 0 or spent_micros < 0:
            raise ValueError("budget limit and prior spend must not be negative")
        self.limit_micros = limit_micros
        self.spent_micros = spent_micros  # settled spend, including earlier runs
        self.reserved_micros = 0  # taken, not yet settled
        self.unknown_micros = 0  # part of spent_micros whose outcome is unknown

    def remaining_micros(self) -> int:
        return self.limit_micros - self.spent_micros - self.reserved_micros

    def reserve(self, amount_micros: int) -> Reservation:
        if amount_micros < 0:
            raise ValueError("a reservation must not be negative")
        if amount_micros > self.remaining_micros():
            raise BudgetExceeded(
                f"reservation of {amount_micros} micro-USD exceeds remaining "
                f"{self.remaining_micros()} micro-USD"
            )
        self.reserved_micros += amount_micros
        return Reservation(amount_micros)

    def settle(self, reservation: Reservation, actual_micros: int | None) -> int:
        """Settle with the actual cost, or None when the outcome is unknown.

        An actual cost above the reservation is recorded in full, not clipped,
        so an overrun is visible instead of hidden.
        """
        if reservation.settled:
            raise RuntimeError("reservation was already settled")
        reservation.settled = True
        self.reserved_micros -= reservation.amount_micros
        if actual_micros is None:
            self.spent_micros += reservation.amount_micros
            self.unknown_micros += reservation.amount_micros
            return reservation.amount_micros
        if actual_micros < 0:
            raise ValueError("an actual cost must not be negative")
        self.spent_micros += actual_micros
        return actual_micros
