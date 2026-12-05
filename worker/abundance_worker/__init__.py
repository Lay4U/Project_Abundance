# SPDX-License-Identifier: Apache-2.0
"""abundance_worker: the Python side of a contribution (stdlib only).

Runs one approved executor over one dataset with one adapter and writes a
result file. The Go side owns consent, budgets across runs, signing and events.
"""

__version__ = "0.1.0"
