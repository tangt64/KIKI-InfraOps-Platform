#!/usr/bin/env python3
# -*- coding: utf-8 -*-

import os
from typing import Any, Dict, Optional

try:
    import requests  # type: ignore
except ImportError:  # pragma: no cover - container image installs requests
    requests = None


class AIOpsError(RuntimeError):
    pass


def _incident_api() -> str:
    return os.environ.get("KIKI_AIOPS_INCIDENT_API", "http://127.0.0.1:18080").rstrip("/")


def _analyzer_api() -> str:
    return os.environ.get("KIKI_AIOPS_ANALYZER_API", "http://127.0.0.1:18081").rstrip("/")


def _dashboard_url() -> str:
    return os.environ.get("KIKI_AIOPS_DASHBOARD_URL", "http://127.0.0.1:8081").rstrip("/")


def _lab_path() -> str:
    return os.environ.get("KIKI_AIOPS_LAB_PATH", "/work/integrations/ml-ai-ops-lab")


def _ensure_requests():
    if requests is None:
        raise AIOpsError("requests module is not installed")


def _json_request(method: str, url: str, **kwargs) -> Any:
    _ensure_requests()
    try:
        resp = requests.request(method, url, timeout=kwargs.pop("timeout", 30), **kwargs)
    except Exception as exc:
        raise AIOpsError(f"AIOps request failed: {method} {url}: {exc}") from exc

    if resp.status_code >= 400:
        raise AIOpsError(f"AIOps response error: {resp.status_code} {resp.text}")

    try:
        return resp.json()
    except Exception as exc:
        raise AIOpsError(f"AIOps JSON parse failed: {url}: {resp.text}") from exc


def _safe_health(base_url: str) -> Dict[str, Any]:
    try:
        payload = _json_request("GET", base_url + "/health", timeout=5)
        return {"ok": True, "url": base_url, "payload": payload}
    except Exception as exc:
        return {"ok": False, "url": base_url, "error": str(exc)}


def aiops_config() -> Dict[str, str]:
    return {
        "incident_api": _incident_api(),
        "analyzer_api": _analyzer_api(),
        "dashboard_url": _dashboard_url(),
        "lab_path": _lab_path(),
    }


def aiops_status() -> Dict[str, Any]:
    cfg = aiops_config()
    return {
        "configured": cfg,
        "incident_api": _safe_health(cfg["incident_api"]),
        "analyzer_api": _safe_health(cfg["analyzer_api"]),
        "dashboard": {
            "url": cfg["dashboard_url"],
        },
    }


def list_incidents(limit: int = 20) -> Any:
    limit = max(1, min(int(limit), 200))
    return _json_request("GET", f"{_incident_api()}/incidents", params={"limit": limit})


def get_incident(incident_id: str) -> Any:
    incident_id = incident_id.strip()
    if not incident_id:
        raise AIOpsError("incident_id is required")
    return _json_request("GET", f"{_incident_api()}/incidents/{incident_id}")


def create_incident(payload: Dict[str, Any]) -> Any:
    if not payload.get("incident_id"):
        raise AIOpsError("incident_id is required")
    return _json_request("POST", f"{_incident_api()}/incidents", json=payload)


def analyze_incident(
    *,
    incident_id: Optional[str] = None,
    error_family: Optional[str] = None,
    namespace: Optional[str] = None,
    pod: Optional[str] = None,
    message: Optional[str] = None,
) -> Any:
    payload: Dict[str, Any] = {}
    if incident_id:
        payload["incident_id"] = incident_id
    if error_family:
        payload["error_family"] = error_family
    if namespace:
        payload["namespace"] = namespace
    if pod:
        payload["pod"] = pod
    if message:
        payload["message"] = message

    if not payload.get("incident_id") and not payload.get("error_family"):
        raise AIOpsError("incident_id or error_family is required")

    return _json_request("POST", f"{_analyzer_api()}/analyze", json=payload, timeout=180)
