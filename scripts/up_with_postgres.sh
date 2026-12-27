#!/usr/bin/env bash
set -euo pipefail
POD_NAME="${POD_NAME:-kiki-ops}"
DB_CONTAINER="${DB_CONTAINER:-kiki-ops-db}"
APP_CONTAINER="${APP_CONTAINER:-kiki-ops-app}"
WORKER_CONTAINER="${WORKER_CONTAINER:-kiki-ops-worker}"
DB_VOLUME="${DB_VOLUME:-ansible-llm-db-data}"
APP_IMAGE="${APP_IMAGE:-kiki-ops:v1}"
POSTGRES_IMAGE="${POSTGRES_IMAGE:-docker.io/pgvector/pgvector:0.8.2-pg16-trixie}"
APP_PORT="${APP_PORT:-8000}"
DB_PORT="${DB_PORT:-}"
POSTGRES_USER="${POSTGRES_USER:-example_ops}"
POSTGRES_PASSWORD="${POSTGRES_PASSWORD:?Set POSTGRES_PASSWORD}"
POSTGRES_DB="${POSTGRES_DB:-example_ops}"
SKIP_BUILD="${SKIP_BUILD:-false}"
ENABLE_COLLECTION_WORKER="${ENABLE_COLLECTION_WORKER:-false}"
KIKI_BACKEND="${KIKI_BACKEND:-go}"
case "${KIKI_BACKEND}" in go|python) ;; *) echo "KIKI_BACKEND must be go or python" >&2; exit 1 ;; esac
ENABLE_MONITOR_WORKER="${ENABLE_MONITOR_WORKER:-false}"
ENABLE_JOB_SCHEDULER="${ENABLE_JOB_SCHEDULER:-true}"
MONITOR_CONTAINER="${MONITOR_CONTAINER:-kiki-ops-monitor}"
SCHEDULER_CONTAINER="${SCHEDULER_CONTAINER:-kiki-ops-scheduler}"
WORKER_SSH_DIR="${WORKER_SSH_DIR:-}"
PODMAN="${PODMAN:-podman}"
PODMAN_CGROUP_MANAGER="${PODMAN_CGROUP_MANAGER:-cgroupfs}"
BUILD_ISOLATION="${BUILD_ISOLATION:-chroot}"
PODMAN_ARGS=(--cgroup-manager "${PODMAN_CGROUP_MANAGER}")

[ -f ".env" ] || { echo ".env file not found"; exit 1; }

if "${PODMAN}" "${PODMAN_ARGS[@]}" pod exists "${POD_NAME}"; then
  "${PODMAN}" "${PODMAN_ARGS[@]}" pod rm -f "${POD_NAME}" >/dev/null 2>&1 || true
fi

POD_PORT_ARGS=(-p "${APP_PORT}:8000")
if [ -n "${DB_PORT}" ]; then
  POD_PORT_ARGS+=(-p "${DB_PORT}:5432")
else
  echo "DB_PORT is empty; PostgreSQL will be available only inside the pod."
fi

"${PODMAN}" "${PODMAN_ARGS[@]}" pod create --name "${POD_NAME}" "${POD_PORT_ARGS[@]}"
"${PODMAN}" "${PODMAN_ARGS[@]}" volume exists "${DB_VOLUME}" || "${PODMAN}" "${PODMAN_ARGS[@]}" volume create "${DB_VOLUME}"

"${PODMAN}" "${PODMAN_ARGS[@]}" run -d \
  --name "${DB_CONTAINER}" \
  --pod "${POD_NAME}" \
  -e POSTGRES_USER="${POSTGRES_USER}" \
  -e POSTGRES_PASSWORD="${POSTGRES_PASSWORD}" \
  -e POSTGRES_DB="${POSTGRES_DB}" \
  -v "${DB_VOLUME}:/var/lib/postgresql/data:Z" \
  -v "./scripts/init_db.sql:/docker-entrypoint-initdb.d/010-pgvector.sql:ro,Z" \
  "${POSTGRES_IMAGE}"

for _ in $(seq 1 30); do
  if "${PODMAN}" "${PODMAN_ARGS[@]}" exec "${DB_CONTAINER}" \
    pg_isready -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

"${PODMAN}" "${PODMAN_ARGS[@]}" exec "${DB_CONTAINER}" \
  psql -v ON_ERROR_STOP=1 -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" \
  -f /docker-entrypoint-initdb.d/010-pgvector.sql

CONTAINERFILE=Containerfile
COLLECTION_COMMAND=(python scripts/run_collection_worker.py)
if [ "${KIKI_BACKEND}" = "go" ]; then
  CONTAINERFILE=Containerfile.golang
  COLLECTION_COMMAND=(kiki-ops collections)
fi
if [ "${SKIP_BUILD}" != "true" ]; then
  BUILDAH_ISOLATION="${BUILD_ISOLATION}" "${PODMAN}" "${PODMAN_ARGS[@]}" build --isolation="${BUILD_ISOLATION}" -f "${CONTAINERFILE}" -t "${APP_IMAGE}" .
fi

"${PODMAN}" "${PODMAN_ARGS[@]}" run -d \
  --name "${APP_CONTAINER}" \
  --pod "${POD_NAME}" \
  --env-file .env \
  -v "./data:/app/data:z" \
  -v "./inventories:/app/inventories:z" \
  "${APP_IMAGE}"

if [ "${KIKI_BACKEND}" = "go" ]; then
  # The main container applies the schema before the workers start.
  for _ in $(seq 1 30); do
    if "${PODMAN}" "${PODMAN_ARGS[@]}" exec "${APP_CONTAINER}" curl -fsS http://127.0.0.1:8000/health/ready >/dev/null 2>&1; then
      break
    fi
    sleep 1
  done
  "${PODMAN}" "${PODMAN_ARGS[@]}" exec "${APP_CONTAINER}" curl -fsS http://127.0.0.1:8000/health/ready >/dev/null
fi

if [ "${ENABLE_COLLECTION_WORKER}" = "true" ]; then
  WORKER_SSH_ARGS=()
  if [ -n "${WORKER_SSH_DIR}" ]; then
    WORKER_SSH_ARGS=(-v "${WORKER_SSH_DIR}:/root/.ssh:ro,Z")
  fi
  "${PODMAN}" "${PODMAN_ARGS[@]}" run -d \
    --name "${WORKER_CONTAINER}" \
    --pod "${POD_NAME}" \
    --env-file .env \
    -v "./data:/app/data:z" \
    -v "./inventories:/app/inventories:z" \
    "${WORKER_SSH_ARGS[@]}" \
    "${APP_IMAGE}" \
    "${COLLECTION_COMMAND[@]}"
fi

if [ "${KIKI_BACKEND}" = "go" ]; then
  if [ "${ENABLE_MONITOR_WORKER}" = "true" ]; then
    "${PODMAN}" "${PODMAN_ARGS[@]}" run -d --name "${MONITOR_CONTAINER}" --pod "${POD_NAME}" --env-file .env -v "./data:/app/data:z" -v "./inventories:/app/inventories:z" "${APP_IMAGE}" kiki-ops monitor
  fi
  if [ "${ENABLE_JOB_SCHEDULER}" = "true" ]; then
    "${PODMAN}" "${PODMAN_ARGS[@]}" run -d --name "${SCHEDULER_CONTAINER}" --pod "${POD_NAME}" --env-file .env -v "./data:/app/data:z" -v "./inventories:/app/inventories:z" "${APP_IMAGE}" kiki-ops scheduler
  fi
fi

"${PODMAN}" "${PODMAN_ARGS[@]}" ps --pod


