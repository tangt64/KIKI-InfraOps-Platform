#!/usr/bin/env bash
set -euo pipefail
APP_IMAGE="${APP_IMAGE:-kiki-ops:v1}"
CONTAINERFILE=Containerfile.golang
if [ "${KIKI_BACKEND:-go}" = "python" ]; then CONTAINERFILE=Containerfile; fi
podman build -f "${CONTAINERFILE}" -t "${APP_IMAGE}" .
