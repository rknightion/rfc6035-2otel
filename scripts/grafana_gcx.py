"""Shared gcx subprocess and rule-list boundary for Grafana scripts."""

from __future__ import annotations

import argparse
import json
import subprocess
from collections.abc import Iterable, Iterator
from typing import Any

RULE_COLLECTIONS = {
    "AlertRule": "alertrules.v0alpha1.rules.alerting.grafana.app",
    "RecordingRule": "recordingrules.v0alpha1.rules.alerting.grafana.app",
}
FOLDER_KEY = "grafana.app/folder"


def gcx_command(args: argparse.Namespace, *parts: str) -> list[str]:
    """Build a gcx invocation using the selected executable and context."""
    return [args.gcx, *parts, "--context", args.context]


def gcx_json(args: argparse.Namespace, *parts: str) -> Any:
    """Read JSON from gcx, leaving response shape checks to the caller."""
    completed = subprocess.run(
        gcx_command(args, *parts, "-o", "json"),
        check=True,
        text=True,
        stdout=subprocess.PIPE,
    )
    return json.loads(completed.stdout)


def list_rules(args: argparse.Namespace) -> list[dict[str, Any]]:
    """Fetch both rule kinds, accepting a bare list or a collection object."""
    document = gcx_json(args, "resources", "get", *RULE_COLLECTIONS.values(), "--limit", "0")
    items = document.get("items") if isinstance(document, dict) else document
    if isinstance(items, list):
        return [item for item in items if isinstance(item, dict)]
    raise ValueError("gcx list output did not contain a resource list")


def folder_uid(resource: dict[str, Any]) -> str | None:
    """Return the rule folder, preferring its canonical annotation."""
    metadata = resource.get("metadata", {})
    return metadata.get("annotations", {}).get(FOLDER_KEY) or metadata.get("labels", {}).get(
        FOLDER_KEY
    )


def rules_in_folder(
    resources: Iterable[dict[str, Any]], target_folder_uid: str
) -> Iterator[tuple[tuple[str, str], dict[str, Any]]]:
    """Yield each rule's kind and name with its resource in the target folder."""
    for resource in resources:
        kind = resource.get("kind")
        name = resource.get("metadata", {}).get("name")
        if (
            kind in RULE_COLLECTIONS
            and isinstance(name, str)
            and folder_uid(resource) == target_folder_uid
        ):
            yield (kind, name), resource
