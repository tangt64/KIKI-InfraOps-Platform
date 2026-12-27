import asyncio
import json
import re
import shlex
from datetime import datetime
from pathlib import Path

from fastapi import APIRouter, WebSocket, WebSocketDisconnect

from app.api.auth import platform_identity_for_token
from app.core.db import SessionLocal
from app.services.activity_log import ActivityActor, ActivityLogService
from app.services.ansible_command import AnsibleCommand
from app.services.artifact_store import ArtifactStore
from app.services.executor import ExecutorService
from app.services.job_service import JobService
from app.core.constants import JobStatus


router = APIRouter(tags=["terminal"])
activity = ActivityLogService()
jobs = JobService()
artifacts = ArtifactStore()
executor = ExecutorService()


def _actor_from_websocket(websocket: WebSocket) -> ActivityActor:
    token = websocket.cookies.get("kiki_user_token", "")
    username = websocket.cookies.get("kiki_username", "")
    return ActivityActor(username=username or "", user_token_hint=ActivityLogService._token_hint(token))


def _safe_session_id() -> str:
    return datetime.utcnow().strftime("%Y%m%d%H%M%S%f")


async def _send(websocket: WebSocket, event: str, **payload) -> None:
    await websocket.send_text(json.dumps({"event": event, **payload}, ensure_ascii=False))


async def _run_process(command: list[str], cwd: str | None, websocket: WebSocket, transcript: list[str]) -> int:
    await _send(websocket, "command_start", command=command)
    transcript.append("$ " + " ".join(shlex.quote(part) for part in command))
    try:
        proc = await asyncio.create_subprocess_exec(
            *command,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.STDOUT,
            cwd=cwd,
        )
    except FileNotFoundError:
        line = f"command not found: {command[0]}"
        transcript.append(line)
        await _send(websocket, "stdout", line=line)
        return 127

    assert proc.stdout is not None
    while True:
        raw = await proc.stdout.readline()
        if not raw:
            break
        line = raw.decode("utf-8", errors="replace").rstrip("\r\n")
        transcript.append(line)
        await _send(websocket, "stdout", line=line)
    return_code = await proc.wait()
    await _send(websocket, "command_complete", return_code=return_code)
    transcript.append(f"[exit {return_code}]")
    return return_code


async def _run_job_stream(action: str, job_id: str, websocket: WebSocket, transcript: list[str]) -> int:
    db = SessionLocal()
    try:
        job = jobs.get_job(db, job_id)
        if job is None:
            transcript.append("job not found")
            await _send(websocket, "stdout", line="job not found")
            return 2
        if action == "dryrun" and job.status != JobStatus.VALIDATED.value:
            transcript.append("dry-run requires a validated job")
            await _send(websocket, "stdout", line="dry-run requires a validated job")
            return 2
        if action == "run" and job.status != JobStatus.APPROVED.value:
            transcript.append("run requires approval after a successful dry-run")
            await _send(websocket, "stdout", line="run requires approval after a successful dry-run")
            return 2
        inventory_path = Path("inventories") / job.inventory / "hosts.yml"
        playbook_path = artifacts.playbook_path(job)
        if action == "dryrun":
            stream = executor.stream_dryrun(job.job_id, inventory_path, playbook_path)
        else:
            jobs.mark_running(db, job)
            stream = executor.stream_run(job.job_id, inventory_path, playbook_path)
        return_code = 0
        async for item in stream:
            if item.get("event") == "ansible_stdout":
                line = str(item.get("line", ""))
                transcript.append(line)
                await _send(websocket, "stdout", line=line)
            elif item.get("event") == "command_start":
                command = item.get("command") or []
                transcript.append("$ " + " ".join(shlex.quote(str(part)) for part in command))
                await _send(websocket, "command_start", command=command)
            elif item.get("event") == "command_complete":
                return_code = int(item.get("return_code") or 0)
                transcript.append(f"[exit {return_code}] {item.get('summary') or ''}".strip())
                await _send(websocket, "command_complete", return_code=return_code, summary=item.get("summary"))
        if action == "dryrun":
            jobs.save_dryrun_summary(db, job, "Dry-run succeeded" if return_code == 0 else "Dry-run failed", return_code == 0)
        else:
            jobs.save_run_summary(db, job, "Run succeeded" if return_code == 0 else "Run failed", return_code == 0)
        return return_code
    finally:
        db.close()


async def _handle_command(text: str, websocket: WebSocket, transcript: list[str]) -> tuple[str, str, int]:
    command_text = text.strip()
    if not command_text:
        return "noop", "", 0
    if command_text in {"help", "?"}:
        lines = [
            "지원 명령:",
            "  help",
            "  ansible --version",
            "  kubectl version",
            "  openstack --version",
            "  job dryrun <job_id>",
            "  job run <job_id>",
            "자유 shell은 비활성화되어 있습니다.",
        ]
        for line in lines:
            transcript.append(line)
            await _send(websocket, "stdout", line=line)
        return "terminal-help", "terminal", 0

    try:
        parts = shlex.split(command_text)
    except ValueError as exc:
        await _send(websocket, "stdout", line=f"parse error: {exc}")
        return "terminal-parse-error", "terminal", 2

    ansible = AnsibleCommand()
    if parts == ["ansible", "--version"]:
        rc = await _run_process(ansible.playbook(["--version"]), ansible.subprocess_cwd(), websocket, transcript)
        return "terminal-ansible-version", "ansible", rc
    if parts == ["kubectl", "version"]:
        rc = await _run_process(["kubectl", "version", "--client=true"], None, websocket, transcript)
        return "terminal-kubectl-version", "k8s", rc
    if parts == ["openstack", "--version"]:
        rc = await _run_process(["openstack", "--version"], None, websocket, transcript)
        return "terminal-openstack-version", "openstack", rc

    if len(parts) == 3 and parts[0] == "job" and parts[1] in {"dryrun", "run"}:
        job_id = parts[2]
        if not re.fullmatch(r"[A-Za-z0-9_.:-]+", job_id):
            await _send(websocket, "stdout", line="invalid job id")
            return "terminal-invalid-job", "job", 2
        rc = await _run_job_stream(parts[1], job_id, websocket, transcript)
        return f"terminal-job-{parts[1]}", job_id, rc

    await _send(websocket, "stdout", line="허용되지 않은 명령입니다. help를 입력하세요.")
    return "terminal-denied", "terminal", 126


@router.websocket("/ws/terminal")
async def terminal_ws(websocket: WebSocket):
    actor = _actor_from_websocket(websocket)
    identity = platform_identity_for_token(websocket.cookies.get("kiki_user_token", ""))
    await websocket.accept()
    if identity is None:
        await _send(websocket, "error", message="로그인이 필요합니다.")
        await websocket.close(code=1008)
        return
    if identity["role"] not in {"admin", "operator"}:
        await _send(websocket, "error", message="Operator role is required")
        await websocket.close(code=1008)
        return

    session_id = _safe_session_id()
    transcript: list[str] = []
    transcript_path = activity.transcript_dir() / f"terminal-{session_id}.log"
    await _send(websocket, "ready", session_id=session_id)

    try:
        while True:
            raw = await websocket.receive_text()
            payload = json.loads(raw)
            command_text = str(payload.get("command") or "")
            transcript.append("")
            transcript.append(f"> {command_text}")
            action, target, return_code = await _handle_command(command_text, websocket, transcript)
            transcript_path.write_text("\n".join(transcript).strip() + "\n", encoding="utf-8")
            db = SessionLocal()
            try:
                activity.record(
                    db,
                    actor=actor,
                    source="xterm",
                    action=action,
                    target=target,
                    prompt=command_text,
                    status="completed" if return_code == 0 else "failed",
                    detail={"return_code": return_code, "session_id": session_id},
                    transcript_path=str(transcript_path),
                )
            finally:
                db.close()
            await _send(websocket, "prompt")
    except WebSocketDisconnect:
        transcript_path.write_text("\n".join(transcript).strip() + "\n", encoding="utf-8")
