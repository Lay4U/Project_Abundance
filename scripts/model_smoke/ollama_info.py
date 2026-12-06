# SPDX-License-Identifier: Apache-2.0
"""Record the Ollama server version, the pulled model's digest and its licence.

Talks only to the loopback URL given with --url. Stdlib only.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
import urllib.request
from pathlib import Path

TIMEOUT_S = 30


def get_json(url: str) -> dict:
    with urllib.request.urlopen(url, timeout=TIMEOUT_S) as resp:
        return json.loads(resp.read().decode("utf-8"))


def post_json(url: str, body: dict) -> dict:
    req = urllib.request.Request(
        url,
        data=json.dumps(body).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=TIMEOUT_S) as resp:
        return json.loads(resp.read().decode("utf-8"))


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", required=True)
    parser.add_argument("--model", required=True)
    parser.add_argument("--out", required=True, type=Path)
    args = parser.parse_args(argv)

    base = args.url.rstrip("/")
    if not base.startswith("http://127.0.0.1:"):
        raise SystemExit("ollama_info: only a 127.0.0.1 URL is accepted")

    version = get_json(f"{base}/api/version").get("version")
    tags = get_json(f"{base}/api/tags").get("models", [])
    entry = next(
        (
            m
            for m in tags
            if m.get("name") == args.model or m.get("model") == args.model
        ),
        None,
    )
    if entry is None:
        raise SystemExit(f"ollama_info: model {args.model!r} is not pulled")
    show = post_json(f"{base}/api/show", {"model": args.model})
    license_text = show.get("license", "")
    doc = {
        "ollama_version": version,
        "model": args.model,
        "model_digest": entry.get("digest"),
        "model_size_bytes": entry.get("size"),
        "license_sha256": hashlib.sha256(license_text.encode("utf-8")).hexdigest(),
        "license_first_line": license_text.strip().splitlines()[0]
        if license_text.strip()
        else None,
    }
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(
        json.dumps(doc, indent=2, sort_keys=True) + "\n", encoding="utf-8"
    )
    print(
        f"ollama: version {version}, model {args.model}, digest {doc['model_digest']}",
        file=sys.stdout,
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
