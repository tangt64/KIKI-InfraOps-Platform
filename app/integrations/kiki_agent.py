import importlib
import importlib.util
import os
import sys
from contextlib import contextmanager
from pathlib import Path
from types import ModuleType

from fastapi import FastAPI
from fastapi.routing import APIRoute
from starlette.routing import BaseRoute

from app.core.config import get_settings


ROOT_DIR = Path(__file__).resolve().parents[2]
AGENT_DIR = ROOT_DIR / "apps" / "kiki-infra-agent" / "Containers"
WEB_DIR = AGENT_DIR / "kiki-web"


def _setdefault_env(name: str, value: str) -> None:
    if not os.environ.get(name):
        os.environ[name] = value


def configure_agent_environment() -> None:
    settings = get_settings()
    service_base_url = f"http://127.0.0.1:{settings.app_port}"
    upstream_llm_base_url = settings.llm_base_url.rstrip("/")
    if upstream_llm_base_url.endswith("/v1"):
        upstream_llm_base_url = upstream_llm_base_url[: -len("/v1")]
    work_dir = settings.data_dir / "agent-work"
    work_dir.mkdir(parents=True, exist_ok=True)

    _setdefault_env("KIKI_AGENT_DB_PATH", str((settings.data_dir / "kiki_agent.db").resolve()))
    _setdefault_env("WORK_DIR", str(work_dir.resolve()))
    _setdefault_env("KIKI_SYSTEM_PROMPT_FILE", str((AGENT_DIR / "prompts.yaml").resolve()))
    _setdefault_env("KIKI_AGENT_BASE_URL", service_base_url)
    _setdefault_env("KIKI_LOGOPS_BASE_URL", service_base_url)
    _setdefault_env("KIKI_UPSTREAM_LLM_BASE_URL", upstream_llm_base_url)
    _setdefault_env("KIKI_LLM_MODEL", settings.llm_model)
    if settings.llm_api_key:
        _setdefault_env("KIKI_LLM_API_KEY", settings.llm_api_key)
    if settings.platform_internal_api_key:
        _setdefault_env("KIKI_INTERNAL_API_KEY", settings.platform_internal_api_key)


def _ensure_import_path(path: Path) -> None:
    value = str(path.resolve())
    if value not in sys.path:
        sys.path.insert(0, value)


@contextmanager
def _working_directory(path: Path):
    original = Path.cwd()
    os.chdir(path)
    try:
        yield
    finally:
        os.chdir(original)


def load_agent_module() -> ModuleType:
    configure_agent_environment()
    _ensure_import_path(AGENT_DIR)
    return importlib.import_module("kiki_agentd")


def load_web_module() -> ModuleType:
    configure_agent_environment()
    _ensure_import_path(WEB_DIR)
    _ensure_import_path(AGENT_DIR)
    spec = importlib.util.spec_from_file_location("kiki_integrated_web_console", WEB_DIR / "app.py")
    if spec is None or spec.loader is None:
        raise RuntimeError("Unable to load KIKI OPS Console module")
    module = importlib.util.module_from_spec(spec)
    with _working_directory(WEB_DIR):
        spec.loader.exec_module(module)
    return module


def _is_agent_route(route: BaseRoute) -> bool:
    path = getattr(route, "path", "")
    return path != "/health"


def install_kiki_agent(app: FastAPI) -> None:
    agent_module = load_agent_module()
    agent_app = getattr(agent_module, "app")
    for route in agent_app.router.routes:
        if _is_agent_route(route):
            app.router.routes.append(route)


def install_kiki_console(app: FastAPI) -> None:
    web_module = load_web_module()
    web_app = getattr(web_module, "app")
    app.mount("/console", web_app, name="kiki-console")


def install_kiki_agent_bundle(app: FastAPI) -> None:
    install_kiki_agent(app)
    install_kiki_console(app)
