from fastapi import APIRouter, Depends, HTTPException, Request
from fastapi.templating import Jinja2Templates
from pydantic import BaseModel, Field
from sqlalchemy.orm import Session
from app.api.auth import require_platform_user
from app.core.db import get_db
from app.services.job_service import JobService
from app.services.slm_agents import AgentWorkflow, ROLES, TOOLS

router = APIRouter(tags=['agents'])
workflow = AgentWorkflow()
templates = Jinja2Templates(directory='app/templates')
active_owners = set()


class AgentRequest(BaseModel):
    question: str = Field(min_length=1, max_length=3000)
    job_id: str = Field(default='', max_length=80, pattern=r'^[a-zA-Z0-9_-]*$')
    tool: str = Field(default='auto', max_length=64)


@router.get('/agents')
def agents_page(request: Request, user=Depends(require_platform_user)):
    return templates.TemplateResponse(request, 'agents.html', {
        'active_page':'agents', 'roles':ROLES, 'tools':TOOLS,
        'available':workflow.available(''), 'can_run':user['role'] in {'admin','operator'},
    })


@router.get('/api/agents/runs')
def list_runs(user=Depends(require_platform_user)):
    return {'items':workflow.store.list(user['username'])}


@router.post('/api/agents/run')
async def run_agent(payload: AgentRequest, user=Depends(require_platform_user), db: Session=Depends(get_db)):
    if not payload.question.strip():
        raise HTTPException(422, '질문을 입력하세요.')
    if payload.job_id and JobService().get_job(db, payload.job_id) is None:
        raise HTTPException(404, 'Job not found')
    if payload.tool != 'auto' and payload.tool not in workflow.available(payload.job_id):
        raise HTTPException(400, '선택한 도구에는 작업 ID 또는 관리자의 연결 설정이 필요합니다.')
    owner = user['username']
    if owner in active_owners:
        raise HTTPException(409, '이미 실행 중인 에이전트 작업이 있습니다.')
    active_owners.add(owner)
    try:
        return await workflow.run(owner, payload.question, payload.job_id, payload.tool)
    finally:
        active_owners.discard(owner)
