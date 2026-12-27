#!/usr/bin/env bash
set -euo pipefail
podman logs "${APP_CONTAINER:-kiki-ops-app}" || true
echo
podman logs "${DB_CONTAINER:-kiki-ops-db}" || true
