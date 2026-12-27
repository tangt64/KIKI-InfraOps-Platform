from pathlib import Path
from fastapi import FastAPI
from fastapi.staticfiles import StaticFiles
from app.api.routes_health import router as health_router
from app.api.routes_agents import router as agents_router
from app.api.routes_jobs import router as jobs_router
from app.api.routes_prompt import router as prompt_router
from app.api.routes_settings import router as settings_router
from app.api.routes_activity import router as activity_router
from app.api.routes_observability import router as observability_router
from app.api.routes_node_ssh import router as node_ssh_router
from app.api.routes_terminal import router as terminal_router
from app.api.routes_autonomy import router as autonomy_router
from app.api.routes_monitoring import router as monitoring_router
from app.api.routes_ui import router as ui_router
from app.api.csrf import CSRFMiddleware
from app.api.page_auth import PageAuthMiddleware
from app.core.config import get_settings
from app.core.db import Base, engine
from app.integrations.kiki_agent import install_kiki_agent_bundle
from app.models import activity as _activity_model  # noqa: F401
from app.models import job as _job_model  # noqa: F401
from app.models import observability as _observability_model  # noqa: F401
from app.models import monitoring as _monitoring_model  # noqa: F401

settings = get_settings()
if settings.auto_create_schema:
    Base.metadata.create_all(bind=engine)

app = FastAPI(title=settings.app_name, debug=settings.app_debug)
app.add_middleware(CSRFMiddleware)
app.add_middleware(PageAuthMiddleware)
static_dir = Path("app/static")
static_dir.mkdir(parents=True, exist_ok=True)
app.mount("/static", StaticFiles(directory=str(static_dir)), name="static")
app.include_router(health_router)
app.include_router(agents_router)
app.include_router(jobs_router)
app.include_router(prompt_router)
app.include_router(settings_router)
app.include_router(activity_router)
app.include_router(observability_router)
app.include_router(node_ssh_router)
app.include_router(terminal_router)
app.include_router(autonomy_router)
app.include_router(monitoring_router)
app.include_router(ui_router)
install_kiki_agent_bundle(app)
