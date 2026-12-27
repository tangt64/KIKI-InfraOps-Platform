import os
import re
import shutil
import subprocess
from pathlib import Path
from typing import Any, Dict, List, Optional


class K8sAnalysisError(RuntimeError):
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


def validate_kubeconfig_path(path: Optional[str], require_exists: bool = False) -> Optional[str]:
    if not path or not path.strip():
        return None

    candidate = Path(path.strip()).expanduser()
    resolved = candidate.resolve()
    if not any(resolved == root or root in resolved.parents for root in _allowed_roots()):
        raise K8sAnalysisError("kubeconfig path must be under WORK_DIR or /app")
    if require_exists and not resolved.exists():
        raise K8sAnalysisError(f"kubeconfig file not found: {resolved}")
    return str(resolved)


def sanitize_context(value: Optional[str]) -> Optional[str]:
    if not value or not value.strip():
        return None
    cleaned = value.strip()
    if not re.fullmatch(r"[A-Za-z0-9_.:@/-]+", cleaned):
        raise K8sAnalysisError("context contains unsupported characters")
    return cleaned


def sanitize_namespace(value: Optional[str]) -> Optional[str]:
    if not value or not value.strip():
        return None
    cleaned = value.strip()
    if not re.fullmatch(r"[A-Za-z0-9_.-]+", cleaned):
        raise K8sAnalysisError("namespace contains unsupported characters")
    return cleaned


def k8s_status() -> Dict[str, Any]:
    executable = shutil.which("kubectl")
    status: Dict[str, Any] = {
        "kubectl": {
            "ok": bool(executable),
            "path": executable or "",
        }
    }
    if not executable:
        status["kubectl"]["detail"] = "kubectl is not installed or not in PATH"
        return status

    result = _run_command([executable, "version", "--client=true", "-o", "yaml"], timeout=10)
    status["kubectl"]["version"] = result
    return status


def collect_cluster_snapshot(
    kubeconfig: Optional[str] = None,
    context: Optional[str] = None,
    namespace: Optional[str] = None,
    timeout: int = 30,
) -> Dict[str, Any]:
    executable = shutil.which("kubectl")
    if not executable:
        raise K8sAnalysisError("kubectl is not installed or not in PATH")

    kubeconfig_path = validate_kubeconfig_path(kubeconfig, require_exists=True)
    context_name = sanitize_context(context)
    namespace_name = sanitize_namespace(namespace)

    base = [executable]
    if kubeconfig_path:
        base.extend(["--kubeconfig", kubeconfig_path])
    if context_name:
        base.extend(["--context", context_name])

    scope = ["-A"] if not namespace_name else ["-n", namespace_name]
    checks = [
        ("client_version", ["version", "--client=true", "-o", "yaml"]),
        ("cluster_info", ["cluster-info"]),
        ("nodes", ["get", "nodes", "-o", "wide"]),
        ("pods", ["get", "pods", *scope, "-o", "wide"]),
        ("workloads", ["get", "deploy,statefulset,daemonset", *scope, "-o", "wide"]),
        ("services", ["get", "svc", *scope, "-o", "wide"]),
        ("events", ["get", "events", *scope, "--sort-by=.lastTimestamp"]),
    ]

    results = []
    for name, args in checks:
        results.append(
            {
                "name": name,
                "command": ["kubectl", *args],
                "result": _run_command([*base, *args], timeout=timeout),
            }
        )

    return {
        "kubeconfig": kubeconfig_path or "",
        "context": context_name or "",
        "namespace": namespace_name or "",
        "checks": results,
        "heuristics": summarize_snapshot(results),
    }


def summarize_snapshot(checks: List[Dict[str, Any]]) -> Dict[str, Any]:
    text_parts = []
    for check in checks:
        result = check.get("result") or {}
        text_parts.append(str(result.get("stdout") or ""))
        text_parts.append(str(result.get("stderr") or ""))
    text = "\n".join(text_parts)

    patterns = {
        "not_ready": r"\bNotReady\b",
        "crash_loop": r"\bCrashLoopBackOff\b",
        "image_pull": r"\b(ImagePullBackOff|ErrImagePull)\b",
        "oom": r"\bOOMKilled\b",
        "pending": r"\bPending\b",
        "error": r"\b(Error|Failed|Unhealthy)\b",
        "warning": r"\bWarning\b",
    }
    counts = {key: len(re.findall(pattern, text, flags=re.IGNORECASE)) for key, pattern in patterns.items()}
    risk = "low"
    if counts["not_ready"] or counts["crash_loop"] or counts["oom"]:
        risk = "high"
    elif counts["image_pull"] or counts["pending"] or counts["error"] or counts["warning"]:
        risk = "medium"
    return {
        "risk_level": risk,
        "signals": counts,
    }


def snapshot_to_text(snapshot: Dict[str, Any], max_chars: int = 24000) -> str:
    sections = [
        f"kubeconfig: {snapshot.get('kubeconfig') or '-'}",
        f"context: {snapshot.get('context') or '-'}",
        f"namespace: {snapshot.get('namespace') or 'all'}",
        f"heuristics: {snapshot.get('heuristics')}",
    ]
    for check in snapshot.get("checks", []):
        result = check.get("result") or {}
        sections.extend(
            [
                "",
                f"## {check.get('name')}",
                "command: " + " ".join(check.get("command") or []),
                f"returncode: {result.get('returncode')}",
                "[stdout]",
                str(result.get("stdout") or "")[:5000],
                "[stderr]",
                str(result.get("stderr") or "")[:2000],
            ]
        )
    return "\n".join(sections)[:max_chars]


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
        raise K8sAnalysisError("kubectl is not installed or not in PATH")

    return {
        "ok": completed.returncode == 0,
        "returncode": completed.returncode,
        "stdout": completed.stdout,
        "stderr": completed.stderr,
    }
