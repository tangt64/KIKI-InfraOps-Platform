#!/usr/bin/env bash
set -euo pipefail

# Standalone model service; compose.llama.yml also deploys the application.
: "${MODEL_PATH:?Set MODEL_PATH to an existing GGUF file}"
RUNTIME="${RUNTIME:-podman}"
CONTAINER_NAME="${CONTAINER_NAME:-kiki-ops-llama}"
HOST_PORT="${HOST_PORT:-8080}"
CTX="${CTX:-8192}"
NGPU="${NGPU:-0}"
LLAMA_IMAGE="${LLAMA_IMAGE:-ghcr.io/ggml-org/llama.cpp:server-b9445}"
[[ -f "$MODEL_PATH" ]] || { echo 'Model file not found' >&2; exit 1; }
MODEL_DIR="$(cd -- "$(dirname -- "$MODEL_PATH")" && pwd)"
MODEL_FILE="$(basename -- "$MODEL_PATH")"
GPU_ARGS=()
if [[ "$NGPU" != 0 ]]; then
  : "${LLAMA_GPU_IMAGE:?Set a tested llama.cpp GPU server image}"
  LLAMA_IMAGE="$LLAMA_GPU_IMAGE"
  if [[ "$RUNTIME" == podman ]]; then
    GPU_ARGS=(--device nvidia.com/gpu=all)
  else
    GPU_ARGS=(--gpus all)
  fi
fi
# No implicit rm/replace: an existing container name produces an actionable error.
"$RUNTIME" run -d --name "$CONTAINER_NAME" \
  "${GPU_ARGS[@]}" \
  -p "127.0.0.1:$HOST_PORT:8080" \
  -v "$MODEL_DIR:/models:ro" \
  "$LLAMA_IMAGE" \
  --model "/models/$MODEL_FILE" --alias kiki-ops \
  --host 0.0.0.0 --port 8080 --ctx-size "$CTX" --n-gpu-layers "$NGPU"
