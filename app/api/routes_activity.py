from fastapi import APIRouter, Depends, HTTPException, Request
from sqlalchemy.orm import Session

from app.api.auth import require_platform_user
from app.core.db import get_db
from app.services.activity_log import ActivityLogService


router = APIRouter(
    prefix="/platform/activity",
    tags=["activity"],
    dependencies=[Depends(require_platform_user)],
)
activity = ActivityLogService()


@router.get("")
def list_activity(request: Request, limit: int = 50, db: Session = Depends(get_db)) -> dict:
    actor = activity.actor_from_request(request)
    if not actor.user_token_hint and not actor.username:
        raise HTTPException(status_code=401, detail="로그인이 필요합니다.")
    entries = activity.list_recent(db, actor=actor, limit=limit)
    return {
        "ok": True,
        "items": [activity.to_dict(entry) for entry in entries],
        "summary": activity.summarize_text(entries, max_chars=4000) or "아직 기록된 활동이 없습니다.",
    }
