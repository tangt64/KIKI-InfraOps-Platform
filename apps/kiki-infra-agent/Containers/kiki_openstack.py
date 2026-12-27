import os
import re
import shutil
import subprocess
from pathlib import Path
from typing import Any, Dict, List, Optional


class OpenStackAccessError(RuntimeError):
    pass


def _work_dir() -> Path:
    path = Path(os.environ.get("WORK_DIR", "/work")).resolve()
    path.mkdir(parents=True, exist_ok=True)
    return path


def _allowed_roots() -> List[Path]:
    roots = [_work_dir()]
    try:
        roots.append(Path("/app").resolve())
    except Exception:
        pass
    return roots


def validate_clouds_file_path(path: Optional[str], require_exists: bool = False) -> Optional[str]:
    if not path or not path.strip():
        return None

    candidate = Path(path.strip()).expanduser()
    resolved = candidate.resolve()
    if not any(resolved == root or root in resolved.parents for root in _allowed_roots()):
        raise OpenStackAccessError("clouds.yml path must be under WORK_DIR or /app")
    if require_exists and not resolved.exists():
        raise OpenStackAccessError(f"clouds.yml file not found: {resolved}")
    return str(resolved)


def sanitize_cloud_value(value: Optional[str], field_name: str, allow_empty: bool = True) -> Optional[str]:
    if not value or not value.strip():
        if allow_empty:
            return None
        raise OpenStackAccessError(f"{field_name} is required")
    cleaned = value.strip()
    if not re.fullmatch(r"[A-Za-z0-9_.:@/-]+", cleaned):
        raise OpenStackAccessError(f"{field_name} contains unsupported characters")
    return cleaned


def openstack_status() -> Dict[str, Any]:
    executable = shutil.which("openstack")
    status: Dict[str, Any] = {
        "openstack": {
            "ok": bool(executable),
            "path": executable or "",
        }
    }
    if not executable:
        status["openstack"]["detail"] = "openstack CLI is not installed or not in PATH"
        return status

    status["openstack"]["version"] = _run_command([executable, "--version"], timeout=10)
    return status


def _run_command(command: List[str], timeout: int) -> Dict[str, Any]:
    try:
        completed = subprocess.run(
            command,
            check=False,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
    except subprocess.TimeoutExpired as exc:
        return {
            "ok": False,
            "returncode": -1,
            "stdout": exc.stdout or "",
            "stderr": f"command timed out after {timeout}s",
        }
    except FileNotFoundError:
        raise OpenStackAccessError("openstack CLI is not installed or not in PATH")

    return {
        "ok": completed.returncode == 0,
        "returncode": completed.returncode,
        "stdout": completed.stdout,
        "stderr": completed.stderr,
    }
