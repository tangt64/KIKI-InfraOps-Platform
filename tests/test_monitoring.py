import asyncio
import json
import time
import unittest
from types import SimpleNamespace
from unittest.mock import AsyncMock, Mock, patch
from sqlalchemy import create_engine, select
from sqlalchemy.orm import sessionmaker
from sqlalchemy.pool import StaticPool
from fastapi import FastAPI
from fastapi.testclient import TestClient
from app.core.db import Base, get_db
from app.models.monitoring import MonitorTarget, MonitorRun
from app.models.observability import Node
from app.services.monitoring import observe, evaluate, MonitorWorker
from app.api import routes_monitoring as api
from app.api.auth import require_platform_user

METRICS = dict(load=0.2, cpus=2, memory=20, disk=30, failed_count=0, failed_services=[])


def llm(tool="none", verdict="normal"):
    return SimpleNamespace(chat=AsyncMock(side_effect=[
        SimpleNamespace(content=json.dumps({"tool": tool, "summary": "근거를 추가 확인합니다."})),
        SimpleNamespace(content=json.dumps({"verdict": verdict, "summary": "관측된 범위에 이상 신호가 없습니다.", "next_checks": []}))
    ]))


class MonitorAgentTests(unittest.TestCase):
    def test_normal_and_bounded_tools(self):
        ssh = Mock()
        ssh.execute.side_effect = [json.dumps(METRICS), "sample journal"]
        client = llm("journal")
        result = asyncio.run(observe(None, "monitor", {}, Mock(), ssh, client))
        self.assertEqual(result["health"], "normal")
        self.assertEqual(client.chat.await_count, 2)
        self.assertEqual(ssh.execute.call_count, 2)
        self.assertEqual(ssh.execute.call_args.kwargs, {"collect": True, "hours": 1, "lines": 100})

    def test_warning_cannot_be_overridden(self):
        ssh = Mock()
        ssh.execute.return_value = json.dumps({**METRICS, "disk": 95})
        result = asyncio.run(observe(None, "monitor", {}, Mock(), ssh, llm()))
        self.assertEqual(result["health"], "warning")

    def test_invalid_model_tool_never_executes(self):
        client = SimpleNamespace(chat=AsyncMock(return_value=SimpleNamespace(content='{"tool":"shell","summary":"rm -rf"}')))
        ssh = Mock()
        ssh.execute.return_value = json.dumps(METRICS)
        result = asyncio.run(observe(None, "monitor", {}, Mock(), ssh, client))
        self.assertEqual(result["ai"], "unavailable")
        self.assertEqual(result["health"], "unknown")
        self.assertEqual(ssh.execute.call_count, 1)

    def test_collection_failure_does_not_call_model(self):
        ssh, client = Mock(), llm()
        ssh.execute.side_effect = ValueError("private detail")
        result = asyncio.run(observe(None, "monitor", {}, Mock(), ssh, client))
        self.assertEqual(result["health"], "unknown")
        client.chat.assert_not_called()
        self.assertNotIn("private detail", str(result))

    def test_bad_metrics_fail_closed(self):
        for value in [float("nan"), -1, "20", True]:
            with self.assertRaises(ValueError): evaluate({**METRICS, "disk": value})


class MonitoringStoreTests(unittest.TestCase):
    def setUp(self):
        self.engine = create_engine("sqlite:///:memory:", connect_args={"check_same_thread": False}, poolclass=StaticPool)
        Base.metadata.create_all(self.engine)
        self.sessions = sessionmaker(self.engine, expire_on_commit=False)
        with self.sessions() as db:
            db.add(Node(node_id="lab:test", hostname="test", inventory="lab"))
            db.commit()
        self.app = FastAPI()
        self.app.include_router(api.router)
        def session():
            with self.sessions() as db: yield db
        self.app.dependency_overrides[get_db] = session
        self.app.dependency_overrides[require_platform_user] = lambda: {"username":"test-admin", "role":"admin"}
        self.client = TestClient(self.app)

    def tearDown(self):
        self.client.close()
        self.engine.dispose()

    def test_opt_in_config_and_duplicate_queue(self):
        self.assertFalse(self.client.get("/api/monitoring").json()["targets"][0]["enabled"])
        self.assertEqual(self.client.post("/api/monitoring/lab:test/run").status_code, 200)
        self.assertEqual(self.client.post("/api/monitoring/lab:test/run").status_code, 409)
        self.assertEqual(self.client.put("/api/monitoring/lab:test", json={"interval":1}).status_code, 422)
        self.assertEqual(self.client.put("/api/monitoring/missing", json={}).status_code, 404)

    def test_config_requires_admin(self):
        self.app.dependency_overrides[require_platform_user] = lambda: {"username":"operator", "role":"operator"}
        self.assertEqual(self.client.put("/api/monitoring/lab:test", json={}).status_code, 403)

    def test_real_auth_dependency_rejects_viewer_and_anonymous(self):
        self.app.dependency_overrides.pop(require_platform_user)
        settings = SimpleNamespace(platform_require_auth=True, platform_internal_api_key="")
        with patch("app.api.auth.get_settings", return_value=settings), patch(
            "app.api.auth.platform_identity_for_token", return_value={"username":"reader","role":"viewer"}):
            self.assertEqual(self.client.get("/api/monitoring").status_code, 200)
            self.assertEqual(self.client.post("/api/monitoring/lab:test/run").status_code, 403)
        with patch("app.api.auth.get_settings", return_value=settings), patch(
            "app.api.auth.platform_identity_for_token", return_value=None):
            self.assertEqual(self.client.get("/api/monitoring").status_code, 401)

    def test_repeated_warning_reuses_event_and_disable_stops_schedule(self):
        self.client.put("/api/monitoring/lab:test", json={"enabled": True})
        worker = MonitorWorker(self.sessions)
        with patch("app.services.monitoring.NodeSSHService.resolve", return_value=Mock()), patch(
            "app.services.monitoring.observe", new=AsyncMock(return_value={"health":"warning","signals":["disk"]})):
            worker.tick()
            event = self.client.get("/api/monitoring").json()["targets"][0]["latest"]["event_id"]
            self.client.post("/api/monitoring/lab:test/run")
            worker.tick()
        latest = self.client.get("/api/monitoring").json()["targets"][0]["latest"]
        self.assertEqual(latest["event_id"], event)
        self.assertEqual(latest["occurrences"], 2)
        self.client.put("/api/monitoring/lab:test", json={"enabled": False})
        self.assertFalse(worker.tick())

    def test_worker_runs_once_and_history_is_durable(self):
        self.client.post("/api/monitoring/lab:test/run")
        worker = MonitorWorker(self.sessions)
        with patch("app.services.monitoring.NodeSSHService.resolve", return_value=Mock()), patch(
            "app.services.monitoring.observe", new=AsyncMock(return_value={"health":"normal", "metrics":METRICS})):
            self.assertTrue(worker.tick())
            self.assertFalse(worker.tick())
        data = self.client.get("/api/monitoring").json()
        self.assertTrue(data["worker_ready"])
        self.assertEqual(data["targets"][0]["health"], "normal")
        self.assertEqual(len(self.client.get("/api/monitoring/lab:test/runs").json()["runs"]), 1)

    def test_active_lease_and_staleness(self):
        with self.sessions() as db:
            db.add(MonitorTarget(node_id="lab:test", requested=True, lease_until=time.time()+100,
                latest={"health":"normal","collected_at":time.time()-1000}))
            db.commit()
        self.assertFalse(MonitorWorker(self.sessions).tick())
        row = self.client.get("/api/monitoring").json()["targets"][0]
        self.assertEqual(row["health"], "unknown")

    def test_deleted_node_never_contacts_ssh(self):
        with self.sessions() as db:
            db.add(MonitorTarget(node_id="lab:deleted", enabled=True))
            db.commit()
        with patch("app.services.monitoring.NodeSSHService.resolve") as resolve:
            self.assertTrue(MonitorWorker(self.sessions).tick())
            resolve.assert_not_called()
        with self.sessions() as db:
            self.assertFalse(db.get(MonitorTarget,"lab:deleted").enabled)

    def test_cookie_mutations_require_csrf(self):
        from app.api.csrf import CSRFMiddleware
        self.app.add_middleware(CSRFMiddleware)
        self.client.cookies.set("kiki_user_token", "fixture-session")
        self.client.cookies.set("kiki_csrf_token", "fixture-csrf")
        with patch("app.api.csrf.get_settings", return_value=SimpleNamespace(
            platform_require_auth=True, csrf_cookie_secure=False)):
            self.assertEqual(self.client.post("/api/monitoring/lab:test/run").status_code, 403)
            self.assertEqual(self.client.post("/api/monitoring/lab:test/run",
                headers={"X-CSRF-Token":"fixture-csrf"}).status_code, 200)
