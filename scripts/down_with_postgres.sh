#!/usr/bin/env bash
set -euo pipefail
POD_NAME="${POD_NAME:-kiki-ops}"
REMOVE_POD="${REMOVE_POD:-false}"
if podman pod exists "${POD_NAME}"; then
  podman pod stop "${POD_NAME}" || true
  if [ "${REMOVE_POD}" = "true" ]; then
    podman pod rm -f "${POD_NAME}" || true
  fi
fi
