from __future__ import annotations

from urllib.parse import quote

from fastapi import Request
from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint
from starlette.responses import RedirectResponse, Response

from app.api.auth import platform_identity_for_token
from app.core.config import get_settings


PROTECTED_PAGE_PREFIXES = (
    "/monitoring",
    "/agents",
    "/dashboard",
    "/main",
    "/jobs",
    "/nodes",
    "/rag",
    "/prompt",
    "/terminal",
    "/settings",
    "/console",
)


class PageAuthMiddleware(BaseHTTPMiddleware):
    async def dispatch(self, request: Request, call_next: RequestResponseEndpoint) -> Response:
        if request.method.upper() != "GET":
            return await call_next(request)

        path = request.url.path
        if path.startswith("/console/api/auth/"):
            return await call_next(request)

        identity = platform_identity_for_token(request.cookies.get("kiki_user_token", ""))
        if path == "/" and identity is not None:
            return RedirectResponse("/dashboard", status_code=303)

        settings = get_settings()
        if (
            settings.platform_require_auth
            and any(path == prefix or path.startswith(prefix + "/") for prefix in PROTECTED_PAGE_PREFIXES)
            and identity is None
        ):
            return RedirectResponse(f"/?next={quote(path, safe='/')}", status_code=303)

        return await call_next(request)
