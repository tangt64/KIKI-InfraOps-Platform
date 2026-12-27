import time
from fastapi import APIRouter, Depends, HTTPException, Request, Response
from fastapi.templating import Jinja2Templates
from pydantic import BaseModel, Field
from sqlalchemy import select
from sqlalchemy.orm import Session
from app.api.auth import require_platform_user, require_platform_admin
from app.core.db import get_db
from app.models.monitoring import MonitorTarget, MonitorRun
from app.models.observability import Node, WorkerHeartbeat
from app.services.activity_log import ActivityActor, ActivityLogService

router = APIRouter(tags=["monitoring"])
templates = Jinja2Templates(directory="app/templates")


class MonitorSettings(BaseModel):
    enabled: bool = False
    interval: int = Field(default=300, ge=60, le=86400)
    objective: str = Field(default="서비스 실패와 자원 부족을 감시", min_length=3, max_length=500)


@router.get("/monitoring")
def page(request: Request, user=Depends(require_platform_user)):
    return templates.TemplateResponse(request, "monitoring.html", {
        "active_page": "monitoring", "can_manage": user["role"] == "admin",
        "can_run": user["role"] in ("admin", "operator")})


@router.get("/api/monitoring")
def overview(response: Response, db: Session = Depends(get_db), user=Depends(require_platform_user)):
    response.headers["Cache-Control"] = "no-store"
    configs = {c.node_id: c for c in db.scalars(select(MonitorTarget))}
    rows, now = [], time.time()
    for node in db.scalars(select(Node).order_by(Node.hostname)):
        c = configs.get(node.node_id)
        latest = dict(c.latest) if c else {}
        age = now-latest.get("collected_at", 0)
        stale = not latest or age > max(120, (c.interval if c else 300)*2)
        active = bool(c and c.lease_until > now)
        rows.append({"node_id": node.node_id, "hostname": node.hostname,
            "enabled": bool(c and c.enabled), "requested": bool(c and c.requested),
            "interval": c.interval if c else 300,
            "objective": c.objective if c else "서비스 실패와 자원 부족을 감시",
            "phase": c.phase if active else "idle", "stale": stale,
            "health": "unknown" if stale else latest.get("health", "unknown"),
            "latest": latest})
    heartbeat = db.scalar(select(WorkerHeartbeat).where(WorkerHeartbeat.worker_name == "monitor-agent"))
    from datetime import UTC
    seen = heartbeat.last_seen_at.replace(tzinfo=UTC).timestamp() if heartbeat else 0
    return {"targets": rows, "worker_ready": now-seen < 300, "worker_seen": seen}


def config_for(db, node_id):
    if not db.scalar(select(Node).where(Node.node_id == node_id)):
        raise HTTPException(404, "등록된 서버가 없습니다.")
    c = db.get(MonitorTarget, node_id)
    if c is None:
        c = MonitorTarget(node_id=node_id)
        db.add(c)
        db.flush()
    return c


@router.put("/api/monitoring/{node_id}")
def configure(node_id: str, payload: MonitorSettings, db: Session = Depends(get_db),
              user=Depends(require_platform_admin)):
    c = config_for(db, node_id)
    c.enabled, c.interval, c.objective, c.actor = payload.enabled, payload.interval, payload.objective, user["username"]
    c.next_due = time.time()
    if not payload.enabled: c.requested = False
    db.commit()
    ActivityLogService().record(db, action="monitor-configure", actor=ActivityActor(username=user["username"]),
        target=node_id, detail={"enabled": payload.enabled, "interval": payload.interval})
    return {"ok": True}


@router.post("/api/monitoring/{node_id}/run")
def queue(node_id: str, db: Session = Depends(get_db), user=Depends(require_platform_user)):
    c = config_for(db, node_id)
    if c.lease_until > time.time() or c.requested:
        raise HTTPException(409, "이미 실행 중이거나 대기 중입니다.")
    c.requested, c.actor = True, user["username"]
    db.commit()
    ActivityLogService().record(db, action="monitor-request", actor=ActivityActor(username=user["username"]), target=node_id)
    return {"ok": True, "message": "워커 실행 대기"}


@router.get("/api/monitoring/{node_id}/runs")
def history(node_id: str, response: Response, db: Session = Depends(get_db), user=Depends(require_platform_user)):
    response.headers["Cache-Control"] = "no-store"
    return {"runs": [{"id": r.id, "started": r.started, "finished": r.finished,
                     "actor": r.actor, "result": r.result} for r in db.scalars(
        select(MonitorRun).where(MonitorRun.node_id == node_id).order_by(MonitorRun.started.desc()).limit(20))]}
