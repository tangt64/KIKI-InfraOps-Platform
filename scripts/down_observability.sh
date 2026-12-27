#!/usr/bin/env bash
set -euo pipefail

PODMAN="${PODMAN:-podman}"
POD_NAME="${OBSERVABILITY_POD_NAME:-kiki-observability}"

if "${PODMAN}" pod exists "${POD_NAME}"; then
  "${PODMAN}" pod rm -f "${POD_NAME}"
fi
