#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${ROOT_DIR}"

PODMAN="${PODMAN:-podman}"
POD_NAME="${OBSERVABILITY_POD_NAME:-kiki-observability}"
PROMETHEUS_IMAGE="${PROMETHEUS_IMAGE:-quay.io/prometheus/prometheus:v3.12.0}"
LOKI_IMAGE="${LOKI_IMAGE:-docker.io/grafana/loki:3.7.2}"
GRAFANA_IMAGE="${GRAFANA_IMAGE:-docker.io/grafana/grafana:13.1.0}"
ALERTMANAGER_IMAGE="${ALERTMANAGER_IMAGE:-quay.io/prometheus/alertmanager:v0.32.1}"
OBSERVABILITY_BIND="${OBSERVABILITY_BIND:-127.0.0.1}"
LOKI_BIND="${LOKI_BIND:-0.0.0.0}"
GRAFANA_ADMIN_USER="${GRAFANA_ADMIN_USER:-admin}"
: "${GRAFANA_ADMIN_PASSWORD:?Set GRAFANA_ADMIN_PASSWORD before starting the observability stack}"

python3 scripts/render_alertmanager_config.py \
  --output data/observability/alertmanager.yml

python3 scripts/render_prometheus_targets.py \
  --inventory inventories/lab/hosts.yml \
  --inventory inventories/prod/hosts.yml \
  --output observability/prometheus/targets/vms.json

if "${PODMAN}" pod exists "${POD_NAME}"; then
  "${PODMAN}" pod rm -f "${POD_NAME}"
fi

"${PODMAN}" pod create \
  --name "${POD_NAME}" \
  -p "${OBSERVABILITY_BIND}:9090:9090" \
  -p "${LOKI_BIND}:3100:3100" \
  -p "${OBSERVABILITY_BIND}:3000:3000" \
  -p "${OBSERVABILITY_BIND}:9093:9093"

for volume in kiki-prometheus-data kiki-loki-data kiki-grafana-data kiki-alertmanager-data; do
  "${PODMAN}" volume exists "${volume}" || "${PODMAN}" volume create "${volume}"
done

"${PODMAN}" run -d --name kiki-alertmanager --pod "${POD_NAME}" \
  -v "./data/observability/alertmanager.yml:/etc/alertmanager/alertmanager.yml:ro,Z" \
  -v "kiki-alertmanager-data:/alertmanager:Z" \
  "${ALERTMANAGER_IMAGE}" \
  --config.file=/etc/alertmanager/alertmanager.yml --storage.path=/alertmanager

"${PODMAN}" run -d --name kiki-prometheus --pod "${POD_NAME}" \
  -v "./observability/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro,Z" \
  -v "./observability/prometheus/rules:/etc/prometheus/rules:ro,Z" \
  -v "./observability/prometheus/targets:/etc/prometheus/targets:ro,Z" \
  -v "kiki-prometheus-data:/prometheus:Z" \
  "${PROMETHEUS_IMAGE}" \
  --config.file=/etc/prometheus/prometheus.yml --storage.tsdb.path=/prometheus \
  --storage.tsdb.retention.time=30d --web.enable-lifecycle

"${PODMAN}" run -d --name kiki-loki --pod "${POD_NAME}" \
  -v "./observability/loki/loki.yml:/etc/loki/local-config.yaml:ro,Z" \
  -v "kiki-loki-data:/loki:Z" \
  "${LOKI_IMAGE}" -config.file=/etc/loki/local-config.yaml

"${PODMAN}" run -d --name kiki-grafana --pod "${POD_NAME}" \
  -e GF_SECURITY_ADMIN_USER="${GRAFANA_ADMIN_USER}" \
  -e GF_SECURITY_ADMIN_PASSWORD="${GRAFANA_ADMIN_PASSWORD}" \
  -e GF_USERS_ALLOW_SIGN_UP=false \
  -v "./observability/grafana/provisioning:/etc/grafana/provisioning:ro,Z" \
  -v "./observability/grafana/dashboards:/var/lib/grafana/dashboards:ro,Z" \
  -v "kiki-grafana-data:/var/lib/grafana:Z" \
  "${GRAFANA_IMAGE}"

"${PODMAN}" ps --pod
echo "Grafana:      http://${OBSERVABILITY_BIND}:3000"
echo "Prometheus:   http://${OBSERVABILITY_BIND}:9090"
echo "Alertmanager: http://${OBSERVABILITY_BIND}:9093"
echo "Loki ingest:  http://${LOKI_BIND}:3100/loki/api/v1/push"
