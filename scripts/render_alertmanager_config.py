#!/usr/bin/env python3
from __future__ import annotations

import argparse
import os
from pathlib import Path
from urllib.parse import urlparse

import yaml


def build_config(webhook_url: str) -> dict:
    receiver: dict = {"name": "default"}
    if webhook_url:
        parsed = urlparse(webhook_url)
        if parsed.scheme not in {"http", "https"} or not parsed.netloc:
            raise ValueError("ALERTMANAGER_WEBHOOK_URL must be an absolute http(s) URL")
        receiver["webhook_configs"] = [
            {
                "url": webhook_url,
                "send_resolved": True,
                "max_alerts": 20,
            }
        ]
    return {
        "route": {
            "receiver": "default",
            "group_by": ["alertname", "instance"],
            "group_wait": "30s",
            "group_interval": "5m",
            "repeat_interval": "4h",
        },
        "receivers": [receiver],
    }


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    output = Path(args.output).resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    payload = build_config(os.getenv("ALERTMANAGER_WEBHOOK_URL", "").strip())
    output.write_text(
        yaml.safe_dump(payload, sort_keys=False, allow_unicode=True),
        encoding="utf-8",
    )
    print(
        "rendered Alertmanager configuration "
        f"(webhook={'configured' if os.getenv('ALERTMANAGER_WEBHOOK_URL') else 'disabled'})"
    )


if __name__ == "__main__":
    main()
