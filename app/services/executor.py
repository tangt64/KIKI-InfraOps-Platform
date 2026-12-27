import asyncio
import json
import os
import subprocess
from dataclasses import dataclass
from pathlib import Path
from typing import AsyncIterator

from app.services.ansible_command import AnsibleCommand
from app.services.artifact_store import ArtifactStore
from app.core.config import get_settings


@dataclass
class ExecutionResult:
    ok: bool
    summary: str
    log: str


class ExecutorService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()
        self.ansible = AnsibleCommand()
        self.settings = get_settings()

    def dryrun(self, job_id: str, inventory_path: Path, playbook_path: Path) -> ExecutionResult:
        cmd = self.ansible.playbook(
            ["-i", self.ansible.path_arg(inventory_path), self.ansible.path_arg(playbook_path), "--check", "--diff"]
        )
        return self._run_command(job_id, cmd, "dryrun.log", "Dry-run succeeded", "Dry-run failed")

    async def stream_dryrun(self, job_id: str, inventory_path: Path, playbook_path: Path) -> AsyncIterator[dict]:
        cmd = self.ansible.playbook(
            ["-i", self.ansible.path_arg(inventory_path), self.ansible.path_arg(playbook_path), "--check", "--diff"]
        )
        async for item in self._stream_command(job_id, cmd, "dryrun.log", "Dry-run succeeded", "Dry-run failed"):
            yield item

    def run(self, job_id: str, inventory_path: Path, playbook_path: Path) -> ExecutionResult:
        cmd = self.ansible.playbook(["-i", self.ansible.path_arg(inventory_path), self.ansible.path_arg(playbook_path)])
        return self._run_command(job_id, cmd, "run.log", "Run succeeded", "Run failed")

    async def stream_run(self, job_id: str, inventory_path: Path, playbook_path: Path) -> AsyncIterator[dict]:
        cmd = self.ansible.playbook(["-i", self.ansible.path_arg(inventory_path), self.ansible.path_arg(playbook_path)])
        async for item in self._stream_command(job_id, cmd, "run.log", "Run succeeded", "Run failed"):
            yield item

    def collect_server_logs(self, job_id: str, inventory_path: Path, group_name: str, tail_lines: int = 300) -> ExecutionResult:
        cmd = self._collect_server_logs_cmd(job_id, inventory_path, group_name, tail_lines)
        return self._run_command(job_id, cmd, "server-log-collect.log", "Server log collection succeeded", "Server log collection failed")

    def collect_node_status(self, job_id: str, inventory_path: Path, group_name: str) -> ExecutionResult:
        cmd = self.ansible.playbook([
            "-i",
            self.ansible.path_arg(inventory_path),
            self.ansible.path_arg("playbooks/collect-node-status.yml"),
            "-e",
            json.dumps(
                {
                    "target_hosts": group_name,
                    "controller_job_dir": self.ansible.path_arg(self.artifacts.job_dir(job_id)),
                },
                ensure_ascii=False,
            ),
        ])
        return self._run_command(
            job_id,
            cmd,
            "node-status-collect.log",
            "Node status collection succeeded",
            "Node status collection failed",
        )

    async def stream_collect_server_logs(
        self,
        job_id: str,
        inventory_path: Path,
        group_name: str,
        remote_paths: list[str],
        tail_lines: int = 300,
    ) -> AsyncIterator[dict]:
        cmd = self._collect_server_logs_cmd(job_id, inventory_path, group_name, tail_lines, remote_paths)
        output_lines: list[str] = []

        try:
            proc = await asyncio.create_subprocess_exec(
                *cmd,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.STDOUT,
                cwd=self.ansible.subprocess_cwd(),
            )
        except FileNotFoundError:
            log = self.ansible.command_not_found_message()
            self.artifacts.write_text(job_id, "server-log-collect.log", log)
            yield {"event": "collect_complete", "ok": False, "summary": "Server log collection failed", "log": log}
            return

        assert proc.stdout is not None
        try:
            async with asyncio.timeout(self.settings.ansible_command_timeout):
                while True:
                    line = await proc.stdout.readline()
                    if not line:
                        break
                    text = line.decode("utf-8", errors="replace").rstrip()
                    output_lines.append(text)
                    yield {"event": "ansible_stdout", "line": text}
                return_code = await proc.wait()
        except TimeoutError:
            proc.kill()
            await proc.wait()
            log = "\n".join([*output_lines, "Ansible collection timed out"]).strip()
            self.artifacts.write_text(job_id, "server-log-collect.log", log)
            yield {"event": "collect_complete", "ok": False, "summary": "Server log collection timed out", "log": log}
            return
        log = "\n".join(output_lines).strip()
        ok = return_code == 0
        summary = "Server log collection succeeded" if ok else "Server log collection failed"
        self.artifacts.write_text(job_id, "server-log-collect.log", log)
        yield {"event": "collect_complete", "ok": ok, "summary": summary, "log": log}

    def _collect_server_logs_cmd(
        self,
        job_id: str,
        inventory_path: Path,
        group_name: str,
        tail_lines: int = 300,
        remote_paths: list[str] | None = None,
    ) -> list[str]:
        extra_vars = {
            "target_hosts": group_name,
            "log_tail_lines": tail_lines,
            "controller_job_dir": self.ansible.path_arg(self.artifacts.job_dir(job_id)),
            "forensic_since": self.settings.forensic_since,
            "forensic_max_bytes": self.settings.forensic_max_bytes,
        }
        if remote_paths is not None:
            extra_vars["fetch_var_log_files"] = bool(remote_paths)
            extra_vars["var_log_fetch_paths"] = remote_paths
        return self.ansible.playbook([
            "-i",
            self.ansible.path_arg(inventory_path),
            self.ansible.path_arg("playbooks/collect-server-logs.yml"),
            "-e",
            json.dumps(extra_vars, ensure_ascii=False),
        ])

    def build_log_vector_index(self, job_id: str) -> ExecutionResult:
        extra_vars = {
            "controller_job_dir": self.ansible.path_arg(self.artifacts.job_dir(job_id)),
            "embedding_model": self.settings.embedding_model,
            "embedding_device": self.settings.embedding_device,
            "vector_dimensions": self.settings.embedding_dimensions,
            "embedding_batch_size": self.settings.embedding_batch_size,
        }
        cmd = self.ansible.playbook([
            self.ansible.path_arg("playbooks/build-log-vector-index.yml"),
            "-e",
            json.dumps(extra_vars, ensure_ascii=False),
        ])
        return self._run_command(job_id, cmd, "vector-index-build.log", "Log vector index build succeeded", "Log vector index build failed")

    def _run_command(self, job_id: str, cmd: list[str], filename: str, success_message: str, fail_message: str) -> ExecutionResult:
        try:
            proc = subprocess.run(
                cmd,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                cwd=self.ansible.subprocess_cwd(),
                check=False,
                timeout=self.settings.ansible_command_timeout,
            )
            log = ((proc.stdout or "") + "\n" + (proc.stderr or "")).strip()
            ok = proc.returncode == 0
            summary = success_message if ok else fail_message
        except FileNotFoundError:
            log = self.ansible.command_not_found_message(cmd[0])
            ok = False
            summary = fail_message
        except subprocess.TimeoutExpired as exc:
            stdout = exc.stdout.decode("utf-8", errors="replace") if isinstance(exc.stdout, bytes) else (exc.stdout or "")
            stderr = exc.stderr.decode("utf-8", errors="replace") if isinstance(exc.stderr, bytes) else (exc.stderr or "")
            log = f"{stdout}\n{stderr}\nCommand timed out after {self.settings.ansible_command_timeout}s".strip()
            ok = False
            summary = f"{fail_message}: timed out"

        self.artifacts.write_text(job_id, filename, log)
        return ExecutionResult(ok=ok, summary=summary, log=log)

    async def _stream_command(
        self,
        job_id: str,
        cmd: list[str],
        filename: str,
        success_message: str,
        fail_message: str,
    ) -> AsyncIterator[dict]:
        yield {"event": "command_start", "command": cmd, "log_file": filename}
        output_lines: list[str] = []
        env = {**os.environ, "ANSIBLE_FORCE_COLOR": "0"}

        try:
            proc = await asyncio.create_subprocess_exec(
                *cmd,
                stdout=asyncio.subprocess.PIPE,
                stderr=asyncio.subprocess.STDOUT,
                env=env,
                cwd=self.ansible.subprocess_cwd(),
            )
        except FileNotFoundError:
            log = self.ansible.command_not_found_message(cmd[0])
            self.artifacts.write_text(job_id, filename, log)
            yield {
                "event": "command_complete",
                "ok": False,
                "summary": fail_message,
                "log": log,
                "return_code": None,
            }
            return

        assert proc.stdout is not None
        try:
            async with asyncio.timeout(self.settings.ansible_command_timeout):
                while True:
                    line = await proc.stdout.readline()
                    if not line:
                        break
                    text = line.decode("utf-8", errors="replace").rstrip("\r\n")
                    output_lines.append(text)
                    yield {"event": "ansible_stdout", "line": text}
                return_code = await proc.wait()
        except TimeoutError:
            proc.kill()
            await proc.wait()
            log = "\n".join(
                [*output_lines, f"Command timed out after {self.settings.ansible_command_timeout}s"]
            ).strip()
            self.artifacts.write_text(job_id, filename, log)
            yield {
                "event": "command_complete",
                "ok": False,
                "summary": f"{fail_message}: timed out",
                "log": log,
                "return_code": None,
            }
            return
        log = "\n".join(output_lines).strip()
        ok = return_code == 0
        summary = success_message if ok else fail_message
        self.artifacts.write_text(job_id, filename, log)
        yield {
            "event": "command_complete",
            "ok": ok,
            "summary": summary,
            "log": log,
            "return_code": return_code,
        }
