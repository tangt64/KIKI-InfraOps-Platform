from collections import Counter
from datetime import datetime, timedelta, timezone

from sqlalchemy import select
from app.models.job import Job
from fastapi import APIRouter, Depends, Form, HTTPException, Request
from fastapi.responses import HTMLResponse
from fastapi.templating import Jinja2Templates
from sqlalchemy.orm import Session
from app.core.config import get_settings
from app.core.db import get_db
from app.api.auth import require_platform_user
from app.services.job_service import JobService
from app.services.slm_agents import AgentLLMClient as LLMClient
from app.services.runtime_settings import LLMRuntimeSettings, PromptRuntimeSettings, RuntimeSettingsService
from app.services.observability_service import ObservabilityService
from app.services.system_prompts import DEFAULT_GENERATION_SYSTEM_PROMPT, DEFAULT_REMEDIATION_SYSTEM_PROMPT

router = APIRouter(tags=["ui"])
settings = get_settings()
templates = Jinja2Templates(directory="app/templates")
service = JobService()
runtime_settings = RuntimeSettingsService()
llm_client = LLMClient('assistant')
observability = ObservabilityService()

def _settings_context(request: Request, message: str = "") -> dict:
    return {
        "request": request,
        "llm": runtime_settings.get_llm_settings(),
        "prompts": runtime_settings.get_prompt_settings(),
        "message": message,
        "inventories": settings.inventory_list,
    }

@router.get("/", response_class=HTMLResponse)
def login_page(request: Request) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "login.html",
        {"app_name": settings.app_name, "active_page": "login"},
    )

@router.get("/dashboard", response_class=HTMLResponse)
def dashboard(request: Request, days: int = 7, db: Session = Depends(get_db),
              _: dict = Depends(require_platform_user)) -> HTMLResponse:
    days = 14 if days == 14 else 7
    now = datetime.now(timezone.utc)
    start = now.replace(hour=0, minute=0, second=0, microsecond=0) - timedelta(days=days - 1)
    series = { (start + timedelta(days=i)).date(): Counter() for i in range(days) }
    rows = db.execute(select(Job.created_at, Job.status).where(Job.created_at >= start))
    totals = Counter()
    for created, status in rows:
        day = created.astimezone(timezone.utc).date() if created.tzinfo else created.date()
        if day in series:
            category = "success" if status == "SUCCESS" else "failed" if status.endswith("FAILED") else "other"
            series[day][category] += 1
            totals[category] += 1

    health = Counter(node["health_status"] for node in observability.list_nodes(db))
    servers = health.total()
    alerts = health["warning"] + health["degraded"]
    faults = health["critical"] + health["unreachable"]
    counts = [health["healthy"], alerts, faults, servers - health["healthy"] - alerts - faults]
    recent = db.execute(select(Job.job_id, Job.title, Job.group_name, Job.inventory, Job.status,
                               Job.created_at).order_by(Job.created_at.desc(), Job.id.desc()).limit(6)).all()
    return templates.TemplateResponse(request, "dashboard.html", {
        "active_page": "dashboard", "jobs": recent, "days": days, "now": now,
        "series": series, "totals": totals, "counts": counts, "servers": servers,
        "peak": max(1, *(bucket.total() for bucket in series.values())),
    })


@router.get("/main", response_class=HTMLResponse)
def index(request: Request, _: dict = Depends(require_platform_user)) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "index.html",
        {
            "app_name": settings.app_name,
            "inventories": settings.inventory_list,
            "default_inventory": settings.default_inventory,
            "active_page": "main",
        },
    )

@router.get("/jobs", response_class=HTMLResponse)
def jobs_page(
    request: Request,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    return templates.TemplateResponse(request, "jobs.html", {"jobs": service.list_jobs(db), "active_page": "jobs"})

@router.get("/nodes", response_class=HTMLResponse)
def nodes_page(
    request: Request,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    nodes = observability.list_nodes(db)
    statuses = ("healthy", "warning", "critical", "degraded", "unreachable", "stale", "unknown")
    counts = {
        status: sum(1 for node in nodes if node["health_status"] == status)
        for status in statuses
    }
    return templates.TemplateResponse(
        request,
        "nodes.html",
        {
            "nodes": nodes,
            "collections": observability.list_collections(db, limit=20),
            "can_operate": _.get("role") in ("admin", "operator"),
            "can_manage_nodes": _.get("role") == "admin",
            "worker": observability.worker_status(db),
            "inventories": settings.inventory_list,
            "summary": {"total": len(nodes), **counts},
            "grafana_url": settings.grafana_url,
            "active_page": "nodes",
        },
    )


@router.get("/nodes/{node_id}", response_class=HTMLResponse)
def node_detail_page(
    request: Request,
    node_id: str,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    node = observability.get_node(db, node_id)
    if node is None:
        raise HTTPException(status_code=404, detail="Node not found")
    return templates.TemplateResponse(
        request,
        "node_detail.html",
        {
            "node": observability.node_to_dict(db, node),
            "snapshots": observability.list_snapshots(db, node_id, limit=100),
            "analyses": observability.list_analyses(db, node_id, limit=50),
            "grafana_url": settings.grafana_url,
            "active_page": "nodes",
        },
    )

@router.get("/rag", response_class=HTMLResponse)
def rag_page(
    request: Request,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "rag.html",
        {"jobs": service.list_jobs(db), "active_page": "rag"},
    )

@router.get("/terminal", response_class=HTMLResponse)
def terminal_page(request: Request, _: dict = Depends(require_platform_user)) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "terminal.html",
        {"active_page": "terminal", "app_name": settings.app_name},
    )

@router.get("/settings", response_class=HTMLResponse)
def settings_page(request: Request, _: dict = Depends(require_platform_user)) -> HTMLResponse:
    context = _settings_context(request)
    context["active_page"] = "settings"
    return templates.TemplateResponse(request, "settings.html", context)

@router.post("/settings/llm", response_class=HTMLResponse)
async def save_llm_settings_page(
    request: Request,
    base_url: str = Form(...),
    model: str = Form(...),
    api_key: str = Form(""),
    _: None = Depends(require_platform_user),
) -> HTMLResponse:
    current = runtime_settings.get_llm_settings()
    runtime_settings.save_llm_settings(
        LLMRuntimeSettings(
            base_url=base_url.rstrip("/"),
            api_key=api_key.strip() or current.api_key,
            model=model.strip(),
        )
    )
    context = _settings_context(request, "LLM settings saved.")
    context["active_page"] = "settings"
    return templates.TemplateResponse(request, "settings.html", context)

@router.post("/settings/prompts", response_class=HTMLResponse)
async def save_prompt_settings_page(
    request: Request,
    generation_system_prompt: str = Form(""),
    remediation_system_prompt: str = Form(""),
    _: None = Depends(require_platform_user),
) -> HTMLResponse:
    runtime_settings.save_prompt_settings(
        PromptRuntimeSettings(
            generation_system_prompt=generation_system_prompt.strip() or DEFAULT_GENERATION_SYSTEM_PROMPT,
            remediation_system_prompt=remediation_system_prompt.strip() or DEFAULT_REMEDIATION_SYSTEM_PROMPT,
        )
    )
    context = _settings_context(request, "System prompts saved.")
    context["active_page"] = "settings"
    return templates.TemplateResponse(request, "settings.html", context)

@router.get("/prompt", response_class=HTMLResponse)
def prompt_page(request: Request, _: dict = Depends(require_platform_user)) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "prompt.html",
        {
            "system_prompt": "",
            "prompt": "",
            "temperature": 0.2,
            "response": "Prompt result will appear here.",
            "active_page": "prompt",
        },
    )

@router.post("/prompt", response_class=HTMLResponse)
async def run_prompt_page(
    request: Request,
    system_prompt: str = Form(""),
    prompt: str = Form(...),
    temperature: float = Form(0.2),
    _: None = Depends(require_platform_user),
) -> HTMLResponse:
    messages = []
    if system_prompt.strip():
        messages.append({"role": "system", "content": system_prompt.strip()})
    messages.append({"role": "user", "content": prompt})

    try:
        result = await llm_client.chat(messages, temperature=temperature)
        response_text = result.content
    except Exception as exc:
        response_text = f"ERROR: LLM 호출 중 오류가 발생했습니다.\n{exc}"

    return templates.TemplateResponse(
        request,
        "prompt.html",
        {
            "system_prompt": system_prompt,
            "prompt": prompt,
            "temperature": temperature,
            "response": response_text,
            "active_page": "prompt",
        },
    )

@router.get("/jobs/{job_id}", response_class=HTMLResponse)
def job_detail_page(
    request: Request,
    job_id: str,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "job_detail.html",
        {"job": service.get_job(db, job_id), "active_page": "jobs"},
    )

@router.get("/jobs/{job_id}/logs", response_class=HTMLResponse)
def job_logs_page(
    request: Request,
    job_id: str,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_user),
) -> HTMLResponse:
    return templates.TemplateResponse(
        request,
        "job_logs.html",
        {"job": service.get_job(db, job_id), "active_page": "rag"},
    )
