#!/usr/bin/env bash
set -euo pipefail

alembic upgrade head
exec uvicorn app.main:app \
  --host "${APP_HOST:-0.0.0.0}" \
  --port "${APP_PORT:-8000}"
