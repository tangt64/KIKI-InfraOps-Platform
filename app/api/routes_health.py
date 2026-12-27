from fastapi import APIRouter
from fastapi.responses import JSONResponse
from sqlalchemy import inspect, text

from app.core.config import get_settings
from app.core.db import engine
from app.models.schemas import HealthResponse

router = APIRouter(tags=["health"])
settings = get_settings()

@router.get("/health", response_model=HealthResponse)
def health() -> HealthResponse:
    return HealthResponse(status="ok", app_name=settings.app_name, env=settings.app_env)


@router.get("/health/ready")
def readiness() -> JSONResponse:
    required_tables = {
        "jobs",
        "activity_logs",
        "nodes",
        "node_snapshots",
        "collection_runs",
        "analysis_runs",
        "worker_heartbeats",
        "platform_user_roles",
    }
    try:
        with engine.connect() as connection:
            connection.execute(text("SELECT 1"))
            tables = set(inspect(connection).get_table_names())
        missing = sorted(required_tables - tables)
        if missing:
            return JSONResponse(
                {"status": "not_ready", "database": "ok", "missing_tables": missing},
                status_code=503,
            )
        return JSONResponse({"status": "ready", "database": "ok"})
    except Exception as exc:
        return JSONResponse(
            {"status": "not_ready", "database": "unavailable", "error": str(exc)[:500]},
            status_code=503,
        )
