import json
import shutil
from pathlib import Path, PurePosixPath
from typing import Any

from app.core.config import get_settings

settings = get_settings()


class ArtifactStore:
    def job_dir(self, job_id: str) -> Path:
        path = settings.jobs_dir / job_id
        path.mkdir(parents=True, exist_ok=True)
        return path

    def write_text(self, job_id: str, filename: str, content: str) -> Path:
        path = self.job_dir(job_id) / filename
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
        return path

    def write_json(self, job_id: str, filename: str, payload: dict[str, Any]) -> Path:
        path = self.job_dir(job_id) / filename
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
        return path

    def read_text(self, job_id: str, filename: str) -> str:
        path = self.job_dir(job_id) / filename
        if not path.exists():
            return ""
        return path.read_text(encoding="utf-8")

    def _safe_relative_path(self, rel_path: str) -> PurePosixPath:
        value = rel_path.strip()
        if not value or "\\" in value:
            raise ValueError(f"Unsafe generated path: {rel_path}")
        parsed = PurePosixPath(value)
        if parsed.is_absolute() or any(part in {"", ".", ".."} for part in parsed.parts):
            raise ValueError(f"Unsafe generated path: {rel_path}")
        return parsed

    def _resolve_safe_path(self, base: Path, rel_path: str) -> Path:
        parsed = self._safe_relative_path(rel_path)
        path = base.joinpath(*parsed.parts)
        base_resolved = base.resolve()
        resolved = path.resolve(strict=False)
        if base_resolved not in [resolved, *resolved.parents]:
            raise ValueError(f"Unsafe generated path: {rel_path}")
        return path

    def _remove_generated_file(self, base: Path, rel_path: str) -> None:
        path = self._resolve_safe_path(base, rel_path)
        if not path.exists() or not path.is_file():
            return
        path.unlink()

        base_resolved = base.resolve()
        current = path.parent.resolve()
        while current != base_resolved:
            try:
                current.rmdir()
            except OSError:
                break
            current = current.parent

    def clear_generated_content(self, job_id: str) -> None:
        base = self.job_dir(job_id)
        bundle_path = base / "llm_bundle.json"
        if bundle_path.exists():
            try:
                payload = json.loads(bundle_path.read_text(encoding="utf-8"))
                for item in payload.get("files", []):
                    if isinstance(item, dict) and item.get("path"):
                        self._remove_generated_file(base, str(item["path"]))
            except Exception:
                pass

        for name in ("playbook.yml", "site.yml"):
            path = base / name
            if path.exists() and path.is_file():
                path.unlink()

        roles_dir = base / "roles"
        if roles_dir.exists() and roles_dir.is_dir():
            shutil.rmtree(roles_dir)

    def write_bundle(self, job_id: str, files: list[dict[str, Any]]) -> None:
        base = self.job_dir(job_id)
        for item in files:
            full_path = self._resolve_safe_path(base, str(item["path"]))
            full_path.parent.mkdir(parents=True, exist_ok=True)
            full_path.write_text(str(item["content"]), encoding="utf-8")

    def resolve_playbook_entrypoint(self, job_id: str) -> Path:
        base = self.job_dir(job_id)
        site_yml = base / "site.yml"
        if site_yml.exists():
            return site_yml
        return base / "playbook.yml"
