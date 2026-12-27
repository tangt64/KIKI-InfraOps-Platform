#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

PODMAN="${PODMAN:-podman}"
DB_CONTAINER="${DB_CONTAINER:-kiki-ops-db}"
POSTGRES_USER="${POSTGRES_USER:-example_ops}"
POSTGRES_DB="${POSTGRES_DB:-example_ops}"
BACKUP_ROOT="${BACKUP_ROOT:-${ROOT_DIR}/backups}"
BACKUP_RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-14}"
INCLUDE_JOB_ARTIFACTS="${INCLUDE_JOB_ARTIFACTS:-false}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TARGET="${BACKUP_ROOT}/${STAMP}"

case "$(cd "$(dirname "${BACKUP_ROOT}")" && pwd)/$(basename "${BACKUP_ROOT}")" in
  "${ROOT_DIR}"/*) ;;
  *) echo "BACKUP_ROOT must be inside the repository workspace"; exit 1 ;;
esac

mkdir -p "${TARGET}"

"${PODMAN}" exec "${DB_CONTAINER}" \
  pg_dump -U "${POSTGRES_USER}" -d "${POSTGRES_DB}" -Fc \
  > "${TARGET}/database.dump"

tar -czf "${TARGET}/configuration.tar.gz" \
  inventories observability alembic.ini migrations scripts/init_db.sql

if [ "${INCLUDE_JOB_ARTIFACTS}" = "true" ] && [ -d data/jobs ]; then
  tar -czf "${TARGET}/job-artifacts.tar.gz" data/jobs
fi

cat > "${TARGET}/manifest.txt" <<EOF
created_at=${STAMP}
database=${POSTGRES_DB}
job_artifacts=${INCLUDE_JOB_ARTIFACTS}
git_commit=$(git rev-parse --verify HEAD 2>/dev/null || echo unknown)
EOF

find "${BACKUP_ROOT}" -mindepth 1 -maxdepth 1 -type d \
  -mtime "+${BACKUP_RETENTION_DAYS}" -exec rm -rf -- {} +

echo "backup created: ${TARGET}"
