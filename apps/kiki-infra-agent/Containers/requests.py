"""Small requests-compatible shim backed by httpx.

The integrated platform already depends on httpx. The imported Agent/Web
snapshot only uses a tiny subset of requests, so this keeps the bundled
features working without requiring a second HTTP client dependency.
"""

from __future__ import annotations

from typing import Any

import httpx


RequestException = httpx.HTTPError


def request(method: str, url: str, **kwargs: Any) -> httpx.Response:
    if "allow_redirects" in kwargs:
        kwargs["follow_redirects"] = kwargs.pop("allow_redirects")
    return httpx.request(method, url, **kwargs)


def get(url: str, **kwargs: Any) -> httpx.Response:
    return httpx.get(url, **kwargs)


def post(url: str, **kwargs: Any) -> httpx.Response:
    return httpx.post(url, **kwargs)


def delete(url: str, **kwargs: Any) -> httpx.Response:
    return httpx.delete(url, **kwargs)
