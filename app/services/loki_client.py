from __future__ import annotations

from datetime import UTC, datetime, timedelta
from dataclasses import dataclass

import httpx

from app.core.config import get_settings
from app.services.log_redactor import redact_sensitive_text


@dataclass
class LokiQueryResult:
    status: str
    events: list[dict]
    error: str = ""


class LokiClient:
    def __init__(self) -> None:
        self.settings = get_settings()

    def recent_critical_logs(self, hostname: str, limit: int = 50) -> LokiQueryResult:
        base_url = self.settings.loki_base_url.strip().rstrip("/")
        if not base_url:
            return LokiQueryResult(status="unconfigured", events=[])
        end = datetime.now(UTC)
        start = end - timedelta(minutes=self.settings.loki_lookback_minutes)
        query = (
            f'{{host="{self._escape_label(hostname)}"}} '
            '|~ "(?i)error|fatal|critical|panic|oom|failed"'
        )
        try:
            response = httpx.get(
                f"{base_url}/loki/api/v1/query_range",
                params={
                    "query": query,
                    "start": str(int(start.timestamp() * 1_000_000_000)),
                    "end": str(int(end.timestamp() * 1_000_000_000)),
                    "limit": max(1, min(limit, 200)),
                    "direction": "backward",
                },
                timeout=10.0,
            )
            response.raise_for_status()
            payload = response.json()
        except (httpx.HTTPError, ValueError) as exc:
            return LokiQueryResult(status="unavailable", events=[], error=str(exc)[:500])

        events = []
        for stream in ((payload.get("data") or {}).get("result") or []):
            labels = stream.get("stream") or {}
            for timestamp, line in stream.get("values") or []:
                events.append(
                    {
                        "timestamp_ns": str(timestamp),
                        "labels": labels,
                        "line": redact_sensitive_text(str(line))[:4000],
                    }
                )
        return LokiQueryResult(status="ok", events=events[:limit])

    @staticmethod
    def _escape_label(value: str) -> str:
        return value.replace("\\", "\\\\").replace('"', '\\"')
