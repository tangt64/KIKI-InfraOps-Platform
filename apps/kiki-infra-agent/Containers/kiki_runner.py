#!/usr/bin/env python3
# -*- coding: utf-8 -*-

import os
import shutil
import subprocess
import tempfile
from pathlib import Path
from typing import Dict, List, Optional

try:
    import yaml  # type: ignore
except ImportError:  # pragma: no cover - container image installs pyyaml
    yaml = None


ALLOWED_ANSIBLE_MODES = {"syntax", "check", "apply"}


class RunnerError(RuntimeError):
    pass


def _work_dir() -> Path:
    path = Path(os.environ.get("WORK_DIR", "/work")).resolve()
    path.mkdir(parents=True, exist_ok=True)
    return path


def _validate_yaml(yaml_text: str) -> None:
    if not yaml_text.strip():
        raise RunnerError("YAML content is empty")
    if yaml is None:
        return
    try:
        list(yaml.safe_load_all(yaml_text))
    except Exception as exc:
        raise RunnerError(f"YAML parse failed: {exc}") from exc


def _write_temp_file(prefix: str, suffix: str, content: str) -> Path:
    run_dir = _work_dir() / "runs"
    run_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(
        "w",
        prefix=prefix,
        suffix=suffix,
        dir=run_dir,
        delete=False,
        encoding="utf-8",
    ) as handle:
        handle.write(content)
        return Path(handle.name)


def _inventory_args(inventory: Optional[str]) -> List[str]:
    if not inventory or not inventory.strip():
        return []

    inv = inventory.strip()
    candidate = Path(inv).expanduser()
    if candidate.exists():
        resolved = candidate.resolve()
        allowed_roots = [_work_dir(), Path("/app").resolve()]
        if not any(resolved == root or root in resolved.parents for root in allowed_roots):
            raise RunnerError("Inventory file path must be under /work or /app")
        return ["-i", str(resolved)]

    hosts = [host.strip() for host in inv.split(",") if host.strip()]
    if not hosts:
        return []

    inv_lines = ["[all]", *hosts, ""]
    inv_file = _write_temp_file("inventory-", ".ini", "\n".join(inv_lines))
    return ["-i", str(inv_file)]


def run_ansible_yaml(
    yaml_text: str,
    *,
    inventory: Optional[str] = None,
    mode: str = "syntax",
    timeout: int = 600,
) -> Dict[str, object]:
    if mode not in ALLOWED_ANSIBLE_MODES:
        raise RunnerError(f"Unsupported Ansible runner mode: {mode}")

    _validate_yaml(yaml_text)
    playbook_path = _write_temp_file("playbook-", ".yml", yaml_text)

    executable = shutil.which("ansible-playbook")
    if not executable:
        raise RunnerError("ansible-playbook is not installed or not in PATH")

    command = [executable]
    if mode == "syntax":
        command.append("--syntax-check")
    elif mode == "check":
        command.append("--check")

    command.append(str(playbook_path))
    command.extend(_inventory_args(inventory))

    try:
        completed = subprocess.run(
            command,
            check=False,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
    except FileNotFoundError as exc:
        raise RunnerError("ansible-playbook is not installed or not in PATH") from exc
    except subprocess.TimeoutExpired as exc:
        raise RunnerError(f"ansible-playbook timed out after {timeout}s") from exc

    return {
        "ok": completed.returncode == 0,
        "mode": mode,
        "returncode": completed.returncode,
        "command": command,
        "playbook_path": str(playbook_path),
        "stdout": completed.stdout,
        "stderr": completed.stderr,
    }
