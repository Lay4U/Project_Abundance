#!/usr/bin/env python3
"""CycloneDX 1.5 listing for the Python worker (R2-G dry-run). Standard library only.

The worker runtime (worker/abundance_worker) must import only the standard
library and itself. Any other top-level import makes this script fail, because
an empty dependency list would then be a false claim. Test code under
worker/tests is out of scope: it needs pytest, which CI pins separately.

Usage: worker_sbom.py <worker_dir> <out.json> <source_date_epoch>
"""

import ast
import datetime
import hashlib
import json
import pathlib
import sys

PACKAGE = "abundance_worker"


def runtime_files(worker: pathlib.Path) -> list[pathlib.Path]:
    pkg = worker / PACKAGE
    return sorted(p for p in pkg.rglob("*.py") if "__pycache__" not in p.parts)


def foreign_imports(path: pathlib.Path, allowed: set[str]) -> list[str]:
    tree = ast.parse(path.read_bytes(), filename=str(path))
    found = []
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            names = [alias.name for alias in node.names]
        elif isinstance(node, ast.ImportFrom) and node.level == 0:
            names = [node.module or ""]
        else:
            continue  # relative imports stay inside the package
        for name in names:
            top = name.split(".")[0]
            if top and top not in allowed:
                found.append(f"{path}:{node.lineno}: {name}")
    return found


def main(argv: list[str]) -> int:
    worker = pathlib.Path(argv[1])
    out = pathlib.Path(argv[2])
    epoch = int(argv[3])

    allowed = set(sys.stdlib_module_names) | {PACKAGE}
    files = runtime_files(worker)
    violations = [v for path in files for v in foreign_imports(path, allowed)]
    if violations:
        print("non-stdlib import in worker runtime; a dependency SBOM is required:", file=sys.stderr)
        print("\n".join(violations), file=sys.stderr)
        return 1

    components = []
    for path in files:
        rel = path.relative_to(worker).as_posix()
        digest = hashlib.sha256(path.read_bytes()).hexdigest()
        components.append({
            "type": "file",
            "bom-ref": rel,
            "name": rel,
            "hashes": [{"alg": "SHA-256", "content": digest}],
        })

    timestamp = datetime.datetime.fromtimestamp(epoch, datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
    bom = {
        "bomFormat": "CycloneDX",
        "specVersion": "1.5",
        "version": 1,
        "metadata": {
            "timestamp": timestamp,
            "component": {"type": "application", "bom-ref": "abundance-worker", "name": "abundance-worker"},
        },
        "components": components,
    }
    out.write_text(json.dumps(bom, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"worker SBOM: {len(files)} runtime files, 0 third-party dependencies -> {out}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
