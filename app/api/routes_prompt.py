import json

from fastapi import APIRouter, Depends, HTTPException, Request
from fastapi.responses import StreamingResponse
import httpx
from sqlalchemy.orm import Session

from app.core.db import get_db
from app.api.auth import require_platform_user
from app.models.schemas import PromptRunRequest, PromptRunResponse
from app.services.activity_log import ActivityLogService
from app.services.slm_agents import AgentLLMClient as LLMClient
from app.services.runtime_settings import RuntimeSettingsService


router = APIRouter(prefix="/api/prompt", tags=["prompt"], dependencies=[Depends(require_platform_user)])
llm_client = LLMClient('assistant')
activity_log = ActivityLogService()


@router.get("/status")
async def prompt_status() -> dict:
    config = RuntimeSettingsService().get_llm_settings()
    try:
        async with httpx.AsyncClient(timeout=5) as client:
            response = await client.get(
                config.base_url.rstrip("/") + "/models",
                headers={"Authorization": f"Bearer {config.api_key}"} if config.api_key else {},
            )
            response.raise_for_status()
            models = response.json().get("data", [])
            matched = any(item.get("id") == config.model for item in models)
        return {"connected": matched, "model": config.model,
                "message": "모델 연결됨" if matched else "설정한 모델이 없습니다. 관리자에게 모델 설정 확인을 요청하세요."}
    except (httpx.HTTPError, ValueError, AttributeError, TypeError):
        return {"connected": False, "model": config.model,
                "message": "LLM 서버에 연결할 수 없습니다. 모델 서버를 실행한 뒤 다시 확인하세요."}


def _build_messages(payload: PromptRunRequest) -> list[dict[str, str]]:
    messages = []
    if payload.system_prompt.strip():
        messages.append({"role": "system", "content": payload.system_prompt.strip()})
    messages.append({"role": "user", "content": payload.prompt})
    return messages


def _stream_event(event: str, payload: dict) -> str:
    return json.dumps({"event": event, **payload}, ensure_ascii=False) + "\n"


@router.post("/run", response_model=PromptRunResponse)
async def run_prompt(request: Request, payload: PromptRunRequest, db: Session = Depends(get_db)) -> PromptRunResponse:
    messages = _build_messages(payload)
    actor = activity_log.actor_from_request(request)

    try:
        result = await llm_client.chat(messages, temperature=payload.temperature)
    except httpx.HTTPError as exc:
        activity_log.record(
            db,
            actor=actor,
            action="prompt-run",
            target="llm",
            prompt=payload.prompt,
            status="failed",
            detail=str(exc),
        )
        raise HTTPException(status_code=502, detail=f"LLM request failed: {exc}") from exc

    activity_log.record(
        db,
        actor=actor,
        action="prompt-run",
        target="llm",
        prompt=payload.prompt,
        status="completed",
        detail={"response_chars": len(result.content or "")},
    )
    return PromptRunResponse(content=result.content, raw_response=result.raw_response)


@router.post("/run/stream")
async def stream_prompt(request: Request, payload: PromptRunRequest, db: Session = Depends(get_db)) -> StreamingResponse:
    messages = _build_messages(payload)
    actor = activity_log.actor_from_request(request)

    async def event_stream():
        status = "failed"
        content_parts = []
        try:
            yield _stream_event("start", {"message": "Starting prompt stream"})
            async for delta in llm_client.stream_chat(messages, temperature=payload.temperature):
                content_parts.append(delta)
                yield _stream_event("delta", {"delta": delta})
            status = "completed"
            yield _stream_event("done", {"message": "Prompt stream complete"})
        except httpx.HTTPError as exc:
            yield _stream_event("error", {"message": f"LLM request failed: {exc}"})
        except Exception as exc:
            yield _stream_event("error", {"message": f"Prompt stream failed: {exc}"})
        finally:
            activity_log.record(
                db,
                actor=actor,
                action="prompt-stream",
                target="llm",
                prompt=payload.prompt,
                status=status,
                detail={"response_chars": len("".join(content_parts))},
            )

    return StreamingResponse(
        event_stream(),
        media_type="application/x-ndjson",
        headers={"Cache-Control": "no-cache", "X-Accel-Buffering": "no"},
    )
