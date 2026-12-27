#!/usr/bin/env python3
"""Render Prometheus file_sd targets from KIKI YAML inventories."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Any

import yaml


def iter_hosts(node: Any, groups: tuple[str, ...] = ()):
    if not isinstance(node, dict):
        return
    for name, variables in (node.get("hosts") or {}).items():
        yield name, variables or {}, groups
    for group, child in (node.get("children") or {}).items():
        yield from iter_hosts(child, (*groups, str(group)))


def render(inventory_paths: list[Path]) -> list[dict[str, Any]]:
    rendered = []
    for inventory_path in inventory_paths:
        payload = yaml.safe_load(inventory_path.read_text(encoding="utf-8")) or {}
        inventory_name = inventory_path.parent.name
        all_vars = ((payload.get("all") or {}).get("vars") or {})
        for host, host_vars, groups in iter_hosts(payload.get("all") or {}):
            variables = {**all_vars, **host_vars}
            if variables.get("monitoring_enabled", True) is False:
                continue
            port = int(variables.get("node_exporter_port", 9100))
            address = str(variables.get("node_exporter_target") or variables.get("ansible_host") or host)
            rendered.append(
                {
                    "targets": [f"{address}:{port}"],
                    "labels": {
                        "inventory": inventory_name,
                        "node": str(host),
                        "groups": ",".join(groups),
                    },
                }
            )
    return rendered


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--inventory", action="append", required=True)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()

    inventory_paths = [Path(value).resolve() for value in args.inventory]
    output = Path(args.output).resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(
        json.dumps(render(inventory_paths), ensure_ascii=False, indent=2) + "\n",
        encoding="utf-8",
    )
    print(f"wrote Prometheus targets to {output}")


if __name__ == "__main__":
    main()
