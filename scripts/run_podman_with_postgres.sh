#!/usr/bin/env bash
set -euo pipefail

POD_NAME="kiki-ops"
APP_IMAGE="kiki-ops:v1"
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

cd "${ROOT_DIR}"
APP_IMAGE="$APP_IMAGE" POD_NAME="$POD_NAME" bash build.sh
