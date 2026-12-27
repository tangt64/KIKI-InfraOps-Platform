from datetime import datetime
from typing import Literal

from pydantic import BaseModel, Field

class JobCreateRequest(BaseModel):
    title: str = Field(min_length=1, max_length=255)
    inventory: str = Field(min_length=1, max_length=64)
    group_name: str = Field(min_length=1, max_length=128)
    prompt: str = Field(min_length=1)
    constraints: list[str] = Field(default_factory=list)
    output_mode: Literal["auto", "playbook", "role"] = "auto"

class JobResponse(BaseModel):
    job_id: str
    title: str
    inventory: str
    group_name: str
    prompt: str
    constraints: list[str]
    status: str
    summary: str
    generated_yaml: str
    validation_summary: str
    dryrun_summary: str
    run_summary: str
    created_at: datetime
    updated_at: datetime | None = None

class JobListItem(BaseModel):
    job_id: str
    title: str
    inventory: str
    group_name: str
    status: str
    created_at: datetime

class LogFileAnalysisResponse(BaseModel):
    filename: str
    line_count: int
    error_count: int
    warning_count: int
    success_count: int
    recent_lines: list[str]
    significant_lines: list[str]
    recap: dict[str, dict[str, int]]

class JobLogAnalysisResponse(BaseModel):
    job_id: str
    log_count: int
    total_lines: int
    error_count: int
    warning_count: int
    success_count: int
    status: str
    files: list[LogFileAnalysisResponse]

class JobLogRemediationResponse(BaseModel):
    job: JobResponse
    summary: str
    playbook_yaml: str
    files: list[dict[str, str]] = Field(default_factory=list)

class JobServerLogCollectionResponse(BaseModel):
    ok: bool
    summary: str
    log: str

class JobNodeStatusCollectionResponse(BaseModel):
    ok: bool
    summary: str
    log: str

class JobLogVectorIndexResponse(BaseModel):
    ok: bool
    summary: str
    log: str

class JobLogRagContextResponse(BaseModel):
    job_id: str
    query: str
    context: str
    context_available: bool

class ServerLogCollectAnalyzeRequest(BaseModel):
    remote_paths: list[str] = Field(default_factory=list)
    tail_lines: int = Field(default=300, ge=10, le=5000)
    analysis_goal: str = Field(default="장애 원인 분석", max_length=255)

class LLMSettingsRequest(BaseModel):
    base_url: str = Field(min_length=1, max_length=512)
    api_key: str = Field(default="", max_length=512)
    model: str = Field(min_length=1, max_length=255)

class LLMSettingsResponse(BaseModel):
    base_url: str
    api_key: str
    model: str
    api_key_configured: bool = False

class PromptSettingsRequest(BaseModel):
    generation_system_prompt: str = Field(default="")
    remediation_system_prompt: str = Field(default="")

class PromptSettingsResponse(BaseModel):
    generation_system_prompt: str
    remediation_system_prompt: str

class InventoryContentRequest(BaseModel):
    content: str = Field(min_length=1)

class InventoryContentResponse(BaseModel):
    name: str
    path: str
    content: str

class InventoryListResponse(BaseModel):
    inventories: list[str]
    default_inventory: str

class PromptRunRequest(BaseModel):
    system_prompt: str = Field(default="")
    prompt: str = Field(min_length=1)
    temperature: float = Field(default=0.2, ge=0.0, le=2.0)

class PromptRunResponse(BaseModel):
    content: str
    raw_response: dict = Field(default_factory=dict)

class HealthResponse(BaseModel):
    status: str
    app_name: str
    env: str
