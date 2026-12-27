from datetime import UTC, datetime
from uuid import uuid4

from sqlalchemy import desc, select
from sqlalchemy.orm import Session

from app.core.config import get_settings
from app.core.constants import JobStatus
from app.models.job import Job
from app.models.schemas import JobCreateRequest
from app.services.artifact_store import ArtifactStore

settings = get_settings()


class JobService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()

    def _make_job_id(self) -> str:
        stamp = datetime.now(UTC).strftime("%Y%m%d%H%M%S")
        return f"job-{stamp}-{uuid4().hex[:8]}"

    def create_job(self, db: Session, payload: JobCreateRequest) -> Job:
        if payload.inventory not in settings.inventory_list:
            raise ValueError(f"허용되지 않은 inventory 입니다: {payload.inventory}")

        job = Job(
            job_id=self._make_job_id(),
            title=payload.title,
            prompt=payload.prompt,
            inventory=payload.inventory,
            group_name=payload.group_name,
            constraints="\n".join(payload.constraints),
            status=JobStatus.CREATED.value,
            summary="초기 생성 완료",
        )
        db.add(job)
        db.commit()
        db.refresh(job)
        setattr(job, "output_mode", payload.output_mode)

        self.artifacts.write_json(job.job_id, "request.json", payload.model_dump())
        self.artifacts.write_text(job.job_id, "prompt.txt", payload.prompt)
        return job

    def list_jobs(self, db: Session) -> list[Job]:
        stmt = select(Job).order_by(desc(Job.created_at))
        return list(db.scalars(stmt).all())

    def get_job(self, db: Session, job_id: str) -> Job | None:
        stmt = select(Job).where(Job.job_id == job_id)
        return db.scalar(stmt)

    def save_generated_yaml(self, db: Session, job: Job, generated_yaml: str, summary: str = "") -> Job:
        job.generated_yaml = generated_yaml
        if summary:
            job.summary = summary
        job.status = JobStatus.GENERATED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        self.artifacts.clear_generated_content(job.job_id)
        self.artifacts.write_text(job.job_id, "playbook.yml", generated_yaml)
        self.artifacts.write_json(
            job.job_id,
            "llm_response.json",
            {"summary": summary, "playbook_yaml": generated_yaml},
        )
        return job

    def save_generated_bundle(self, db: Session, job: Job, files: list[dict], summary: str = "", site_yaml_preview: str = "") -> Job:
        job.generated_yaml = site_yaml_preview
        if summary:
            job.summary = summary
        job.status = JobStatus.GENERATED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        self.artifacts.clear_generated_content(job.job_id)
        self.artifacts.write_bundle(job.job_id, files)
        self.artifacts.write_json(job.job_id, "llm_bundle.json", {"summary": summary, "files": files})
        return job

    def save_validation_summary(self, db: Session, job: Job, summary: str, ok: bool) -> Job:
        job.validation_summary = summary
        job.status = JobStatus.VALIDATED.value if ok else JobStatus.VALIDATION_FAILED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        return job

    def save_dryrun_summary(self, db: Session, job: Job, summary: str, ok: bool) -> Job:
        job.dryrun_summary = summary
        job.status = JobStatus.DRYRUN_OK.value if ok else JobStatus.DRYRUN_FAILED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        return job

    def approve_run(self, db: Session, job: Job) -> Job:
        job.status = JobStatus.APPROVED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        return job

    def mark_running(self, db: Session, job: Job) -> Job:
        job.status = JobStatus.RUNNING.value
        db.add(job)
        db.commit()
        db.refresh(job)
        return job

    def save_run_summary(self, db: Session, job: Job, summary: str, ok: bool) -> Job:
        job.run_summary = summary
        job.status = JobStatus.SUCCESS.value if ok else JobStatus.FAILED.value
        db.add(job)
        db.commit()
        db.refresh(job)
        return job
