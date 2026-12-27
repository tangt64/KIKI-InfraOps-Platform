from datetime import UTC, datetime
from typing import Literal

from fastapi import APIRouter, Depends, HTTPException, Request, Response
from pydantic import BaseModel, Field, SecretStr
from sqlalchemy.orm import Session

from app.api.auth import require_platform_user
from app.core.db import get_db
from app.models.schemas import JobCreateRequest
from app.services.activity_log import ActivityActor, ActivityLogService
from app.services.job_service import JobService
from app.services.node_ssh import NodeSSHError, NodeSSHService
from app.services.observability_service import ObservabilityService

router = APIRouter(tags=['node-ssh'])
ssh = NodeSSHService()
nodes = ObservabilityService()
jobs = JobService()
audit = ActivityLogService()


class NodeSSHRequest(BaseModel):
    auth_mode: Literal['password', 'controller_key'] = 'password'
    password: SecretStr = SecretStr('')
    hours: int = Field(default=24, ge=1, le=168)
    lines: int = Field(default=300, ge=1, le=2000)


def perform(node_id, payload, request, response, db, user, collect):
    response.headers['Cache-Control'] = 'no-store'
    node = nodes.get_node(db, node_id)
    if node is None:
        raise HTTPException(404, '등록된 서버가 없습니다. 인벤토리를 동기화하세요.')
    password = payload.password.get_secret_value() if payload.auth_mode == 'password' else ''
    if payload.auth_mode == 'password' and not password:
        raise HTTPException(400, '일회성 SSH 비밀번호를 입력하세요.')
    if password and request.url.scheme != 'https' and request.url.hostname not in ('127.0.0.1', 'localhost', '::1'):
        raise HTTPException(400, '비밀번호 입력은 HTTPS 또는 로컬 미리보기에서만 허용됩니다.')
    action = 'node-journal-collect' if collect else 'node-ssh-test'
    try:
        target = ssh.resolve(node.inventory, node.hostname)
        output = ssh.execute(target, password, collect=collect, hours=payload.hours, lines=payload.lines)
    except NodeSSHError as error:
        audit.record(db, action=action, actor=ActivityActor(username=user['username']),
                     target=node_id, status='failed', detail={'reason': str(error)})
        raise HTTPException(400, str(error)) from None
    finally:
        password = ''
        payload.password = SecretStr('')
    result = {'ok': True, 'node_id': node_id, 'message': 'SSH 연결 및 시스템 저널 읽기 확인 완료'}
    job_id = ''
    if collect:
        job = jobs.create_job(db, JobCreateRequest(
            title=f'{node.hostname} journald 수집', inventory=node.inventory,
            group_name=node.hostname, prompt='선택한 서버의 수집된 시스템 저널을 근거로 원인을 분석하세요.',
            constraints=['읽기 전용 수집', '자동 조치 금지']))
        job_id = job.job_id
        jobs.artifacts.write_text(job_id, 'server-system-logs.log', output)
        jobs.artifacts.write_json(job_id, 'journal-collection.json', {
            'node_id': node_id, 'host': target.host, 'port': target.port,
            'hours': payload.hours, 'line_limit': payload.lines,
            'collected_at': datetime.now(UTC).isoformat(), 'redacted': True,
        })
        job.status = 'SUCCESS'
        job.summary = '단일 서버 journald 수집 완료 (인프라 변경 없음)'
        db.add(job)
        db.commit()
        result.update(message=job.summary, job_id=job_id, analysis_url=f'/rag?job_id={job_id}',
                      line_count=len(output.splitlines()))
    audit.record(db, action=action, actor=ActivityActor(username=user['username']),
                 target=node_id, job_id=job_id, detail={'auth_mode': payload.auth_mode})
    return result


@router.post('/api/nodes/{node_id}/ssh/test')
def test_node_ssh(node_id: str, payload: NodeSSHRequest, request: Request, response: Response,
                  db: Session = Depends(get_db), user: dict = Depends(require_platform_user)):
    return perform(node_id, payload, request, response, db, user, False)


@router.post('/api/nodes/{node_id}/ssh/collect')
def collect_node_journal(node_id: str, payload: NodeSSHRequest, request: Request, response: Response,
                         db: Session = Depends(get_db), user: dict = Depends(require_platform_user)):
    return perform(node_id, payload, request, response, db, user, True)
