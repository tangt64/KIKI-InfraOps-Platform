#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "${ROOT_DIR}"

APP_IMAGE="${APP_IMAGE:-kiki-ops:v1}"
POD_NAME="${POD_NAME:-kiki-ops}"
PODMAN="${PODMAN:-podman}"
PODMAN_CGROUP_MANAGER="${PODMAN_CGROUP_MANAGER:-cgroupfs}"
BUILD_ISOLATION="${BUILD_ISOLATION:-chroot}"
PODMAN_ARGS=(--cgroup-manager "${PODMAN_CGROUP_MANAGER}")

CONTAINERFILE=Containerfile
if [ "${KIKI_BACKEND:-go}" = "go" ]; then
  CONTAINERFILE=Containerfile.golang
fi

echo "[1/3] Building application image: ${APP_IMAGE}"
BUILDAH_ISOLATION="${BUILD_ISOLATION}" "${PODMAN}" "${PODMAN_ARGS[@]}" build --isolation="${BUILD_ISOLATION}" -f "${CONTAINERFILE}" -t "${APP_IMAGE}" .

echo "[2/3] Removing existing pod if present: ${POD_NAME}"
if "${PODMAN}" "${PODMAN_ARGS[@]}" pod exists "${POD_NAME}"; then
  "${PODMAN}" "${PODMAN_ARGS[@]}" pod rm -f "${POD_NAME}"
else
  echo "Pod not found, skipping remove: ${POD_NAME}"
fi

echo "[3/3] Creating pod and starting services"
SKIP_BUILD=true APP_IMAGE="${APP_IMAGE}" POD_NAME="${POD_NAME}" PODMAN="${PODMAN}" PODMAN_CGROUP_MANAGER="${PODMAN_CGROUP_MANAGER}" bash scripts/up_with_postgres.sh

echo "Done. App URL: http://127.0.0.1:${APP_PORT:-8000}"

