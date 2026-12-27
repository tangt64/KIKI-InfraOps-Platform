#!/usr/bin/env bash
set -euo pipefail

podman build -t kiki-ops:v1 .
podman run --replace --rm -it \
  --name kiki-ops \
  --env-file .env \
  -p 8000:8000 \
  -v ./data:/app/data:Z \
  -v ./inventories:/app/inventories:Z \
  kiki-ops:v1
