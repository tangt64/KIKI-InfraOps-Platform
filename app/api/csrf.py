from __future__ import annotations

import hmac
import secrets

from fastapi import Request
from fastapi.responses import JSONResponse, Response
from starlette.middleware.base import BaseHTTPMiddleware, RequestResponseEndpoint

from app.core.config import get_settings


CSRF_COOKIE = "kiki_csrf_token"
CSRF_HEADER = "X-CSRF-Token"
SAFE_METHODS = {"GET", "HEAD", "OPTIONS"}


class CSRFMiddleware(BaseHTTPMiddleware):
    async def dispatch(self, request: Request, call_next: RequestResponseEndpoint) -> Response:
        settings = get_settings()
        csrf_cookie = request.cookies.get(CSRF_COOKIE, "")
        has_cookie_session = bool(request.cookies.get("kiki_user_token"))
        uses_header_auth = bool(
            request.headers.get("X-KIKI-USER-TOKEN")
            or request.headers.get("X-KIKI-INTERNAL-KEY")
        )

        if (
            settings.platform_require_auth
            and request.method.upper() not in SAFE_METHODS
            and has_cookie_session
            and not uses_header_auth
        ):
            supplied = request.headers.get(CSRF_HEADER, "")
            if not csrf_cookie or not supplied or not hmac.compare_digest(csrf_cookie, supplied):
                return JSONResponse(
                    {"detail": "CSRF token validation failed"},
                    status_code=403,
                )

        response = await call_next(request)
        if not csrf_cookie:
            response.set_cookie(
                CSRF_COOKIE,
                secrets.token_urlsafe(32),
                httponly=False,
                secure=settings.csrf_cookie_secure,
                samesite="strict",
                path="/",
            )
        return response
