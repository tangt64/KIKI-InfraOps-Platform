import os
from contextvars import ContextVar
from fastapi import Header
from typing import Any, Dict, Optional
from urllib.parse import quote

try:
    import requests  # type: ignore
except ImportError:  # pragma: no cover - handled at runtime
    requests = None


DEFAULT_LOGOPS_BASE_URL = "http://127.0.0.1:8000"
_request_user_token = ContextVar("logops_request_user_token", default="")


async def logops_user_context(x_kiki_user_token: Optional[str] = Header(default=None)):
    context_token = _request_user_token.set(x_kiki_user_token or "")
    try:
        yield
    finally:
        _request_user_token.reset(context_token)


class LogOpsError(RuntimeError):
    pass


def logops_base_url() -> str:
    return os.environ.get("KIKI_LOGOPS_BASE_URL", DEFAULT_LOGOPS_BASE_URL).rstrip("/")


def _ensure_requests() -> None:
    if requests is None:
        raise LogOpsError("requests module is not installed")


def _job_path(job_id: str, suffix: str = "") -> str:
    encoded = quote(job_id, safe="")
    return f"/api/jobs/{encoded}{suffix}"


def _request(
    method: str,
    path: str,
    payload: Optional[Dict[str, Any]] = None,
    timeout: int = 60,
) -> Dict[str, Any]:
    _ensure_requests()
    url = logops_base_url() + path
    headers = {}
    internal_key = os.environ.get("KIKI_INTERNAL_API_KEY", "").strip()
    user_token = _request_user_token.get()
    if user_token:
        headers["X-KIKI-USER-TOKEN"] = user_token
    elif internal_key:
        headers["X-KIKI-INTERNAL-KEY"] = internal_key
    try:
        resp = requests.request(method, url, json=payload, headers=headers, timeout=timeout, allow_redirects=False)
    except Exception as exc:
        raise LogOpsError(f"LogOps request failed: {exc}") from exc

    if resp.status_code >= 400:
        raise LogOpsError(f"LogOps API error {resp.status_code}: {resp.text}")

    if not resp.text:
        return {}

    try:
        return resp.json()
    except Exception:
        return {"raw": resp.text}


def logops_status() -> Dict[str, Any]:
    status: Dict[str, Any] = {
        "configured": {
            "base_url": logops_base_url(),
        },
        "api": {
            "ok": False,
            "detail": "not checked",
        },
    }

    try:
        health = _request("GET", "/health", timeout=5)
        _request("GET", "/api/settings/inventories", timeout=5)
        status["api"] = {
            "ok": True,
            "detail": health,
        }
    except LogOpsError as exc:
        status["api"] = {
            "ok": False,
            "detail": str(exc),
        }

    return status


def list_logops_jobs() -> Dict[str, Any]:
    return _request("GET", "/api/jobs", timeout=30)


def list_logops_inventories() -> Dict[str, Any]:
    return _request("GET", "/api/settings/inventories", timeout=30)


def update_logops_inventory(name: str, content: str) -> Dict[str, Any]:
    encoded = quote(name, safe="")
    return _request(
        "PUT",
        f"/api/settings/inventories/{encoded}",
        payload={"content": content},
        timeout=60,
    )


def create_logops_job(payload: Dict[str, Any]) -> Dict[str, Any]:
    return _request("POST", "/api/jobs", payload=payload, timeout=60)


def get_logops_job(job_id: str) -> Dict[str, Any]:
    return _request("GET", _job_path(job_id), timeout=30)


def collect_logops_server_logs(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/server-logs/collect"), timeout=600)


def analyze_logops_logs(job_id: str) -> Dict[str, Any]:
    return _request("GET", _job_path(job_id, "/logs/analysis"), timeout=120)


def build_logops_vector_index(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/logs/vector-index"), timeout=600)


def get_logops_rag_context(job_id: str) -> Dict[str, Any]:
    return _request("GET", _job_path(job_id, "/logs/rag-context"), timeout=120)


def remediate_logops_logs(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/logs/remediate"), timeout=300)


def validate_logops_job(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/validate"), timeout=300)


def dryrun_logops_job(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/dryrun"), timeout=600)


def run_logops_job(job_id: str) -> Dict[str, Any]:
    return _request("POST", _job_path(job_id, "/run"), timeout=600)
