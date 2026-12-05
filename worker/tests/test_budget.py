# SPDX-License-Identifier: Apache-2.0
import pytest

from abundance_worker.budget import Budget, BudgetExceeded


def test_reserve_then_settle_with_actual_cost():
    budget = Budget(limit_micros=1_000)
    res = budget.reserve(400)
    assert budget.remaining_micros() == 600
    assert budget.settle(res, 150) == 150
    assert budget.spent_micros == 150
    assert budget.reserved_micros == 0
    assert budget.remaining_micros() == 850


def test_reservation_over_remaining_raises_and_spends_nothing():
    budget = Budget(limit_micros=100)
    with pytest.raises(BudgetExceeded):
        budget.reserve(101)
    assert budget.spent_micros == 0
    assert budget.reserved_micros == 0


def test_unknown_outcome_keeps_reservation_as_spent_and_never_refunds():
    budget = Budget(limit_micros=500)
    res = budget.reserve(200)
    assert budget.settle(res, None) == 200
    assert budget.spent_micros == 200
    assert budget.unknown_micros == 200
    assert budget.remaining_micros() == 300


def test_overrun_is_recorded_not_clipped():
    budget = Budget(limit_micros=500)
    res = budget.reserve(100)
    budget.settle(res, 180)
    assert budget.spent_micros == 180


def test_prior_spend_counts_against_the_limit():
    budget = Budget(limit_micros=300, spent_micros=250)
    with pytest.raises(BudgetExceeded):
        budget.reserve(51)
    budget.reserve(50)


def test_a_reservation_settles_only_once():
    budget = Budget(limit_micros=100)
    res = budget.reserve(10)
    budget.settle(res, 0)
    with pytest.raises(RuntimeError):
        budget.settle(res, 0)


def test_negative_values_are_rejected():
    with pytest.raises(ValueError):
        Budget(limit_micros=-1)
    budget = Budget(limit_micros=10)
    with pytest.raises(ValueError):
        budget.reserve(-1)
    res = budget.reserve(5)
    with pytest.raises(ValueError):
        budget.settle(res, -1)
