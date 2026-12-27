from __future__ import annotations

import hmac
import os
import sqlite3
from datetime import UTC, datetime
from pathlib import Path

from fastapi import Cookie, Depends, Header, HTTPException, Request
from sqlalchemy import text

from app.core.config import get_settings


def _agent_user(token: str) -> dict | None:
    settings = get_settings()
    db_path = Path(os.environ.get("KIKI_AGENT_DB_PATH", str(settings.data_dir / "kiki_agent.db"))).resolve()
    if not token or not db_path.exists():
        return None
    try:
        connection = sqlite3.connect(db_path)
        connection.row_factory = sqlite3.Row
        row = connection.execute(
            """
            SELECT u.id, u.username
            FROM sessions s
            JOIN users u ON u.id = s.user_id
            WHERE s.token = ?
              AND s.revoked_at IS NULL
              AND (s.expires_at IS NULL OR s.expires_at > ?)
            LIMIT 1
            """,
            (token, datetime.now(UTC).replace(tzinfo=None).isoformat()),
        ).fetchone()
        connection.close()
        return {"id": row["id"], "username": row["username"]} if row else None
    except sqlite3.Error:
        return None


def platform_identity_for_token(token: str) -> dict | None:
    settings = get_settings()
    if not settings.platform_require_auth:
        return {"username": "development", "role": "admin"}
    user = _agent_user(token)
    if user is None:
        return None
    username = str(user["username"])
    stored_role = _stored_platform_role(username)
    if stored_role:
        role = stored_role
    elif username in settings.platform_admin_list:
        role = "admin"
    elif username in settings.platform_operator_list or (
        not settings.platform_admin_list and not settings.platform_operator_list
    ):
        role = "operator"
    else:
        role = "viewer"
    return {"username": username, "role": role}


def _stored_platform_role(username: str) -> str:
    try:
        from app.core.db import engine

        with engine.connect() as connection:
            role = connection.execute(
                text(
                    "SELECT role FROM platform_user_roles "
                    "WHERE username = :username LIMIT 1"
                ),
                {"username": username},
            ).scalar()
        return str(role) if role in {"admin", "operator", "viewer"} else ""
    except Exception:
        return ""


def require_platform_user(
    request: Request,
    x_kiki_user_token: str | None = Header(default=None),
    x_kiki_internal_key: str | None = Header(default=None),
    kiki_user_token: str | None = Cookie(default=None),
) -> dict:
    settings = get_settings()
    if not settings.platform_require_auth:
        return {"username": "development", "role": "admin"}

    expected_internal = settings.platform_internal_api_key
    if (
        expected_internal
        and x_kiki_internal_key
        and hmac.compare_digest(x_kiki_internal_key, expected_internal)
    ):
        return {"username": "internal-service", "role": "admin"}

    user = platform_identity_for_token(x_kiki_user_token or kiki_user_token or "")
    if user is None:
        raise HTTPException(status_code=401, detail="A valid KIKI OPS login is required")

    username = str(user["username"])
    role = str(user["role"])

    # Authenticated text-only inference does not authorize infrastructure changes.
    is_text_inference = request.method.upper() == "POST" and request.url.path in {
        "/api/prompt/run", "/api/prompt/run/stream", "/prompt",
    }
    is_mutation = request.method.upper() not in {"GET", "HEAD", "OPTIONS"} and not is_text_inference
    is_settings_mutation = is_mutation and (
        request.url.path.startswith("/api/settings")
        or request.url.path.startswith("/settings/")
    )
    if is_settings_mutation and role != "admin":
        raise HTTPException(status_code=403, detail="Administrator role is required")
    if is_mutation and role not in {"admin", "operator"}:
        raise HTTPException(status_code=403, detail="Operator role is required")
    return {"username": username, "role": role}


def require_platform_admin(
    user: dict = Depends(require_platform_user),
) -> dict:
    if user.get("role") != "admin":
        raise HTTPException(status_code=403, detail="Administrator role is required")
    return user
