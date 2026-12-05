# SPDX-License-Identifier: Apache-2.0
import pytest

from abundance_worker.scrub import OutboundBlocked, check_outbound


@pytest.mark.parametrize(
    "value,kind",
    [
        ("key sk-abcdefghijklmnopqrstuvwx1234", "api_key"),
        ("AKIAABCDEFGHIJKLMNOP", "api_key"),
        ("Authorization: Bearer abcdefghijklmnop1234", "bearer_token"),
        ("contact jane.doe@example.org today", "email"),
        ("call 010-1234-5678 now", "phone"),
        ("call +82-10-1234-5678 now", "phone"),
        ("see https://user:hunter2pass@example.org/x", "url_credentials"),
        ("fetch https://example.org/v1?api_key=abc123def456&page=2", "url_secret_query"),
    ],
)
def test_secret_and_personal_patterns_block(value, kind):
    with pytest.raises(OutboundBlocked) as info:
        check_outbound({"items": [{"predicted": value}]})
    assert info.value.kind == kind


def test_literal_secret_value_blocks_even_without_a_pattern():
    with pytest.raises(OutboundBlocked) as info:
        check_outbound({"x": "my-local-token-value"}, secrets=["my-local-token-value"])
    assert info.value.kind == "secret_value"


def test_keys_are_checked_too():
    with pytest.raises(OutboundBlocked):
        check_outbound({"ops@example.com": 1})


def test_hex_digests_and_plain_numbers_pass():
    digest = "a" * 10 + "123456789" + "b" * 10 + "0" * 20
    check_outbound({"dataset_sha256": digest, "score_ppm": 500000, "total": 20})


def test_clean_nested_result_passes():
    check_outbound({"status": "succeeded", "items": [{"id": "q01", "predicted": "Paris"}]})
