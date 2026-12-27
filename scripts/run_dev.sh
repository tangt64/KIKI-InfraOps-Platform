#!/usr/bin/env bash
set -euo pipefail
if [ "${KIKI_BACKEND:-go}" = "go" ]; then
  export KIKI_GO_STANDALONE=true
  export KIKI_GO_ADDR="${APP_HOST:-127.0.0.1}:${APP_PORT:-8000}"
  go run ./cmd/server migrate
  exec go run ./cmd/server
fi
if [ ! -d ".venv" ]; then python3 -m venv .venv; fi
source .venv/bin/activate
export $(grep -v '^#' .env | xargs)
uvicorn app.main:app --host "${APP_HOST:-0.0.0.0}" --port "${APP_PORT:-8000}" --reload
