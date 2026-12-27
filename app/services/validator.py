import shutil
import subprocess
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import yaml

from app.services.ansible_command import AnsibleCommand
from app.services.artifact_store import ArtifactStore
from app.services.policy_engine import PolicyEngine


@dataclass
class ValidationResult:
    ok: bool
    summary: str
    details: dict[str, Any]


class ValidatorService:
    def __init__(self) -> None:
        self.artifacts = ArtifactStore()
        self.policy = PolicyEngine()
        self.ansible = AnsibleCommand()

    def validate(self, job_id: str, playbook_yaml: str | None = None) -> ValidationResult:
        details: dict[str, Any] = {
            "yaml_parse_ok": False,
            "syntax_check_ok": False,
            "lint_ok": None,
            "policy_ok": False,
            "warnings": [],
            "errors": [],
        }

        playbook_path = self.artifacts.resolve_playbook_entrypoint(job_id)
        if not playbook_path.exists():
            details["errors"].append(f"Entrypoint playbook not found: {playbook_path}")
            self.artifacts.write_json(job_id, "validation.json", details)
            return ValidationResult(ok=False, summary="엔트리 플레이북 없음", details=details)

        try:
            parsed = yaml.safe_load(playbook_path.read_text(encoding="utf-8"))
            if not isinstance(parsed, list):
                raise ValueError("플레이북 최상위 구조는 list 여야 합니다.")
            details["yaml_parse_ok"] = True
        except Exception as exc:
            details["errors"].append(f"YAML 파싱 실패: {exc}")
            self.artifacts.write_json(job_id, "validation.json", details)
            return ValidationResult(ok=False, summary="YAML 파싱 실패", details=details)

        syntax_ok, syntax_log = self._syntax_check(playbook_path)
        details["syntax_check_ok"] = syntax_ok
        self.artifacts.write_text(job_id, "syntax.log", syntax_log)
        if not syntax_ok:
            details["errors"].append("ansible-playbook syntax-check 실패")

        lint_available = self.ansible.command_available(self.ansible.settings.ansible_lint_bin)
        if lint_available:
            lint_ok, lint_log = self._lint_check(playbook_path)
            details["lint_ok"] = lint_ok
            self.artifacts.write_text(job_id, "lint.log", lint_log)
            if not lint_ok:
                details["warnings"].append("ansible-lint 경고 또는 오류가 있습니다.")
        else:
            details["warnings"].append("ansible-lint 가 설치되어 있지 않아 lint 검사를 건너뜁니다.")
            self.artifacts.write_text(job_id, "lint.log", "ansible-lint not installed")

        policy_target = self._policy_target(job_id, playbook_path)
        policy_result = self.policy.check(policy_target)
        details["policy_ok"] = policy_result.ok
        details["warnings"].extend(policy_result.warnings)
        details["errors"].extend(policy_result.errors)

        ok = bool(details["yaml_parse_ok"] and details["syntax_check_ok"] and details["policy_ok"])
        summary = "검증 성공" if ok else "검증 실패"
        self.artifacts.write_json(job_id, "validation.json", details)
        return ValidationResult(ok=ok, summary=summary, details=details)

    def _syntax_check(self, playbook_path: Path) -> tuple[bool, str]:
        cmd = self.ansible.playbook(["--syntax-check", self.ansible.path_arg(playbook_path)])
        try:
            proc = subprocess.run(
                cmd,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
                cwd=self.ansible.subprocess_cwd(),
                check=False,
            )
            output = (proc.stdout or "") + (proc.stderr or "")
            return proc.returncode == 0, output.strip()
        except FileNotFoundError:
            return False, self.ansible.command_not_found_message()

    def _policy_target(self, job_id: str, playbook_path: Path) -> str:
        job_dir = self.artifacts.job_dir(job_id)
        paths = [playbook_path]
        roles_dir = job_dir / "roles"
        if roles_dir.exists():
            paths.extend(sorted(roles_dir.rglob("*.yml")))
            paths.extend(sorted(roles_dir.rglob("*.yaml")))

        chunks = []
        seen = set()
        for path in paths:
            if path in seen or not path.exists() or not path.is_file():
                continue
            seen.add(path)
            chunks.append(f"# path: {path.relative_to(job_dir)}\n{path.read_text(encoding='utf-8', errors='replace')}")
        return "\n\n".join(chunks)

    def _lint_check(self, playbook_path: Path) -> tuple[bool, str]:
        cmd = self.ansible.lint([self.ansible.path_arg(playbook_path)])
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            cwd=self.ansible.subprocess_cwd(),
            check=False,
        )
        output = (proc.stdout or "") + (proc.stderr or "")
        return proc.returncode == 0, output.strip()
