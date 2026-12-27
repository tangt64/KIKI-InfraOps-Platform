import json
from dataclasses import asdict
from pathlib import Path
from pathlib import PurePosixPath
from types import SimpleNamespace

from fastapi import APIRouter, Depends, HTTPException, Request, status
from fastapi.responses import StreamingResponse
from sqlalchemy.orm import Session

from app.core.constants import JobStatus
from app.core.db import get_db
from app.api.auth import require_platform_user
from app.models.job import Job
from app.models.schemas import JobCreateRequest, JobListItem, JobLogAnalysisResponse, JobLogRagContextResponse, JobLogRemediationResponse, JobLogVectorIndexResponse, JobNodeStatusCollectionResponse, JobResponse, JobServerLogCollectionResponse, ServerLogCollectAnalyzeRequest
from app.services.artifact_diagram import ArtifactDiagramService
from app.services.artifact_store import ArtifactStore
from app.services.activity_log import ActivityLogService
from app.services.executor import ExecutorService
from app.services.job_service import JobService
from app.services.log_analyzer import LogAnalyzerService
from app.services.log_rag import LogRagService
from app.services.log_redactor import redact_sensitive_text
from app.services.log_vector_store import LogVectorStore
from app.services.slm_agents import AgentLLMClient as LLMClient
from app.services.prompt_builder import PromptBuilder
from app.services.runtime_settings import RuntimeSettingsService
from app.services.validator import ValidatorService

router = APIRouter(prefix="/api/jobs", tags=["jobs"], dependencies=[Depends(require_platform_user)])
service = JobService()
artifacts = ArtifactStore()
artifact_diagram = ArtifactDiagramService()
prompt_builder = PromptBuilder()
llm_client = LLMClient('automation')
remediation_client = LLMClient('remediation')
validator = ValidatorService()
executor = ExecutorService()
log_analyzer = LogAnalyzerService()
log_rag = LogRagService()
log_vector_store = LogVectorStore()
runtime_settings = RuntimeSettingsService()
activity_log = ActivityLogService()
def _to_response(job: Job) -> JobResponse:
    constraints = [line for line in (job.constraints or "").splitlines() if line.strip()]
    return JobResponse(
        job_id=job.job_id,
        title=job.title,
        inventory=job.inventory,
        group_name=job.group_name,
        prompt=job.prompt,
        constraints=constraints,
        status=job.status,
        summary=job.summary or "",
        generated_yaml=job.generated_yaml or "",
        validation_summary=job.validation_summary or "",
        dryrun_summary=job.dryrun_summary or "",
        run_summary=job.run_summary or "",
        created_at=job.created_at,
        updated_at=job.updated_at,
    )

def _inventory_path(job: Job) -> Path:
    return Path("inventories") / job.inventory / "hosts.yml"

def _mask_sensitive_text(text: str) -> str:
    return redact_sensitive_text(text)

def _log_sections_for_prompt(analysis: dict) -> list[str]:
    sections = []
    for file in analysis.get("files", []):
        significant = _mask_sensitive_text("\n".join(file.get("significant_lines") or []))
        recent = _mask_sensitive_text("\n".join(file.get("recent_lines") or []))
        sections.append(
            f"""
File: {file.get("filename")}
Errors: {file.get("error_count")} Warnings: {file.get("warning_count")}
Significant lines:
{significant or "(none)"}
Recent lines:
{recent or "(none)"}
""".strip()
        )
    return sections

def _masked_log_analysis(analysis: dict) -> dict:
    masked = {**analysis}
    masked_files = []
    for file in analysis.get("files", []):
        item = {**file}
        for key in ("significant_lines", "recent_lines"):
            item[key] = [_mask_sensitive_text(str(line)) for line in item.get(key, [])]
        masked_files.append(item)
    masked["files"] = masked_files
    return masked

def _safe_remote_log_paths(remote_paths: list[str]) -> list[str]:
    cleaned = []
    for raw_path in remote_paths:
        value = str(raw_path).strip()
        if not value:
            continue
        if len(value) > 512:
            raise ValueError(f"Remote log path is too long: {value[:80]}")
        if not value.startswith("/"):
            raise ValueError(f"Remote log path must be absolute: {value}")
        if any(char in value for char in ("\x00", "\r", "\n", "\\", "*", "?", "[", "]")):
            raise ValueError(f"Remote log path contains unsupported characters: {value}")
        parsed = PurePosixPath(value)
        if ".." in parsed.parts:
            raise ValueError(f"Remote log path must not contain '..': {value}")
        if value not in cleaned:
            cleaned.append(value)
    if not cleaned:
        raise ValueError("At least one remote log path is required")
    if len(cleaned) > 20:
        raise ValueError("At most 20 remote log paths can be collected at once")
    return cleaned

def _build_log_remediation_messages(job: Job, analysis: dict) -> list[dict[str, str]]:
    current_yaml = job.generated_yaml or artifacts.read_text(job.job_id, "playbook.yml")
    request_json = artifacts.read_text(job.job_id, "request.json")
    validation_json = artifacts.read_text(job.job_id, "validation.json")
    rag_query = "\n".join(
        [
            job.title or "",
            job.prompt or "",
            job.validation_summary or "",
            job.dryrun_summary or "",
            job.run_summary or "",
            "\n".join(
                line
                for file in analysis.get("files", [])
                for line in (file.get("significant_lines") or [])
            ),
        ]
    )
    rag_context = _mask_sensitive_text(log_rag.build_context(job.job_id, rag_query))

    log_sections = []
    for file in analysis.get("files", []):
        significant = "\n".join(file.get("significant_lines") or [])
        recent = "\n".join(file.get("recent_lines") or [])
        log_sections.append(
            f"""
File: {file.get("filename")}
Errors: {file.get("error_count")} Warnings: {file.get("warning_count")}
Significant lines:
{significant or "(none)"}
Recent lines:
{recent or "(none)"}
""".strip()
        )

    system = runtime_settings.get_prompt_settings().remediation_system_prompt

    user = f"""
Job title: {job.title}
Inventory: {job.inventory}
Allowed group name: {job.group_name}
Original user prompt:
{job.prompt}

Original request JSON:
{request_json or "(missing)"}

Current generated playbook or site preview:
{current_yaml or "(missing)"}

Validation details:
{validation_json or "(missing)"}

Log analysis status: {analysis.get("status")}
Log evidence:
{chr(10).join(log_sections) or "(no logs)"}

Retrieved log context:
{rag_context or "(no retrieved log context)"}

Generate a corrected Ansible playbook or role bundle that addresses the log failure.
""".strip()

    return [{"role": "system", "content": system}, {"role": "user", "content": user}]

def _build_log_analysis_messages(job: Job, analysis: dict, remote_paths: list[str], analysis_goal: str) -> list[dict[str, str]]:
    log_sections = []
    for file in analysis.get("files", []):
        significant = "\n".join(file.get("significant_lines") or [])
        recent = "\n".join(file.get("recent_lines") or [])
        log_sections.append(
            f"""
File: {file.get("filename")}
Errors: {file.get("error_count")} Warnings: {file.get("warning_count")}
Significant lines:
{significant or "(none)"}
Recent lines:
{recent or "(none)"}
""".strip()
        )

    system = """
You are an infrastructure log analysis assistant.
Return concise Korean text, not JSON.
Do not expose secrets, tokens, or passwords from logs.
Use this exact structure:
원인:
근거:
영향:
권장 조치:
자동 수정 가능 여부:
""".strip()

    user = f"""
Analysis goal: {analysis_goal}
Job title: {job.title}
Inventory: {job.inventory}
Target group: {job.group_name}
Requested remote log paths:
{chr(10).join(remote_paths)}

Original user prompt:
{job.prompt}

Generated Ansible entrypoint preview:
{job.generated_yaml or artifacts.read_text(job.job_id, "site.yml") or artifacts.read_text(job.job_id, "playbook.yml") or "(missing)"}

Static log analysis:
status={analysis.get("status")}
log_count={analysis.get("log_count")}
error_count={analysis.get("error_count")}
warning_count={analysis.get("warning_count")}

Log evidence:
{chr(10).join(log_sections) or "(no logs)"}
""".strip()
    return [{"role": "system", "content": system}, {"role": "user", "content": user}]

def _build_log_rag_query(job: Job, analysis: dict) -> str:
    return "\n".join(
        [
            job.title or "",
            job.prompt or "",
            job.validation_summary or "",
            job.dryrun_summary or "",
            job.run_summary or "",
            "\n".join(
                line
                for file in analysis.get("files", [])
                for line in (file.get("significant_lines") or [])
            ),
        ]
    )

def _build_log_remediation_inputs(job: Job, analysis: dict) -> tuple[list[dict[str, str]], str, str]:
    rag_query = _build_log_rag_query(job, analysis)
    rag_context = _mask_sensitive_text(log_rag.build_context(job.job_id, rag_query))
    messages = _build_log_remediation_messages(job, analysis)
    return messages, rag_query, rag_context

def _build_log_diagnosis(analysis: dict) -> dict:
    evidence = []
    for file in analysis.get("files", []):
        for line in (file.get("significant_lines") or [])[:5]:
            evidence.append(f"{file.get('filename')}: {line}")
        if len(evidence) >= 8:
            break

    combined = "\n".join(evidence).lower()
    if "expecting ',' delimiter" in combined:
        cause = "생성된 JSON/YAML 형태의 결과에서 쉼표(,) 구분자가 빠져 파싱에 실패했습니다."
        action = "LLM Fix는 오류 위치 주변의 항목 구분을 보정하고, 올바른 Ansible YAML 구조로 다시 생성합니다."
    elif "could not find expected ':'" in combined or "mapping values are not allowed" in combined:
        cause = "YAML 키/값 구문 또는 들여쓰기 구조가 깨져 Ansible이 파일을 읽지 못했습니다."
        action = "LLM Fix는 들여쓰기와 키/값 구분자를 정리해 실행 가능한 Playbook 구조로 다시 작성합니다."
    elif "conflicting action statements" in combined:
        cause = "하나의 Ansible task 안에 서로 충돌하는 모듈/action이 같이 선언되었습니다."
        action = "LLM Fix는 task를 분리하거나 모듈 선언을 하나로 정리합니다."
    elif "unreachable" in combined:
        cause = "대상 서버에 SSH 또는 네트워크 접근이 되지 않아 작업을 실행하지 못했습니다."
        action = "LLM Fix는 Playbook 수정과 함께 접근 실패 근거를 보여주며, 인벤토리/SSH 설정 확인이 필요합니다."
    elif analysis.get("error_count", 0) > 0:
        cause = "수집된 로그에서 오류 패턴이 감지되어 작업 결과에 문제가 있는 상태입니다."
        action = "LLM Fix는 오류 로그와 기존 Playbook을 함께 분석해 수정안을 생성합니다."
    elif analysis.get("warning_count", 0) > 0:
        cause = "수집된 로그에 경고가 포함되어 있어 개선 또는 확인이 필요합니다."
        action = "LLM Fix는 경고 내용을 바탕으로 더 안전한 Playbook 수정안을 생성합니다."
    else:
        cause = "명확한 오류 패턴은 감지되지 않았지만 로그 기반 검토를 진행합니다."
        action = "LLM Fix는 최근 로그와 현재 Playbook을 비교해 필요한 변경 사항을 확인합니다."

    return {
        "cause": cause,
        "evidence": evidence,
        "action": action,
    }

def _stream_event(event: str, payload: dict) -> str:
    return json.dumps({"event": event, **payload}, ensure_ascii=False) + "\n"

def _stream_ansible_response(
    *,
    request: Request,
    db: Session,
    job: Job,
    action: str,
    inventory_path: Path,
    playbook_path: Path,
) -> StreamingResponse:
    actor = activity_log.actor_from_request(request)

    async def event_stream():
        completion = None
        status_text = "failed"
        transcript_path = str(artifacts.job_dir(job.job_id) / f"{action}.log")
        activity_log.record(
            db,
            actor=actor,
            action=f"job-{action}-start",
            target=job.group_name,
            prompt=job.prompt,
            job_id=job.job_id,
            status="started",
            detail={"inventory": job.inventory},
            transcript_path=transcript_path,
        )
        try:
            yield _stream_event(
                "execution_start",
                {
                    "message": f"Starting Ansible {action}",
                    "job_id": job.job_id,
                    "action": action,
                    "inventory_path": str(inventory_path),
                    "playbook_path": str(playbook_path),
                },
            )

            if action == "run":
                running_job = service.mark_running(db, job)
                yield _stream_event(
                    "job_updated",
                    {
                        "message": "Job marked as running",
                        "job": _to_response(running_job).model_dump(mode="json"),
                    },
                )

            stream = (
                executor.stream_dryrun(job.job_id, inventory_path, playbook_path)
                if action == "dryrun"
                else executor.stream_run(job.job_id, inventory_path, playbook_path)
            )
            async for item in stream:
                event_name = str(item.get("event", "execution_event"))
                payload = {key: value for key, value in item.items() if key != "event"}
                if event_name == "command_complete":
                    completion = payload
                yield _stream_event(event_name, payload)

            if completion is None:
                summary = f"Ansible {action} finished without a completion event"
                updated_job = (
                    service.save_dryrun_summary(db, job, summary, False)
                    if action == "dryrun"
                    else service.save_run_summary(db, job, summary, False)
                )
                yield _stream_event(
                    "job_updated",
                    {
                        "message": summary,
                        "job": _to_response(updated_job).model_dump(mode="json"),
                        "summary": summary,
                        "ok": False,
                    },
                )
                yield _stream_event("error", {"message": summary})
                return

            summary = str(completion.get("summary") or f"Ansible {action} finished")
            ok = bool(completion.get("ok"))
            updated_job = (
                service.save_dryrun_summary(db, job, summary, ok)
                if action == "dryrun"
                else service.save_run_summary(db, job, summary, ok)
            )
            yield _stream_event(
                "job_updated",
                {
                    "message": f"Saved Ansible {action} result",
                    "job": _to_response(updated_job).model_dump(mode="json"),
                    "summary": summary,
                    "ok": ok,
                },
            )
            yield _stream_event("done", {"message": f"Ansible {action} complete", "ok": ok})
            status_text = "completed" if ok else "failed"
        except Exception as exc:
            summary = f"Ansible {action} failed: {exc}"
            artifacts.write_text(job.job_id, f"{action}-stream-error.log", str(exc))
            try:
                updated_job = (
                    service.save_dryrun_summary(db, job, summary, False)
                    if action == "dryrun"
                    else service.save_run_summary(db, job, summary, False)
                )
                yield _stream_event(
                    "job_updated",
                    {
                        "message": summary,
                        "job": _to_response(updated_job).model_dump(mode="json"),
                        "summary": summary,
                        "ok": False,
                    },
                )
            except Exception:
                pass
            yield _stream_event("error", {"message": summary})
        finally:
            activity_log.record(
                db,
                actor=actor,
                action=f"job-{action}",
                target=job.group_name,
                prompt=job.prompt,
                job_id=job.job_id,
                status=status_text,
                detail={"summary": completion or {}},
                transcript_path=transcript_path,
            )

    return StreamingResponse(
        event_stream(),
        media_type="application/x-ndjson",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )

def _save_generated_result(db: Session, job: Job, llm_result: SimpleNamespace | object) -> Job:
    artifacts.write_json(job.job_id, "llm_raw_response.json", llm_result.raw_response)

    if llm_result.files:
        return service.save_generated_bundle(
            db,
            job,
            llm_result.files,
            summary=llm_result.summary or "Role bundle generated",
            site_yaml_preview=llm_result.playbook_yaml or "",
        )

    return service.save_generated_yaml(
        db,
        job,
        llm_result.playbook_yaml,
        summary=llm_result.summary or "Playbook generated",
    )

def _save_generation_failure(db: Session, job: Job, payload: JobCreateRequest, exc: Exception) -> Job:
    artifacts.clear_generated_content(job.job_id)
    artifacts.write_text(job.job_id, "llm_error.log", str(exc))
    job.generated_yaml = ""
    job.status = JobStatus.FAILED.value
    job.summary = "LLM 생성 실패: 실행 가능한 플레이북이 없습니다. 다시 생성하세요."
    db.add(job)
    db.commit()
    db.refresh(job)
    return job

@router.get("", response_model=list[JobListItem])
def list_jobs(db: Session = Depends(get_db)) -> list[JobListItem]:
    jobs = service.list_jobs(db)
    return [JobListItem(job_id=j.job_id, title=j.title, inventory=j.inventory, group_name=j.group_name, status=j.status, created_at=j.created_at) for j in jobs]

@router.post("", response_model=JobResponse, status_code=status.HTTP_201_CREATED)
async def create_job(payload: JobCreateRequest, db: Session = Depends(get_db)) -> JobResponse:
    try:
        job = service.create_job(db, payload)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    try:
        messages = prompt_builder.build_messages(job)
        llm_result = await llm_client.generate(messages)
        artifacts.write_json(job.job_id, "llm_raw_response.json", llm_result.raw_response)

        if llm_result.files:
            job = service.save_generated_bundle(
                db,
                job,
                llm_result.files,
                summary=llm_result.summary or "Role bundle 생성 완료",
                site_yaml_preview=llm_result.playbook_yaml or "",
            )
        else:
            job = service.save_generated_yaml(
                db,
                job,
                llm_result.playbook_yaml,
                summary=llm_result.summary or "플레이북 생성 완료",
            )
    except Exception as exc:
        job = _save_generation_failure(db, job, payload, exc)
        raise HTTPException(status_code=502, detail={
            "message": "LLM 생성에 실패했습니다. 다시 생성하세요.",
            "job_id": job.job_id, "status": job.status,
        }) from exc

    return _to_response(job)

@router.post("/stream")
async def stream_create_job(request: Request, payload: JobCreateRequest, db: Session = Depends(get_db)) -> StreamingResponse:
    actor = activity_log.actor_from_request(request)

    async def event_stream():
        job = None
        try:
            yield _stream_event("start", {"message": "Starting playbook generation"})
            try:
                job = service.create_job(db, payload)
            except ValueError as exc:
                yield _stream_event("error", {"message": str(exc)})
                return

            yield _stream_event(
                "job_created",
                {
                    "message": "Created job record",
                    "job_id": job.job_id,
                    "title": job.title,
                    "inventory": job.inventory,
                    "group_name": job.group_name,
                },
            )
            activity_log.record(
                db,
                actor=actor,
                action="job-generate-start",
                target=job.group_name,
                prompt=job.prompt,
                job_id=job.job_id,
                status="started",
                detail={"title": job.title, "inventory": job.inventory, "constraints": payload.constraints},
            )

            yield _stream_event(
                "plan",
                {
                    "message": "Prepared no-code generation plan",
                    "target": f"{job.inventory}/{job.group_name}",
                    "output_mode": getattr(job, "output_mode", payload.output_mode),
                    "safety": [
                        "hosts: all is blocked",
                        "validate and dry-run are required before approval",
                        "run requires explicit approval after dry-run",
                    ],
                    "constraints": payload.constraints,
                },
            )

            recent_activity = activity_log.list_recent(db, actor=actor, limit=8)
            activity_context = activity_log.summarize_text(recent_activity, max_chars=4000)
            messages = prompt_builder.build_messages(job, activity_context=activity_context)
            yield _stream_event(
                "prompt",
                {
                    "message": "Built LLM playbook generation prompt",
                    "system": messages[0]["content"],
                    "user": messages[1]["content"],
                },
            )

            yield _stream_event("llm_request", {"message": "Calling LLM for playbook YAML"})
            content_parts = []
            chunk_count = 0
            async for delta in llm_client.stream_chat(
                messages,
                temperature=0.1,
                response_format={"type": "json_object"},
            ):
                content_parts.append(delta)
                chunk_count += 1
                yield _stream_event(
                    "llm_delta",
                    {"message": "LLM response chunk received", "delta": delta, "chunk_count": chunk_count},
                )

            content = "".join(content_parts)
            raw_response = {"stream": True, "content": content}
            artifacts.write_json(job.job_id, "llm_stream_raw_response.json", raw_response)
            try:
                summary, playbook_yaml, files = llm_client._parse_content(content)
            except Exception as first_exc:
                preview = content.strip()
                if len(preview) > 1200:
                    preview = preview[:1200] + "..."
                yield _stream_event(
                    "llm_retry",
                    {
                        "message": f"Initial LLM response was not usable: {first_exc}. Retrying once without streaming.",
                        "preview": preview,
                    },
                )
                retry_messages = [
                    *messages,
                    {
                        "role": "user",
                        "content": (
                            "The previous response was not usable Ansible content. "
                            "Return JSON only using either playbook_yaml_lines for a single playbook "
                            "or files[] with site.yml and role files. The entrypoint must not be only '---'. "
                            "Include hosts, become, gather_facts, and either tasks or roles."
                        ),
                    },
                ]
                try:
                    retry_result = await llm_client.generate(retry_messages, stream=False)
                except Exception as exc:
                    raise ValueError(f"{first_exc}; retry failed: {exc}; LLM stream content preview: {preview}") from exc
                summary = retry_result.summary
                playbook_yaml = retry_result.playbook_yaml
                files = retry_result.files
                raw_response = {
                    "stream": True,
                    "content": content,
                    "retry_raw_response": retry_result.raw_response,
                }
                artifacts.write_json(job.job_id, "llm_stream_raw_response.json", raw_response)
            llm_result = SimpleNamespace(
                summary=summary,
                playbook_yaml=playbook_yaml,
                files=files,
                raw_response=raw_response,
            )
            yield _stream_event(
                "llm_response",
                {
                    "message": "LLM returned generated content",
                    "summary": llm_result.summary,
                    "playbook_yaml": llm_result.playbook_yaml,
                    "files": llm_result.files,
                },
            )

            updated_job = _save_generated_result(db, job, llm_result)
            yield _stream_event(
                "saved",
                {
                    "message": "Saved generated playbook",
                    "job": _to_response(updated_job).model_dump(mode="json"),
                    "summary": llm_result.summary,
                    "playbook_yaml": llm_result.playbook_yaml,
                    "files": llm_result.files,
                },
            )
            yield _stream_event("done", {"message": "Playbook generation complete"})
            activity_log.record(
                db,
                actor=actor,
                action="job-generate",
                target=job.group_name,
                prompt=job.prompt,
                job_id=job.job_id,
                status="completed",
                detail={"summary": llm_result.summary},
                transcript_path=str(artifacts.job_dir(job.job_id) / "llm_stream_raw_response.json"),
            )
        except Exception as exc:
            if job is not None:
                failed_job = _save_generation_failure(db, job, payload, exc)
                activity_log.record(
                    db,
                    actor=actor,
                    action="job-generate",
                    target=job.group_name,
                    prompt=job.prompt,
                    job_id=job.job_id,
                    status="failed",
                    detail=str(exc),
                    transcript_path=str(artifacts.job_dir(job.job_id) / "llm_error.log"),
                )
                yield _stream_event(
                    "error",
                    {
                        "message": f"LLM playbook generation failed: {exc}",
                        "job": _to_response(failed_job).model_dump(mode="json"),
                        "playbook_yaml": failed_job.generated_yaml or "",
                    },
                )
            else:
                yield _stream_event("error", {"message": f"LLM playbook generation failed: {exc}"})

    return StreamingResponse(
        event_stream(),
        media_type="application/x-ndjson",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )

@router.get("/{job_id}", response_model=JobResponse)
def get_job(job_id: str, db: Session = Depends(get_db)) -> JobResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    return _to_response(job)

@router.get("/{job_id}/artifacts/tree")
def get_job_artifact_tree(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    diagram = artifact_diagram.build(job.job_id)
    return {
        "job_id": job.job_id,
        "files": diagram["files"],
        "tree": diagram["tree"],
    }

@router.get("/{job_id}/artifacts/diagram")
def get_job_artifact_diagram(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    return artifact_diagram.build(job.job_id)

@router.get("/{job_id}/logs/analysis", response_model=JobLogAnalysisResponse)
def analyze_job_logs(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    return asdict(log_analyzer.analyze(job_id))

@router.post("/{job_id}/server-logs/collect", response_model=JobServerLogCollectionResponse)
def collect_job_server_logs(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")

    result = executor.collect_server_logs(job.job_id, inventory_path, job.group_name)
    return asdict(result)

@router.post("/{job_id}/node-status/collect", response_model=JobNodeStatusCollectionResponse)
def collect_job_node_status(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")

    result = executor.collect_node_status(job.job_id, inventory_path, job.group_name)
    return asdict(result)

@router.post("/{job_id}/logs/collect-analyze/stream")
async def stream_collect_analyze_job_logs(
    job_id: str,
    payload: ServerLogCollectAnalyzeRequest,
    db: Session = Depends(get_db),
) -> StreamingResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")

    try:
        remote_paths = _safe_remote_log_paths(payload.remote_paths)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc

    async def event_stream():
        try:
            yield _stream_event(
                "collect_playbook_created",
                {
                    "message": "Prepared Ansible log collection playbook",
                    "remote_paths": remote_paths,
                    "tail_lines": payload.tail_lines,
                },
            )

            collect_ok = False
            async for item in executor.stream_collect_server_logs(
                job.job_id,
                inventory_path,
                job.group_name,
                remote_paths,
                payload.tail_lines,
            ):
                if item.get("event") == "collect_complete":
                    collect_ok = bool(item.get("ok"))
                yield _stream_event(str(item.pop("event", "collect_event")), item)

            analysis = _masked_log_analysis(asdict(log_analyzer.analyze(job.job_id)))
            yield _stream_event(
                "analysis",
                {
                    "message": "Loaded collected log analysis",
                    "collect_ok": collect_ok,
                    "status": analysis.get("status"),
                    "log_count": analysis.get("log_count"),
                    "error_count": analysis.get("error_count"),
                    "warning_count": analysis.get("warning_count"),
                    "files": [
                        {
                            "filename": item.get("filename"),
                            "errors": item.get("error_count"),
                            "warnings": item.get("warning_count"),
                            "significant_lines": item.get("significant_lines", [])[:8],
                        }
                        for item in analysis.get("files", [])
                    ],
                },
            )

            if analysis.get("log_count", 0) == 0:
                yield _stream_event("error", {"message": "No collected log files were found for LLM analysis"})
                return

            messages = _build_log_analysis_messages(job, analysis, remote_paths, payload.analysis_goal)
            yield _stream_event("llm_request", {"message": "Calling LLM for log diagnosis"})
            content_parts = []
            async for delta in llm_client.stream_chat(messages, temperature=0.1):
                content_parts.append(delta)
                yield _stream_event("llm_delta", {"message": "LLM log diagnosis delta", "delta": delta})

            content = "".join(content_parts)
            artifacts.write_json(
                job.job_id,
                "llm_log_analysis_response.json",
                {
                    "remote_paths": remote_paths,
                    "analysis_goal": payload.analysis_goal,
                    "content": content,
                },
            )
            yield _stream_event("llm_response", {"message": "LLM log diagnosis complete", "content": content})
            yield _stream_event("done", {"message": "Log collection and analysis complete"})
        except Exception as exc:
            artifacts.write_text(job.job_id, "llm_log_analysis_error.log", str(exc))
            yield _stream_event("error", {"message": f"Log collection and analysis failed: {exc}"})

    return StreamingResponse(
        event_stream(),
        media_type="application/x-ndjson",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )

@router.post("/{job_id}/logs/vector-index", response_model=JobLogVectorIndexResponse)
def build_job_log_vector_index(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    result = executor.build_log_vector_index(job.job_id)
    response = asdict(result)
    if result.ok:
        try:
            synced = log_vector_store.sync_json_index(job.job_id)
            response["summary"] = f"{result.summary}; pgvector synced chunks={synced}"
        except Exception as exc:
            response["summary"] = f"{result.summary}; pgvector sync skipped: {exc}"
    return response

@router.get("/{job_id}/logs/rag-context", response_model=JobLogRagContextResponse)
def get_job_log_rag_context(job_id: str, db: Session = Depends(get_db)) -> dict:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    analysis = asdict(log_analyzer.analyze(job.job_id))
    rag_query = _build_log_rag_query(job, analysis)
    rag_context = _mask_sensitive_text(log_rag.build_context(job.job_id, rag_query))
    return {
        "job_id": job.job_id,
        "query": rag_query,
        "context": rag_context,
        "context_available": bool(rag_context),
    }

@router.post("/{job_id}/logs/remediate", response_model=JobLogRemediationResponse)
async def remediate_job_from_logs(job_id: str, db: Session = Depends(get_db)) -> dict:
    llm_client = remediation_client
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    analysis = _masked_log_analysis(asdict(log_analyzer.analyze(job_id)))
    if analysis["log_count"] == 0:
        raise HTTPException(status_code=400, detail="No log files found for this job")

    try:
        messages = _build_log_remediation_messages(job, analysis)
        llm_result = await llm_client.generate(messages)
        artifacts.write_json(job.job_id, "llm_log_fix_raw_response.json", llm_result.raw_response)

        summary = llm_result.summary or "LLM log remediation generated"
        if llm_result.files:
            job = service.save_generated_bundle(
                db,
                job,
                llm_result.files,
                summary=summary,
                site_yaml_preview=llm_result.playbook_yaml or "",
            )
        else:
            job = service.save_generated_yaml(db, job, llm_result.playbook_yaml, summary=summary)

        artifacts.write_json(
            job.job_id,
            "llm_log_fix_response.json",
            {"summary": summary, "playbook_yaml": llm_result.playbook_yaml, "files": llm_result.files},
        )
    except Exception as exc:
        artifacts.write_text(job.job_id, "llm_log_fix_error.log", str(exc))
        raise HTTPException(status_code=502, detail=f"LLM log remediation failed: {exc}") from exc

    return {
        "job": _to_response(job),
        "summary": summary,
        "playbook_yaml": llm_result.playbook_yaml,
        "files": llm_result.files,
    }

@router.post("/{job_id}/logs/remediate/stream")
async def stream_remediate_job_from_logs(job_id: str, db: Session = Depends(get_db)) -> StreamingResponse:
    llm_client = remediation_client
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")

    async def event_stream():
        try:
            yield _stream_event("start", {"message": "Starting LLM log remediation", "job_id": job.job_id})

            analysis = _masked_log_analysis(asdict(log_analyzer.analyze(job.job_id)))
            yield _stream_event(
                "analysis",
                {
                    "message": "Loaded job log analysis",
                    "status": analysis.get("status"),
                    "log_count": analysis.get("log_count"),
                    "error_count": analysis.get("error_count"),
                    "warning_count": analysis.get("warning_count"),
                    "files": [
                        {
                            "filename": item.get("filename"),
                            "errors": item.get("error_count"),
                            "warnings": item.get("warning_count"),
                            "significant_lines": item.get("significant_lines", [])[:8],
                        }
                        for item in analysis.get("files", [])
                    ],
                },
            )

            if analysis["log_count"] == 0:
                yield _stream_event("error", {"message": "No log files found for this job"})
                return

            diagnosis = _build_log_diagnosis(analysis)
            yield _stream_event(
                "diagnosis",
                {
                    "message": "Detected likely root cause from logs",
                    **diagnosis,
                },
            )

            messages, rag_query, rag_context = _build_log_remediation_inputs(job, analysis)
            yield _stream_event(
                "rag",
                {
                    "message": "Retrieved RAG log context",
                    "query": rag_query[:2000],
                    "context": rag_context[:8000] if rag_context else "",
                    "context_available": bool(rag_context),
                },
            )
            yield _stream_event(
                "prompt",
                {
                    "message": "Built LLM messages",
                    "system": messages[0]["content"],
                    "user": messages[1]["content"][:12000],
                },
            )

            yield _stream_event("llm_request", {"message": "Calling LLM for corrected Ansible content"})
            content_parts = []
            async for delta in llm_client.stream_chat(
                messages,
                temperature=0.1,
                response_format={"type": "json_object"},
            ):
                content_parts.append(delta)
                yield _stream_event("llm_delta", {"message": "LLM streaming delta", "delta": delta})

            content = "".join(content_parts)
            summary, playbook_yaml, files = llm_client._parse_content(content)
            llm_result = SimpleNamespace(
                summary=summary,
                playbook_yaml=playbook_yaml,
                files=files,
                raw_response={"stream": True, "content": content},
            )
            artifacts.write_json(job.job_id, "llm_log_fix_raw_response.json", llm_result.raw_response)

            yield _stream_event(
                "llm_response",
                {
                    "message": "LLM returned remediation content",
                    "summary": llm_result.summary,
                    "playbook_yaml": llm_result.playbook_yaml,
                    "files": llm_result.files,
                },
            )

            summary = llm_result.summary or "LLM log remediation generated"
            if llm_result.files:
                updated_job = service.save_generated_bundle(
                    db,
                    job,
                    llm_result.files,
                    summary=summary,
                    site_yaml_preview=llm_result.playbook_yaml or "",
                )
            else:
                updated_job = service.save_generated_yaml(db, job, llm_result.playbook_yaml, summary=summary)

            artifacts.write_json(
                job.job_id,
                "llm_log_fix_response.json",
                {"summary": summary, "playbook_yaml": llm_result.playbook_yaml, "files": llm_result.files},
            )
            yield _stream_event(
                "saved",
                {
                    "message": "Saved corrected generated content",
                    "job": _to_response(updated_job).model_dump(mode="json"),
                    "summary": summary,
                    "playbook_yaml": llm_result.playbook_yaml,
                    "files": llm_result.files,
                },
            )
            yield _stream_event("done", {"message": "LLM log remediation complete"})
        except Exception as exc:
            artifacts.write_text(job.job_id, "llm_log_fix_error.log", str(exc))
            yield _stream_event("error", {"message": f"LLM log remediation failed: {exc}"})

    return StreamingResponse(
        event_stream(),
        media_type="application/x-ndjson",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )

@router.post("/{job_id}/validate", response_model=JobResponse)
def validate_job(job_id: str, db: Session = Depends(get_db)) -> JobResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    result = validator.validate(job.job_id)
    job = service.save_validation_summary(db, job, result.summary, result.ok)
    return _to_response(job)

@router.post("/{job_id}/dryrun", response_model=JobResponse)
def dryrun_job(job_id: str, db: Session = Depends(get_db)) -> JobResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    if job.status != JobStatus.VALIDATED.value:
        raise HTTPException(status_code=400, detail="Dry-run requires a successfully validated job")
    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")
    playbook_path = artifacts.resolve_playbook_entrypoint(job.job_id)
    result = executor.dryrun(job.job_id, inventory_path, playbook_path)
    job = service.save_dryrun_summary(db, job, result.summary, result.ok)
    return _to_response(job)

@router.post("/{job_id}/dryrun/stream")
def stream_dryrun_job(request: Request, job_id: str, db: Session = Depends(get_db)) -> StreamingResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    if job.status != JobStatus.VALIDATED.value:
        raise HTTPException(status_code=400, detail="Dry-run requires a successfully validated job")
    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")
    playbook_path = artifacts.resolve_playbook_entrypoint(job.job_id)
    if not playbook_path.exists():
        raise HTTPException(status_code=400, detail=f"Entrypoint playbook not found: {playbook_path}")
    return _stream_ansible_response(
        request=request,
        db=db,
        job=job,
        action="dryrun",
        inventory_path=inventory_path,
        playbook_path=playbook_path,
    )

@router.post("/{job_id}/approve", response_model=JobResponse)
def approve_job_run(job_id: str, db: Session = Depends(get_db)) -> JobResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    if job.status != JobStatus.DRYRUN_OK.value:
        raise HTTPException(status_code=400, detail="Run approval requires a successful dry-run first")
    job = service.approve_run(db, job)
    return _to_response(job)

@router.post("/{job_id}/run", response_model=JobResponse)
def run_job(job_id: str, db: Session = Depends(get_db)) -> JobResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    if job.status != JobStatus.APPROVED.value:
        raise HTTPException(status_code=400, detail="Run requires approval after a successful dry-run")
    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")
    playbook_path = artifacts.resolve_playbook_entrypoint(job.job_id)
    result = executor.run(job.job_id, inventory_path, playbook_path)
    job = service.save_run_summary(db, job, result.summary, result.ok)
    return _to_response(job)

@router.post("/{job_id}/run/stream")
def stream_run_job(request: Request, job_id: str, db: Session = Depends(get_db)) -> StreamingResponse:
    job = service.get_job(db, job_id)
    if not job:
        raise HTTPException(status_code=404, detail="Job not found")
    if job.status != JobStatus.APPROVED.value:
        raise HTTPException(status_code=400, detail="Run requires approval after a successful dry-run")
    inventory_path = _inventory_path(job)
    if not inventory_path.exists():
        raise HTTPException(status_code=400, detail=f"Inventory not found: {inventory_path}")
    playbook_path = artifacts.resolve_playbook_entrypoint(job.job_id)
    if not playbook_path.exists():
        raise HTTPException(status_code=400, detail=f"Entrypoint playbook not found: {playbook_path}")
    return _stream_ansible_response(
        request=request,
        db=db,
        job=job,
        action="run",
        inventory_path=inventory_path,
        playbook_path=playbook_path,
    )
