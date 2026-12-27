from typing import Literal

from fastapi import APIRouter, Depends, HTTPException
from pydantic import BaseModel, Field
from sqlalchemy.orm import Session

from app.api.auth import require_platform_user
from app.core.db import get_db
from app.services.autonomous_ops import AutonomousOpsService
from app.services.job_service import JobService


class AutonomousAnalyzeRequest(BaseModel):
    job_id: str = Field(min_length=1, max_length=64)
    source: Literal["job", "kubernetes", "combined"] = "job"
    namespace: str = Field(default="", max_length=253)
    pod: str = Field(default="", max_length=253)
    autonomous: bool = False


router = APIRouter(
    prefix="/api/autonomy",
    tags=["autonomy"],
    dependencies=[Depends(require_platform_user)],
)
service = AutonomousOpsService()
jobs = JobService()


@router.post("/incidents/analyze")
async def analyze_incident(payload: AutonomousAnalyzeRequest, db: Session = Depends(get_db)) -> dict:
    if jobs.get_job(db, payload.job_id) is None:
        raise HTTPException(status_code=404, detail="Job not found")
    try:
        return await service.analyze(
            job_id=payload.job_id,
            source=payload.source,
            namespace=payload.namespace.strip(),
            pod=payload.pod.strip(),
            autonomous=payload.autonomous,
        )
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc


@router.get('/jobs/{job_id}/quality')
def job_evidence_quality(job_id: str, db: Session = Depends(get_db)) -> dict:
    if jobs.get_job(db, job_id) is None:
        raise HTTPException(404, 'Job not found')
    return service.job_quality(job_id)
