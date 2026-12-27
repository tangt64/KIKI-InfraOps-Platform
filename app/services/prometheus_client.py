from __future__ import annotations

from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

import httpx

from app.core.config import get_settings


@dataclass
class PrometheusTargetResult:
    status: str
    up: bool | None = None
    error: str = ""


class PrometheusClient:
    def __init__(self) -> None:
        self.settings = get_settings()

    def target_status(self, hostname: str) -> PrometheusTargetResult:
        base_url = self.settings.prometheus_base_url.strip().rstrip("/")
        if not base_url:
            return PrometheusTargetResult(status="unconfigured")
        try:
            response = httpx.get(
                f"{base_url}/api/v1/query",
                params={"query": f'up{{job="vm-node-exporter",node="{self._escape(hostname)}"}}'},
                timeout=5.0,
            )
            response.raise_for_status()
            payload = response.json()
            results = ((payload.get("data") or {}).get("result") or [])
            if not results:
                return PrometheusTargetResult(status="missing", up=None)
            value = results[0].get("value") or []
            return PrometheusTargetResult(
                status="ok",
                up=bool(value and float(value[-1]) == 1.0),
            )
        except (httpx.HTTPError, ValueError, TypeError) as exc:
            return PrometheusTargetResult(
                status="unavailable",
                error=str(exc)[:500],
            )

    def analysis_evidence(self, hostname: str, lookback_minutes: int = 30) -> dict:
        base_url = self.settings.prometheus_base_url.strip().rstrip("/")
        if not base_url:
            return {"status": "unconfigured", "metrics": {}}
        escaped = self._escape(hostname)
        queries = {
            "cpu_used_percent": (
                "100 - (avg(rate(node_cpu_seconds_total"
                f'{{job="vm-node-exporter",mode="idle",node="{escaped}"}}[5m])) * 100)'
            ),
            "memory_used_percent": (
                "(1 - (node_memory_MemAvailable_bytes"
                f'{{job="vm-node-exporter",node="{escaped}"}} / '
                f'node_memory_MemTotal_bytes{{job="vm-node-exporter",node="{escaped}"}})) * 100'
            ),
            "disk_max_used_percent": (
                "max((1 - (node_filesystem_avail_bytes"
                f'{{job="vm-node-exporter",node="{escaped}",fstype!~"tmpfs|overlay|squashfs"}} / '
                f'node_filesystem_size_bytes{{job="vm-node-exporter",node="{escaped}",'
                'fstype!~"tmpfs|overlay|squashfs"})) * 100)'
            ),
        }
        end = datetime.now(UTC)
        start = end - timedelta(minutes=max(5, min(lookback_minutes, 240)))
        metrics = {}
        try:
            for name, query in queries.items():
                response = httpx.get(
                    f"{base_url}/api/v1/query_range",
                    params={
                        "query": query,
                        "start": start.isoformat(),
                        "end": end.isoformat(),
                        "step": "60s",
                    },
                    timeout=5.0,
                )
                response.raise_for_status()
                results = ((response.json().get("data") or {}).get("result") or [])
                samples = results[0].get("values") if results else []
                values = [float(item[-1]) for item in (samples or []) if item[-1] != "NaN"]
                metrics[name] = (
                    {
                        "latest": round(values[-1], 2),
                        "minimum": round(min(values), 2),
                        "maximum": round(max(values), 2),
                        "samples": len(values),
                    }
                    if values
                    else None
                )
            return {
                "status": "ok",
                "lookback_minutes": max(5, min(lookback_minutes, 240)),
                "metrics": metrics,
            }
        except (httpx.HTTPError, ValueError, TypeError, IndexError) as exc:
            return {"status": "unavailable", "metrics": metrics, "error": str(exc)[:500]}

    @staticmethod
    def _escape(value: str) -> str:
        return value.replace("\\", "\\\\").replace('"', '\\"')
