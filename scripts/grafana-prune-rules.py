"""Prune stale Grafana alert and recording rules from one resolved folder."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from collections.abc import Iterable
from pathlib import Path
from typing import Any

from grafana_gcx import RULE_COLLECTIONS, folder_uid, gcx_command, list_rules


def stale_resource_names(
    resources: Iterable[dict[str, Any]],
    expected_resources: set[tuple[str, str]],
    target_folder_uid: str,
) -> list[tuple[str, str]]:
    """Select only stale AlertRule/RecordingRule identities in the target folder."""
    if not expected_resources:
        raise ValueError("expected rule names must not be empty")

    stale: list[tuple[str, str]] = []
    for resource in resources:
        kind = resource.get("kind")
        name = resource.get("metadata", {}).get("name")
        if (
            kind in RULE_COLLECTIONS
            and isinstance(name, str)
            and folder_uid(resource) == target_folder_uid
            and (kind, name) not in expected_resources
        ):
            stale.append((kind, name))
    return sorted(stale)


def expected_rule_resources(path: Path) -> set[tuple[str, str]]:
    """Parse non-empty ``AlertRule/name`` or ``RecordingRule/name`` keep lines."""
    expected: set[tuple[str, str]] = set()
    for line_number, raw_line in enumerate(path.read_text().splitlines(), start=1):
        line = raw_line.strip()
        if not line:
            continue
        kind, separator, name = line.partition("/")
        if not separator or kind not in RULE_COLLECTIONS or not name or "/" in name:
            raise ValueError(
                f"expected rule identities must use AlertRule/name or RecordingRule/name (line {line_number})"
            )
        expected.add((kind, name))
    if not expected:
        raise ValueError("expected rule identities must not be empty")
    return expected


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--expected-names", type=Path, required=True)
    parser.add_argument("--folder-uid", required=True)
    parser.add_argument("--context", required=True)
    parser.add_argument("--gcx", default="gcx")
    parser.add_argument("--dry-run", action="store_true")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    try:
        expected = expected_rule_resources(args.expected_names)
        stale = stale_resource_names(list_rules(args), expected, args.folder_uid)
        for kind, name in stale:
            target = f"{RULE_COLLECTIONS[kind]}/{name}"
            if args.dry_run:
                print(f"would delete {kind}/{name}")
            else:
                subprocess.run(gcx_command(args, "resources", "delete", target), check=True)
                print(f"deleted {kind}/{name}")
    except (OSError, subprocess.CalledProcessError, json.JSONDecodeError, ValueError) as error:
        print(f"grafana rule pruning failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
