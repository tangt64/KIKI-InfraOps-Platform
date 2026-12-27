from functools import lru_cache
from pathlib import Path
from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict

class Settings(BaseSettings):
    app_name: str = Field(default="KIKI OPS", alias="APP_NAME")
    app_env: str = Field(default="dev", alias="APP_ENV")
    app_host: str = Field(default="0.0.0.0", alias="APP_HOST")
    app_port: int = Field(default=8000, alias="APP_PORT")
    app_debug: bool = Field(default=True, alias="APP_DEBUG")
    auto_create_schema: bool = Field(default=True, alias="AUTO_CREATE_SCHEMA")
    database_url: str = Field(alias="DATABASE_URL")
    data_dir: Path = Field(default=Path("./data"), alias="DATA_DIR")
    allowed_inventories: str = Field(default="lab,prod", alias="ALLOWED_INVENTORIES")
    default_inventory: str = Field(default="lab", alias="DEFAULT_INVENTORY")
    llm_base_url: str = Field(default="http://127.0.0.1:8080/v1", alias="LLM_BASE_URL")
    llm_api_key: str = Field(default="dummy", alias="LLM_API_KEY")
    llm_model: str = Field(default="qwen2.5-coder", alias="LLM_MODEL")
    ansible_execution_mode: str = Field(default="auto", alias="ANSIBLE_EXECUTION_MODE")
    ansible_wsl_distro: str = Field(default="Rocky-9", alias="ANSIBLE_WSL_DISTRO")
    ansible_playbook_bin: str = Field(default="ansible-playbook", alias="ANSIBLE_PLAYBOOK_BIN")
    ansible_lint_bin: str = Field(default="ansible-lint", alias="ANSIBLE_LINT_BIN")
    ansible_command_timeout: int = Field(default=600, alias="ANSIBLE_COMMAND_TIMEOUT")
    forensic_since: str = Field(default="2 hours ago", alias="FORENSIC_SINCE")
    forensic_max_bytes: int = Field(default=1048576, alias="FORENSIC_MAX_BYTES")
    embedding_model: str = Field(default="intfloat/multilingual-e5-small", alias="EMBEDDING_MODEL")
    embedding_dimensions: int = Field(default=384, alias="EMBEDDING_DIMENSIONS")
    embedding_device: str = Field(default="cpu", alias="EMBEDDING_DEVICE")
    embedding_batch_size: int = Field(default=16, alias="EMBEDDING_BATCH_SIZE")
    hf_home: Path = Field(default=Path("./data/hf-cache"), alias="HF_HOME")
    platform_require_auth: bool = Field(default=True, alias="PLATFORM_REQUIRE_AUTH")
    platform_internal_api_key: str = Field(default="", alias="PLATFORM_INTERNAL_API_KEY")
    platform_admin_users: str = Field(default="", alias="PLATFORM_ADMIN_USERS")
    platform_operator_users: str = Field(default="", alias="PLATFORM_OPERATOR_USERS")
    csrf_cookie_secure: bool = Field(default=False, alias="CSRF_COOKIE_SECURE")
    collection_targets: str = Field(default="prod:all", alias="COLLECTION_TARGETS")
    collection_interval_seconds: int = Field(default=300, alias="COLLECTION_INTERVAL_SECONDS")
    collection_queue_poll_seconds: int = Field(default=5, alias="COLLECTION_QUEUE_POLL_SECONDS")
    collection_async_enabled: bool = Field(default=True, alias="COLLECTION_ASYNC_ENABLED")
    collection_retention_days: int = Field(default=30, alias="COLLECTION_RETENTION_DAYS")
    rag_backend: str = Field(default="auto", alias="RAG_BACKEND")
    embedding_retention_days: int = Field(default=30, alias="EMBEDDING_RETENTION_DAYS")
    loki_base_url: str = Field(default="", alias="LOKI_BASE_URL")
    loki_lookback_minutes: int = Field(default=15, alias="LOKI_LOOKBACK_MINUTES")
    prometheus_base_url: str = Field(default="", alias="PROMETHEUS_BASE_URL")
    node_stale_minutes: int = Field(default=15, alias="NODE_STALE_MINUTES")
    grafana_url: str = Field(default="http://127.0.0.1:3000", alias="GRAFANA_URL")
    secret_key: str = Field(default="change-me", alias="SECRET_KEY")
    model_config = SettingsConfigDict(env_file=".env", env_file_encoding="utf-8", extra="ignore")

    @property
    def inventory_list(self) -> list[str]:
        return [item.strip() for item in self.allowed_inventories.split(",") if item.strip()]

    @property
    def jobs_dir(self) -> Path:
        return self.data_dir / "jobs"

    @property
    def platform_admin_list(self) -> set[str]:
        return {item.strip() for item in self.platform_admin_users.split(",") if item.strip()}

    @property
    def platform_operator_list(self) -> set[str]:
        return {item.strip() for item in self.platform_operator_users.split(",") if item.strip()}

@lru_cache(maxsize=1)
def get_settings() -> Settings:
    s = Settings()
    s.data_dir.mkdir(parents=True, exist_ok=True)
    s.jobs_dir.mkdir(parents=True, exist_ok=True)
    return s
