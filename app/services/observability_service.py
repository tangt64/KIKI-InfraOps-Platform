from __future__ import annotations

from datetime import UTC, datetime, timedelta
import json
from pathlib import Path
import shutil
from typing import Any
from uuid import uuid4

import yaml
from sqlalchemy import desc, select
from sqlalchemy.orm import Session

from app.core.config import get_settings
from app.models.observability import (
    AnalysisRun,
    CollectionRun,
    Node,
    NodeSnapshot,
    WorkerHeartbeat,
)
from app.services.artifact_store import ArtifactStore
from app.services.executor import ExecutorService
from app.services.loki_client import LokiClient
from app.services.prometheus_client import PrometheusClient


class ObservabilityService:
    def __init__(self) -> None:
        self.settings = get_settings()
        self.artifacts = ArtifactStore()
        self.executor = ExecutorService()
        self.loki = LokiClient()
        self.prometheus = PrometheusClient()

    @staticmethod
    def _id(prefix: str) -> str:
        stamp = datetime.now(UTC).strftime("%Y%m%d%H%M%S")
        return f"{prefix}-{stamp}-{uuid4().hex[:8]}"

    def sync_inventory(self, db: Session, inventory: str) -> list[Node]:
        path = Path("inventories") / inventory / "hosts.yml"
        if inventory not in self.settings.inventory_list or not path.exists():
            raise ValueError(f"Inventory not found: {inventory}")
        payload = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
        all_node = payload.get("all") or {}
        all_vars = all_node.get("vars") or {}
        inventory_hosts: dict[str, dict[str, Any]] = {}
        for hostname, host_vars, groups in self._iter_hosts(all_node):
            entry = inventory_hosts.setdefault(
                hostname,
                {"variables": {}, "groups": set()},
            )
            entry["variables"].update(host_vars)
            entry["groups"].update(groups)

        synced = []
        active_node_ids = set()
        for hostname, entry in inventory_hosts.items():
            variables = {**all_vars, **entry["variables"]}
            node_id = f"{inventory}:{hostname}"
            node = db.scalar(select(Node).where(Node.node_id == node_id))
            if node is None:
                node = Node(node_id=node_id, inventory=inventory, hostname=hostname)
            node.address = str(variables.get("ansible_host") or hostname)
            node.groups = sorted(entry["groups"])
            node.enabled = bool(variables.get("monitoring_enabled", True))
            db.add(node)
            synced.append(node)
            active_node_ids.add(node_id)

        existing_nodes = db.scalars(select(Node).where(Node.inventory == inventory)).all()
        for node in existing_nodes:
            if node.node_id not in active_node_ids:
                node.enabled = False
                db.add(node)
        db.commit()
        for node in synced:
            db.refresh(node)
        return synced

    def sync_all_inventories(self, db: Session) -> list[Node]:
        nodes = []
        for inventory in self.settings.inventory_list:
            try:
                nodes.extend(self.sync_inventory(db, inventory))
            except ValueError:
                continue
        return nodes

    def collect_status(self, db: Session, inventory: str, group_name: str = "all") -> CollectionRun:
        run = self.queue_status(db, inventory, group_name)
        return self.execute_collection(db, run)

    def queue_status(self, db: Session, inventory: str, group_name: str = "all") -> CollectionRun:
        self.sync_inventory(db, inventory)
        collection_id = self._id("collection")
        artifact_dir = self.artifacts.job_dir(collection_id)
        run = CollectionRun(
            collection_id=collection_id,
            kind="status",
            inventory=inventory,
            group_name=group_name,
            status="queued",
            artifact_dir=str(artifact_dir),
        )
        db.add(run)
        db.commit()
        db.refresh(run)
        return run

    def execute_collection(self, db: Session, run: CollectionRun) -> CollectionRun:
        run.status = "running"
        db.add(run)
        db.commit()
        inventory_path = Path("inventories") / run.inventory / "hosts.yml"
        try:
            result = self.executor.collect_node_status(
                run.collection_id,
                inventory_path,
                run.group_name,
            )
            node_count = self._ingest_snapshots(db, run) if result.ok else 0
            run.status = "completed" if result.ok else "failed"
            run.summary = result.summary
            run.node_count = node_count
        except Exception as exc:
            run.status = "failed"
            run.summary = f"Node status collection failed: {exc}"
            run.node_count = 0
        finally:
            run.finished_at = datetime.now(UTC)
            db.add(run)
            db.commit()
            db.refresh(run)
        return run

    def next_queued_collection(self, db: Session) -> CollectionRun | None:
        return db.scalar(
            select(CollectionRun)
            .where(CollectionRun.status == "queued")
            .order_by(CollectionRun.created_at)
            .limit(1)
        )

    def update_worker_heartbeat(
        self,
        db: Session,
        *,
        status: str,
        detail: dict[str, Any] | None = None,
        worker_name: str = "collection-worker",
    ) -> WorkerHeartbeat:
        heartbeat = db.scalar(
            select(WorkerHeartbeat).where(WorkerHeartbeat.worker_name == worker_name)
        )
        if heartbeat is None:
            heartbeat = WorkerHeartbeat(worker_name=worker_name, last_seen_at=datetime.now(UTC))
        heartbeat.status = status
        heartbeat.detail = detail or {}
        heartbeat.last_seen_at = datetime.now(UTC)
        db.add(heartbeat)
        db.commit()
        db.refresh(heartbeat)
        return heartbeat

    def worker_status(self, db: Session, worker_name: str = "collection-worker") -> dict[str, Any]:
        heartbeat = db.scalar(
            select(WorkerHeartbeat).where(WorkerHeartbeat.worker_name == worker_name)
        )
        if heartbeat is None:
            return {"worker_name": worker_name, "status": "unknown", "last_seen_at": None}
        last_seen = heartbeat.last_seen_at
        if last_seen.tzinfo is None:
            last_seen = last_seen.replace(tzinfo=UTC)
        stale_after = timedelta(
            seconds=max(
                60,
                self.settings.ansible_command_timeout + self.settings.collection_queue_poll_seconds * 3,
            )
        )
        status = heartbeat.status
        if datetime.now(UTC) - last_seen > stale_after:
            status = "stale"
        return {
            "worker_name": heartbeat.worker_name,
            "status": status,
            "detail": heartbeat.detail,
            "last_seen_at": heartbeat.last_seen_at,
        }

    def _ingest_snapshots(self, db: Session, run: CollectionRun) -> int:
        status_dir = Path(run.artifact_dir) / "node-status"
        count = 0
        for path in sorted(status_dir.glob("*.json")):
            try:
                payload = json.loads(path.read_text(encoding="utf-8"))
            except (OSError, json.JSONDecodeError):
                continue
            hostname = str(payload.get("host") or path.stem)
            node_id = f"{run.inventory}:{hostname}"
            node = db.scalar(select(Node).where(Node.node_id == node_id))
            if node is None:
                node = Node(
                    node_id=node_id,
                    inventory=run.inventory,
                    hostname=hostname,
                    address=str(payload.get("ansible_host") or hostname),
                    groups=[],
                )
            collected_at = self._parse_datetime(payload.get("collected_at"))
            failed_services = payload.get("failed_services") or []
            loki_result = self.loki.recent_critical_logs(hostname)
            prometheus_result = self.prometheus.target_status(hostname)
            critical_logs = loki_result.events
            payload["recent_critical_logs"] = critical_logs
            memory = payload.get("memory") or {}
            mounts = payload.get("mounts") or []
            cpu = payload.get("cpu") or {}
            memory_used = self._memory_used_percent(memory)
            disk_used = self._disk_max_used_percent(mounts)
            cpu_load = self._load_1m(cpu.get("load_average_raw"))
            cpu_vcpus = self._int_or_none(cpu.get("vcpus"))
            source_status = {
                "ansible": {"status": "ok"},
                "loki": {"status": loki_result.status, "error": loki_result.error},
                "prometheus": {
                    "status": prometheus_result.status,
                    "up": prometheus_result.up,
                    "error": prometheus_result.error,
                },
            }
            health, health_reason = self._health_assessment(
                failed_services,
                memory_used,
                disk_used,
                len(critical_logs),
                cpu_load,
                cpu_vcpus,
                source_status,
            )
            snapshot = NodeSnapshot(
                node_id=node_id,
                collection_id=run.collection_id,
                collected_at=collected_at,
                cpu_load_1m=cpu_load,
                cpu_vcpus=cpu_vcpus,
                memory_used_percent=memory_used,
                disk_max_used_percent=disk_used,
                failed_service_count=len(failed_services),
                critical_log_count=len(critical_logs),
                health_status=health,
                health_reason=health_reason,
                source_status=source_status,
                payload=payload,
            )
            node.last_seen_at = collected_at
            node.health_status = health
            db.add(node)
            db.add(snapshot)
            count += 1
        db.commit()
        return count

    def list_nodes(self, db: Session) -> list[dict[str, Any]]:
        nodes = list(db.scalars(select(Node).order_by(Node.inventory, Node.hostname)).all())
        return [self.node_to_dict(db, node) for node in nodes]

    def get_node(self, db: Session, node_id: str) -> Node | None:
        return db.scalar(select(Node).where(Node.node_id == node_id))

    def node_to_dict(self, db: Session, node: Node) -> dict[str, Any]:
        snapshot = db.scalar(
            select(NodeSnapshot)
            .where(NodeSnapshot.node_id == node.node_id)
            .order_by(desc(NodeSnapshot.collected_at))
            .limit(1)
        )
        health_status = node.health_status
        if node.last_seen_at:
            last_seen = node.last_seen_at
            if last_seen.tzinfo is None:
                last_seen = last_seen.replace(tzinfo=UTC)
            stale_after = timedelta(minutes=max(1, self.settings.node_stale_minutes))
            if datetime.now(UTC) - last_seen > stale_after:
                health_status = "stale"
        return {
            "node_id": node.node_id,
            "inventory": node.inventory,
            "hostname": node.hostname,
            "address": node.address,
            "groups": node.groups or [],
            "enabled": node.enabled,
            "health_status": health_status,
            "last_seen_at": node.last_seen_at,
            "latest_snapshot": self.snapshot_to_dict(snapshot) if snapshot else None,
        }

    def list_snapshots(self, db: Session, node_id: str, limit: int = 100) -> list[dict[str, Any]]:
        stmt = (
            select(NodeSnapshot)
            .where(NodeSnapshot.node_id == node_id)
            .order_by(desc(NodeSnapshot.collected_at))
            .limit(max(1, min(limit, 500)))
        )
        return [self.snapshot_to_dict(item) for item in db.scalars(stmt).all()]

    @staticmethod
    def snapshot_to_dict(snapshot: NodeSnapshot) -> dict[str, Any]:
        return {
            "id": snapshot.id,
            "node_id": snapshot.node_id,
            "collection_id": snapshot.collection_id,
            "collected_at": snapshot.collected_at.isoformat() if snapshot.collected_at else None,
            "cpu_load_1m": snapshot.cpu_load_1m,
            "cpu_vcpus": snapshot.cpu_vcpus,
            "memory_used_percent": snapshot.memory_used_percent,
            "disk_max_used_percent": snapshot.disk_max_used_percent,
            "failed_service_count": snapshot.failed_service_count,
            "critical_log_count": snapshot.critical_log_count,
            "health_status": snapshot.health_status,
            "health_reason": snapshot.health_reason,
            "source_status": snapshot.source_status,
            "payload": snapshot.payload,
        }

    def list_collections(self, db: Session, limit: int = 100) -> list[CollectionRun]:
        stmt = select(CollectionRun).order_by(desc(CollectionRun.created_at)).limit(max(1, min(limit, 500)))
        return list(db.scalars(stmt).all())

    def get_collection(self, db: Session, collection_id: str) -> CollectionRun | None:
        return db.scalar(select(CollectionRun).where(CollectionRun.collection_id == collection_id))

    def latest_snapshot(self, db: Session, node_id: str) -> NodeSnapshot | None:
        return db.scalar(
            select(NodeSnapshot)
            .where(NodeSnapshot.node_id == node_id)
            .order_by(desc(NodeSnapshot.collected_at))
            .limit(1)
        )

    def save_analysis(
        self,
        db: Session,
        *,
        node_id: str,
        snapshot_id: int | None,
        model: str,
        summary: str,
        evidence: dict[str, Any],
        status: str = "completed",
    ) -> AnalysisRun:
        run = AnalysisRun(
            analysis_id=self._id("analysis"),
            node_id=node_id,
            snapshot_id=snapshot_id,
            model=model,
            status=status,
            summary=summary,
            evidence=evidence,
        )
        db.add(run)
        db.commit()
        db.refresh(run)
        return run

    def list_analyses(self, db: Session, node_id: str, limit: int = 50) -> list[AnalysisRun]:
        stmt = (
            select(AnalysisRun)
            .where(AnalysisRun.node_id == node_id)
            .order_by(desc(AnalysisRun.created_at))
            .limit(max(1, min(limit, 200)))
        )
        return list(db.scalars(stmt).all())

    def apply_retention(self, db: Session, retention_days: int | None = None) -> dict[str, int]:
        days = max(1, retention_days or self.settings.collection_retention_days)
        cutoff = datetime.now(UTC) - timedelta(days=days)
        expired_runs = list(
            db.scalars(select(CollectionRun).where(CollectionRun.created_at < cutoff)).all()
        )
        jobs_root = self.settings.jobs_dir.resolve()
        removed_artifacts = 0
        for run in expired_runs:
            artifact_dir = Path(run.artifact_dir).resolve()
            if jobs_root in artifact_dir.parents and artifact_dir.name.startswith("collection-") and artifact_dir.exists():
                shutil.rmtree(artifact_dir)
                removed_artifacts += 1
        snapshots = db.query(NodeSnapshot).filter(NodeSnapshot.created_at < cutoff).delete(
            synchronize_session=False
        )
        analyses = db.query(AnalysisRun).filter(AnalysisRun.created_at < cutoff).delete(
            synchronize_session=False
        )
        collections = db.query(CollectionRun).filter(CollectionRun.created_at < cutoff).delete(
            synchronize_session=False
        )
        db.commit()
        return {
            "snapshots": snapshots,
            "analyses": analyses,
            "collections": collections,
            "artifacts": removed_artifacts,
        }

    @staticmethod
    def _iter_hosts(node: dict, groups: list[str] | None = None):
        groups = groups or []
        for hostname, variables in (node.get("hosts") or {}).items():
            yield str(hostname), variables or {}, groups
        for group_name, child in (node.get("children") or {}).items():
            yield from ObservabilityService._iter_hosts(child or {}, [*groups, str(group_name)])

    @staticmethod
    def _parse_datetime(value: Any) -> datetime:
        if not value:
            return datetime.now(UTC)
        try:
            parsed = datetime.fromisoformat(str(value).replace("Z", "+00:00"))
            return parsed if parsed.tzinfo else parsed.replace(tzinfo=UTC)
        except ValueError:
            return datetime.now(UTC)

    @staticmethod
    def _memory_used_percent(memory: dict) -> float | None:
        total = float(memory.get("total_mb") or 0)
        available = float(memory.get("available_mb") or memory.get("free_mb") or 0)
        if total <= 0:
            return None
        return round(max(0.0, min(100.0, (1 - available / total) * 100)), 2)

    @staticmethod
    def _disk_max_used_percent(mounts: list) -> float | None:
        values = []
        for mount in mounts:
            total = float(mount.get("size_total") or 0)
            available = float(mount.get("size_available") or 0)
            if total > 0:
                values.append((1 - available / total) * 100)
        return round(max(values), 2) if values else None

    @staticmethod
    def _load_1m(value: Any) -> float | None:
        try:
            return float(str(value or "").split()[0])
        except (ValueError, IndexError):
            return None

    @staticmethod
    def _int_or_none(value: Any) -> int | None:
        try:
            return int(value)
        except (TypeError, ValueError):
            return None

    @staticmethod
    def _health_status(
        failed_services: list,
        memory: float | None,
        disk: float | None,
        critical_logs: int = 0,
        cpu_load: float | None = None,
        cpu_vcpus: int | None = None,
    ) -> str:
        return ObservabilityService._health_assessment(
            failed_services,
            memory,
            disk,
            critical_logs,
            cpu_load,
            cpu_vcpus,
            {},
        )[0]

    @staticmethod
    def _health_assessment(
        failed_services: list,
        memory: float | None,
        disk: float | None,
        critical_logs: int = 0,
        cpu_load: float | None = None,
        cpu_vcpus: int | None = None,
        source_status: dict[str, Any] | None = None,
    ) -> tuple[str, str]:
        source_status = source_status or {}
        prometheus = source_status.get("prometheus") or {}
        loki = source_status.get("loki") or {}
        reasons = []
        normalized_load = (
            cpu_load / cpu_vcpus
            if cpu_load is not None and cpu_vcpus is not None and cpu_vcpus > 0
            else None
        )
        if prometheus.get("status") == "ok" and prometheus.get("up") is False:
            return "unreachable", "Prometheus reports node_exporter down"
        if (
            failed_services
            or critical_logs >= 10
            or (disk is not None and disk >= 95)
            or (normalized_load is not None and normalized_load >= 2)
        ):
            if failed_services:
                reasons.append(f"failed services={len(failed_services)}")
            if critical_logs >= 10:
                reasons.append(f"critical logs={critical_logs}")
            if disk is not None and disk >= 95:
                reasons.append(f"disk={disk:.1f}%")
            if normalized_load is not None and normalized_load >= 2:
                reasons.append(f"load/vCPU={normalized_load:.2f}")
            return "critical", ", ".join(reasons)
        if (
            critical_logs > 0
            or (memory is not None and memory >= 90)
            or (disk is not None and disk >= 85)
            or (normalized_load is not None and normalized_load >= 1)
        ):
            if critical_logs > 0:
                reasons.append(f"critical logs={critical_logs}")
            if memory is not None and memory >= 90:
                reasons.append(f"memory={memory:.1f}%")
            if disk is not None and disk >= 85:
                reasons.append(f"disk={disk:.1f}%")
            if normalized_load is not None and normalized_load >= 1:
                reasons.append(f"load/vCPU={normalized_load:.2f}")
            return "warning", ", ".join(reasons)
        unavailable = [
            name
            for name, value in (("Prometheus", prometheus), ("Loki", loki))
            if value.get("status") in {"unavailable", "missing"}
        ]
        if unavailable:
            return "degraded", f"observability source unavailable: {', '.join(unavailable)}"
        return "healthy", "no warning or critical conditions"
