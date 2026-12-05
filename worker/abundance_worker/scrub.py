# SPDX-License-Identifier: Apache-2.0
"""Outbound scrubber (DEVELOPMENT.md section 9, acceptance test A08).

A result leaves the worker only if no string in it looks like an API key,
bearer token, e-mail address or phone number, and none of it contains the
literal value of a secret the worker was given. Matches block the result. They
are not silently rewritten, because a rewritten result would no longer be the
one that was computed.
"""

from __future__ import annotations

import re
from typing import Iterable

# Phone and key-shaped patterns are anchored so a hex digest (letters mixed in)
# is not mistaken for a phone number.
_PATTERNS: list[tuple[str, re.Pattern[str]]] = [
    ("api_key", re.compile(r"sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{16,}")),
    ("api_key", re.compile(r"AKIA[0-9A-Z]{16}")),
    ("bearer_token", re.compile(r"(?i)bearer\s+[A-Za-z0-9._~+/\-]{16,}")),
    ("url_credentials", re.compile(r"://[^/\s:@]+:[^@\s/]+@")),
    ("url_secret_query", re.compile(r"(?i)[?&](?:api[_-]?key|key|token|access_token|secret)=[^&\s\"']+")),
    ("email", re.compile(r"[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}")),
    (
        "phone",
        re.compile(
            r"(?<![A-Za-z0-9])(?:\+?\d{1,3}[ .\-]?)?(?:\(\d{2,4}\)|\d{2,4})"
            r"[ .\-]?\d{3,4}[ .\-]?\d{4}(?![A-Za-z0-9])"
        ),
    ),
]


class OutboundBlocked(ValueError):
    """A string in an outbound result matched a blocked pattern."""

    def __init__(self, kind: str, where: str) -> None:
        super().__init__(f"outbound result blocked: {kind} found at {where}")
        self.kind = kind
        self.where = where


def check_text(text: str, where: str, secrets: Iterable[str] = ()) -> None:
    for kind, pattern in _PATTERNS:
        if pattern.search(text):
            raise OutboundBlocked(kind, where)
    for secret in secrets:
        if secret and secret in text:
            raise OutboundBlocked("secret_value", where)


def check_outbound(obj: object, secrets: Iterable[str] = (), where: str = "$") -> None:
    """Walk a JSON-like value; keys and string values are both checked."""
    secret_list = [s for s in secrets if s]
    if isinstance(obj, dict):
        for key, value in obj.items():
            check_text(str(key), f"{where}.<key>", secret_list)
            check_outbound(value, secret_list, f"{where}.{key}")
    elif isinstance(obj, list):
        for index, value in enumerate(obj):
            check_outbound(value, secret_list, f"{where}[{index}]")
    elif isinstance(obj, str):
        check_text(obj, where, secret_list)
