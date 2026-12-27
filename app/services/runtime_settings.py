from dataclasses import asdict, dataclass
import json
import os

from app.core.config import get_settings
from app.services.system_prompts import DEFAULT_GENERATION_SYSTEM_PROMPT, DEFAULT_REMEDIATION_SYSTEM_PROMPT


settings = get_settings()


@dataclass
class LLMRuntimeSettings:
    base_url: str
    api_key: str
    model: str


@dataclass
class PromptRuntimeSettings:
    generation_system_prompt: str
    remediation_system_prompt: str


@dataclass
class CollectionRuntimeSettings:
    enabled: bool
    targets: str
    interval_seconds: int
    queue_poll_seconds: int
    retention_days: int


class RuntimeSettingsService:
    def __init__(self) -> None:
        self.path = settings.data_dir / "runtime_settings.json"

    def _normalize_llm_base_url(self, base_url: str) -> str:
        normalized = str(base_url).strip().rstrip("/")
        if not normalized.endswith("/v1"):
            normalized = f"{normalized}/v1"
        return normalized

    def get_llm_settings(self) -> LLMRuntimeSettings:
        payload = self._read()
        llm = payload.get("llm", {})
        return LLMRuntimeSettings(
            base_url=self._normalize_llm_base_url(str(llm.get("base_url") or settings.llm_base_url)),
            api_key=str(llm.get("api_key") or settings.llm_api_key),
            model=str(llm.get("model") or settings.llm_model),
        )

    def save_llm_settings(self, llm_settings: LLMRuntimeSettings) -> LLMRuntimeSettings:
        payload = self._read()
        llm_settings = LLMRuntimeSettings(
            base_url=self._normalize_llm_base_url(llm_settings.base_url),
            api_key=llm_settings.api_key,
            model=llm_settings.model,
        )
        payload["llm"] = asdict(llm_settings)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self.path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(self.path, 0o600)
        return llm_settings

    def get_prompt_settings(self) -> PromptRuntimeSettings:
        payload = self._read()
        prompts = payload.get("prompts", {})
        generation_system_prompt = str(prompts.get("generation_system_prompt") or DEFAULT_GENERATION_SYSTEM_PROMPT).strip()
        remediation_system_prompt = str(prompts.get("remediation_system_prompt") or DEFAULT_REMEDIATION_SYSTEM_PROMPT).strip()
        return PromptRuntimeSettings(
            generation_system_prompt=generation_system_prompt,
            remediation_system_prompt=remediation_system_prompt,
        )

    def save_prompt_settings(self, prompt_settings: PromptRuntimeSettings) -> PromptRuntimeSettings:
        payload = self._read()
        payload["prompts"] = asdict(prompt_settings)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self.path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(self.path, 0o600)
        return prompt_settings

    def get_collection_settings(self) -> CollectionRuntimeSettings:
        payload = self._read().get("collection", {})
        return CollectionRuntimeSettings(
            enabled=bool(payload.get("enabled", True)),
            targets=str(payload.get("targets") or settings.collection_targets),
            interval_seconds=max(
                60,
                int(payload.get("interval_seconds") or settings.collection_interval_seconds),
            ),
            queue_poll_seconds=max(
                1,
                int(payload.get("queue_poll_seconds") or settings.collection_queue_poll_seconds),
            ),
            retention_days=max(
                1,
                int(payload.get("retention_days") or settings.collection_retention_days),
            ),
        )

    def save_collection_settings(
        self,
        collection_settings: CollectionRuntimeSettings,
    ) -> CollectionRuntimeSettings:
        normalized = CollectionRuntimeSettings(
            enabled=bool(collection_settings.enabled),
            targets=collection_settings.targets.strip(),
            interval_seconds=max(60, int(collection_settings.interval_seconds)),
            queue_poll_seconds=max(1, int(collection_settings.queue_poll_seconds)),
            retention_days=max(1, int(collection_settings.retention_days)),
        )
        payload = self._read()
        payload["collection"] = asdict(normalized)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self.path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
        os.chmod(self.path, 0o600)
        return normalized

    def _read(self) -> dict:
        if not self.path.exists():
            return {}
        try:
            return json.loads(self.path.read_text(encoding="utf-8"))
        except json.JSONDecodeError:
            return {}
