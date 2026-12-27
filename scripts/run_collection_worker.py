#!/usr/bin/env python3
from __future__ import annotations

import logging
from pathlib import Path
import sys
import time

ROOT_DIR = Path(__file__).resolve().parents[1]
if str(ROOT_DIR) not in sys.path:
    sys.path.insert(0, str(ROOT_DIR))

from sqlalchemy import text

from app.core.config import get_settings
from app.core.db import SessionLocal, engine
from app.services.observability_service import ObservabilityService
from app.services.log_vector_store import LogVectorStore
from app.services.runtime_settings import RuntimeSettingsService


logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s | %(levelname)s | collection-worker | %(message)s",
)
logger = logging.getLogger("collection-worker")
LOCK_ID = 7484941


def parse_targets(raw: str) -> list[tuple[str, str]]:
    targets = []
    for item in raw.split(","):
        value = item.strip()
        if not value:
            continue
        inventory, separator, group = value.partition(":")
        targets.append((inventory.strip(), group.strip() if separator else "all"))
    return targets


def run_cycle(
    service: ObservabilityService,
    targets: list[tuple[str, str]],
    retention_days: int,
) -> None:
    with SessionLocal() as db:
        retention = service.apply_retention(db, retention_days=retention_days)
        logger.info("retention cleanup=%s", retention)
    embedding_cleanup = LogVectorStore().apply_retention()
    logger.info("embedding retention cleanup=%s", embedding_cleanup)
    for inventory, group_name in targets:
        with SessionLocal() as db:
            try:
                run = service.collect_status(db, inventory, group_name)
                logger.info(
                    "collection=%s target=%s/%s status=%s nodes=%s",
                    run.collection_id,
                    inventory,
                    group_name,
                    run.status,
                    run.node_count,
                )
            except Exception:
                logger.exception("collection failed target=%s/%s", inventory, group_name)


def run_worker_loop(
    service: ObservabilityService,
    runtime_settings: RuntimeSettingsService,
) -> None:
    next_scheduled = 0.0
    while True:
        runtime = runtime_settings.get_collection_settings()
        targets = parse_targets(runtime.targets)
        interval = runtime.interval_seconds
        poll_seconds = runtime.queue_poll_seconds
        processed_collection = ""
        with SessionLocal() as db:
            service.update_worker_heartbeat(
                db,
                status="running",
                detail={"targets": targets},
            )
            queued = service.next_queued_collection(db)
            if queued is not None:
                processed_collection = queued.collection_id
                try:
                    run = service.execute_collection(db, queued)
                    logger.info(
                        "queued collection=%s status=%s nodes=%s",
                        run.collection_id,
                        run.status,
                        run.node_count,
                    )
                except Exception:
                    logger.exception("queued collection failed collection=%s", queued.collection_id)

        now = time.monotonic()
        if runtime.enabled and now >= next_scheduled:
            run_cycle(service, targets, runtime.retention_days)
            next_scheduled = time.monotonic() + interval

        with SessionLocal() as db:
            service.update_worker_heartbeat(
                db,
                status="idle",
                detail={
                    "targets": targets,
                    "scheduled_enabled": runtime.enabled,
                    "last_queued_collection": processed_collection,
                    "next_scheduled_in_seconds": max(0, int(next_scheduled - time.monotonic())),
                },
            )
        time.sleep(poll_seconds)


def main() -> None:
    get_settings()
    runtime_settings = RuntimeSettingsService()
    runtime = runtime_settings.get_collection_settings()
    targets = parse_targets(runtime.targets)
    if not targets:
        raise SystemExit("COLLECTION_TARGETS must contain inventory[:group] entries")

    service = ObservabilityService()
    interval = runtime.interval_seconds
    poll_seconds = runtime.queue_poll_seconds
    logger.info(
        "worker started targets=%s interval=%ss queue_poll=%ss",
        targets,
        interval,
        poll_seconds,
    )

    if engine.dialect.name == "postgresql":
        with engine.connect() as lock_connection:
            locked = bool(
                lock_connection.execute(
                    text("SELECT pg_try_advisory_lock(:lock_id)"),
                    {"lock_id": LOCK_ID},
                ).scalar()
            )
            if not locked:
                raise SystemExit("another collection worker holds the PostgreSQL advisory lock")
            try:
                run_worker_loop(service, runtime_settings)
            finally:
                lock_connection.execute(
                    text("SELECT pg_advisory_unlock(:lock_id)"),
                    {"lock_id": LOCK_ID},
                )
        return

    logger.warning("non-PostgreSQL worker mode has no cross-process advisory lock")
    run_worker_loop(service, runtime_settings)


if __name__ == "__main__":
    main()
