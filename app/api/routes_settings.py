from pathlib import Path

from fastapi import APIRouter, Depends, HTTPException
import yaml
from pydantic import BaseModel, Field
from sqlalchemy import select
from sqlalchemy.orm import Session

from app.core.config import get_settings
from app.api.auth import require_platform_admin, require_platform_user
from app.core.db import get_db
from app.models.observability import PlatformUserRole
from app.models.schemas import InventoryContentRequest, InventoryContentResponse, InventoryListResponse, LLMSettingsRequest, LLMSettingsResponse, PromptSettingsRequest, PromptSettingsResponse
from app.services.runtime_settings import (
    CollectionRuntimeSettings,
    LLMRuntimeSettings,
    PromptRuntimeSettings,
    RuntimeSettingsService,
)
from app.services.system_prompts import DEFAULT_GENERATION_SYSTEM_PROMPT, DEFAULT_REMEDIATION_SYSTEM_PROMPT


router = APIRouter(prefix="/api/settings", tags=["settings"], dependencies=[Depends(require_platform_user)])
settings = get_settings()
runtime_settings = RuntimeSettingsService()


class UserRoleRequest(BaseModel):
    username: str = Field(min_length=1, max_length=128)
    role: str = Field(pattern="^(admin|operator|viewer)$")


class InventoryHostRequest(BaseModel):
    hostname: str = Field(pattern=r"^[A-Za-z0-9_.-]+$", max_length=128)
    group: str = Field(default="all", pattern=r"^[A-Za-z0-9_.-]+$", max_length=128)
    ansible_host: str = Field(min_length=1, max_length=255)
    ansible_port: int = Field(default=22, ge=1, le=65535)
    ansible_user: str = Field(default="", max_length=128)
    monitoring_enabled: bool = True
    node_exporter_target: str = Field(default="", max_length=255)
    node_exporter_port: int = Field(default=9100, ge=1, le=65535)


class CollectionSettingsRequest(BaseModel):
    enabled: bool = True
    targets: str = Field(min_length=1, max_length=1000)
    interval_seconds: int = Field(default=300, ge=60, le=86400)
    queue_poll_seconds: int = Field(default=5, ge=1, le=300)
    retention_days: int = Field(default=30, ge=1, le=3650)


def _inventory_path(name: str) -> Path:
    allowed = set(settings.inventory_list)
    if name not in allowed:
        raise HTTPException(status_code=404, detail=f"Inventory not found: {name}")

    root = Path("inventories").resolve()
    path = (root / name / "hosts.yml").resolve()
    if root not in path.parents:
        raise HTTPException(status_code=400, detail="Invalid inventory path")
    return path


def _validate_inventory_yaml(content: str) -> None:
    try:
        parsed = yaml.safe_load(content)
    except yaml.YAMLError as exc:
        raise HTTPException(status_code=400, detail=f"Invalid inventory YAML: {exc}") from exc
    if not isinstance(parsed, dict) or "all" not in parsed:
        raise HTTPException(status_code=400, detail="Inventory YAML must contain top-level 'all'")


@router.get("/llm", response_model=LLMSettingsResponse)
def get_llm_settings() -> LLMSettingsResponse:
    current = runtime_settings.get_llm_settings()
    return LLMSettingsResponse(
        base_url=current.base_url,
        api_key="",
        model=current.model,
        api_key_configured=bool(current.api_key),
    )


@router.put("/llm", response_model=LLMSettingsResponse)
def update_llm_settings(payload: LLMSettingsRequest) -> LLMSettingsResponse:
    current = runtime_settings.get_llm_settings()
    updated = runtime_settings.save_llm_settings(
        LLMRuntimeSettings(
            base_url=payload.base_url.rstrip("/"),
            api_key=payload.api_key.strip() or current.api_key,
            model=payload.model.strip(),
        )
    )
    return LLMSettingsResponse(
        base_url=updated.base_url,
        api_key="",
        model=updated.model,
        api_key_configured=bool(updated.api_key),
    )


@router.get("/prompts", response_model=PromptSettingsResponse)
def get_prompt_settings() -> PromptSettingsResponse:
    current = runtime_settings.get_prompt_settings()
    return PromptSettingsResponse(
        generation_system_prompt=current.generation_system_prompt,
        remediation_system_prompt=current.remediation_system_prompt,
    )


@router.put("/prompts", response_model=PromptSettingsResponse)
def update_prompt_settings(payload: PromptSettingsRequest) -> PromptSettingsResponse:
    generation = payload.generation_system_prompt.strip() or DEFAULT_GENERATION_SYSTEM_PROMPT
    remediation = payload.remediation_system_prompt.strip() or DEFAULT_REMEDIATION_SYSTEM_PROMPT
    updated = runtime_settings.save_prompt_settings(
        PromptRuntimeSettings(
            generation_system_prompt=generation,
            remediation_system_prompt=remediation,
        )
    )
    return PromptSettingsResponse(
        generation_system_prompt=updated.generation_system_prompt,
        remediation_system_prompt=updated.remediation_system_prompt,
    )


@router.get("/inventories", response_model=InventoryListResponse)
def list_inventories() -> InventoryListResponse:
    return InventoryListResponse(inventories=settings.inventory_list, default_inventory=settings.default_inventory)


@router.get("/inventories/{name}", response_model=InventoryContentResponse)
def get_inventory(name: str) -> InventoryContentResponse:
    path = _inventory_path(name)
    if not path.exists():
        raise HTTPException(status_code=404, detail=f"Inventory file not found: {name}")
    return InventoryContentResponse(name=name, path=str(path), content=path.read_text(encoding="utf-8"))


@router.put("/inventories/{name}", response_model=InventoryContentResponse)
def update_inventory(name: str, payload: InventoryContentRequest) -> InventoryContentResponse:
    path = _inventory_path(name)
    content = payload.content.strip() + "\n"
    _validate_inventory_yaml(content)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8")
    return InventoryContentResponse(name=name, path=str(path), content=content)


@router.put("/inventories/{name}/hosts")
def save_inventory_host(name: str, payload: InventoryHostRequest) -> dict:
    path = _inventory_path(name)
    document = yaml.safe_load(path.read_text(encoding="utf-8")) if path.exists() else {}
    if not isinstance(document, dict):
        document = {}
    all_node = document.setdefault("all", {})
    if payload.group == "all":
        host_map = all_node.setdefault("hosts", {})
    else:
        child = all_node.setdefault("children", {}).setdefault(payload.group, {})
        host_map = child.setdefault("hosts", {})
    variables = {
        "ansible_host": payload.ansible_host,
        "ansible_port": payload.ansible_port,
        "monitoring_enabled": payload.monitoring_enabled,
        "node_exporter_port": payload.node_exporter_port,
    }
    if payload.ansible_user:
        variables["ansible_user"] = payload.ansible_user
    if payload.node_exporter_target:
        variables["node_exporter_target"] = payload.node_exporter_target
    # The structured form edits only its fields; preserve trusted SSH/Vault settings.
    existing = host_map.get(payload.hostname) or {}
    if not isinstance(existing, dict):
        raise HTTPException(status_code=400, detail="Existing host variables must be a mapping")
    for optional in ("ansible_user", "node_exporter_target"):
        if optional not in variables:
            existing.pop(optional, None)
    host_map[payload.hostname] = {**existing, **variables}
    content = yaml.safe_dump(document, sort_keys=False, allow_unicode=True)
    _validate_inventory_yaml(content)
    path.write_text(content, encoding="utf-8")
    return {
        "ok": True,
        "inventory": name,
        "hostname": payload.hostname,
        "group": payload.group,
    }


@router.get("/roles")
def list_user_roles(
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_admin),
) -> dict:
    roles = db.scalars(select(PlatformUserRole).order_by(PlatformUserRole.username)).all()
    return {
        "items": [
            {"username": item.username, "role": item.role, "updated_at": item.updated_at}
            for item in roles
        ]
    }


@router.put("/roles")
def save_user_role(
    payload: UserRoleRequest,
    db: Session = Depends(get_db),
    _: dict = Depends(require_platform_admin),
) -> dict:
    username = payload.username.strip()
    item = db.scalar(select(PlatformUserRole).where(PlatformUserRole.username == username))
    if item is None:
        item = PlatformUserRole(username=username)
    item.role = payload.role
    db.add(item)
    db.commit()
    db.refresh(item)
    return {"username": item.username, "role": item.role, "updated_at": item.updated_at}


@router.delete("/roles/{username}")
def delete_user_role(
    username: str,
    db: Session = Depends(get_db),
    admin: dict = Depends(require_platform_admin),
) -> dict:
    if username == admin.get("username"):
        raise HTTPException(status_code=400, detail="Administrators cannot remove their own role")
    item = db.scalar(select(PlatformUserRole).where(PlatformUserRole.username == username))
    if item is None:
        raise HTTPException(status_code=404, detail="Role assignment not found")
    db.delete(item)
    db.commit()
    return {"ok": True, "username": username}


@router.get("/collection")
def get_collection_settings(
    _: dict = Depends(require_platform_admin),
) -> dict:
    return runtime_settings.get_collection_settings().__dict__


@router.put("/collection")
def save_collection_settings(
    payload: CollectionSettingsRequest,
    _: dict = Depends(require_platform_admin),
) -> dict:
    return runtime_settings.save_collection_settings(
        CollectionRuntimeSettings(**payload.model_dump())
    ).__dict__
