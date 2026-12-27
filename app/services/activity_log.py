import json
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Iterable

from fastapi import Request
from sqlalchemy import desc
from sqlalchemy.orm import Session

from app.core.config import get_settings
from app.models.activity import ActivityLog


ACTIVITY_COOKIE_TOKEN = "kiki_user_token"
ACTIVITY_COOKIE_USERNAME = "kiki_username"


@dataclass
class ActivityActor:
    username: str = ""
    user_token_hint: str = ""


class ActivityLogService:
    def actor_from_request(self, request: Request | None) -> ActivityActor:
        if request is None:
            return ActivityActor()
        token = request.cookies.get(ACTIVITY_COOKIE_TOKEN, "")
        username = request.cookies.get(ACTIVITY_COOKIE_USERNAME, "")
        return ActivityActor(username=username or "", user_token_hint=self._token_hint(token))

    def record(
        self,
        db: Session,
        *,
        action: str,
        actor: ActivityActor | None = None,
        source: str = "web",
        target: str = "",
        prompt: str = "",
        job_id: str = "",
        status: str = "completed",
        detail: str | dict[str, Any] | None = None,
        transcript_path: str = "",
    ) -> ActivityLog:
        payload = detail
        if isinstance(payload, (dict, list)):
            detail_text = json.dumps(payload, ensure_ascii=False)
        else:
            detail_text = str(payload or "")
        actor = actor or ActivityActor()
        entry = ActivityLog(
            username=actor.username,
            user_token_hint=actor.user_token_hint,
            source=source,
            action=action,
            target=target,
            prompt=prompt,
            job_id=job_id,
            status=status,
            detail=detail_text,
            transcript_path=transcript_path,
        )
        db.add(entry)
        db.commit()
        db.refresh(entry)
        return entry

    def list_recent(self, db: Session, *, actor: ActivityActor | None = None, limit: int = 50) -> list[ActivityLog]:
        limit = max(1, min(int(limit), 200))
        query = db.query(ActivityLog)
        actor = actor or ActivityActor()
        if not actor.user_token_hint and not actor.username:
            return []
        if actor.user_token_hint:
            query = query.filter(ActivityLog.user_token_hint == actor.user_token_hint)
        elif actor.username:
            query = query.filter(ActivityLog.username == actor.username)
        return query.order_by(desc(ActivityLog.created_at), desc(ActivityLog.id)).limit(limit).all()

    def to_dict(self, entry: ActivityLog) -> dict[str, Any]:
        return {
            "id": entry.id,
            "username": entry.username,
            "source": entry.source,
            "action": entry.action,
            "target": entry.target,
            "prompt": entry.prompt,
            "job_id": entry.job_id,
            "status": entry.status,
            "detail": entry.detail,
            "transcript_path": entry.transcript_path,
            "created_at": entry.created_at.isoformat() if entry.created_at else "",
            "updated_at": entry.updated_at.isoformat() if entry.updated_at else "",
        }

    def summarize_text(self, entries: Iterable[ActivityLog], max_chars: int = 8000) -> str:
        lines = []
        for entry in entries:
            subject = entry.prompt or entry.detail or entry.job_id or entry.target
            lines.append(
                f"- [{entry.created_at}] ({entry.source}/{entry.action}/{entry.status}) "
                f"target={entry.target or '-'} job={entry.job_id or '-'} {subject}"
            )
        return "\n".join(lines)[:max_chars]

    def transcript_dir(self) -> Path:
        path = get_settings().data_dir / "terminal-transcripts"
        path.mkdir(parents=True, exist_ok=True)
        return path

    @staticmethod
    def _token_hint(token: str) -> str:
        token = token or ""
        if not token:
            return ""
        return f"{token[:8]}...{token[-8:]}" if len(token) > 20 else token
