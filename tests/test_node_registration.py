from datetime import UTC, datetime
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, select
from sqlalchemy.orm import Session
from sqlalchemy.pool import StaticPool
import yaml

from app.api import routes_observability as api
from app.core.db import Base, get_db
from app.models.activity import ActivityLog
from app.models.job import Job
from app.models.observability import Node, NodeSnapshot
from app.services.node_registration import remove_host, unregister_node
from app.services.observability_service import ObservabilityService


class NodeRemovalTests(unittest.TestCase):
    def setUp(self):
        self.previous = Path.cwd()
        self.temp = tempfile.TemporaryDirectory()
        os.chdir(self.temp.name)
        self.path = Path('inventories/lab/hosts.yml')
        self.path.parent.mkdir(parents=True)
        self.path.write_text(yaml.safe_dump({'all': {'vars': {'keep': 'yes'}, 'children': {
            'group1': {'hosts': {'remove-me': {'ansible_port': 22}, 'keep-me': {'ansible_port': 2222}}},
            'group2': {'hosts': {'remove-me': {'custom': True}}}
        }}}), encoding='utf-8')
        self.engine = create_engine('sqlite:///:memory:', connect_args={'check_same_thread': False}, poolclass=StaticPool)
        Base.metadata.create_all(self.engine)
        self.db = Session(self.engine, expire_on_commit=False)
        self.node = Node(node_id='lab:remove-me', inventory='lab', hostname='remove-me')
        self.db.add_all([self.node, NodeSnapshot(node_id='lab:remove-me', collection_id='history', collected_at=datetime.now(UTC)),
                         Job(job_id='job-history', title='Keep', prompt='Keep', inventory='lab', group_name='remove-me')])
        self.db.commit()

    def tearDown(self):
        try:
            self.db.close(); self.engine.dispose()
        finally:
            os.chdir(self.previous)
            self.temp.cleanup()

    def test_removes_registration_from_all_groups_preserves_history(self):
        self.assertEqual(unregister_node(self.db, self.node, 'admin-test'), 2)
        data = yaml.safe_load(self.path.read_text(encoding='utf-8'))
        self.assertNotIn('remove-me', str(data))
        self.assertEqual(data['all']['children']['group1']['hosts']['keep-me']['ansible_port'], 2222)
        self.assertEqual(data['all']['vars']['keep'], 'yes')
        self.assertIsNone(self.db.scalar(select(Node).where(Node.node_id == 'lab:remove-me')))
        self.assertIsNotNone(self.db.scalar(select(NodeSnapshot)))
        self.assertIsNotNone(self.db.scalar(select(Job)))
        self.assertEqual(self.db.scalar(select(ActivityLog)).action, 'node-registration-remove')
        service = ObservabilityService()
        service.sync_inventory(self.db, 'lab')
        self.assertIsNone(self.db.scalar(select(Node).where(Node.node_id == 'lab:remove-me')))

    def test_db_failure_restores_inventory_and_registration(self):
        original = self.path.read_text(encoding='utf-8')
        with patch.object(self.db, 'commit', side_effect=RuntimeError('unit failure')):
            with self.assertRaises(RuntimeError):
                unregister_node(self.db, self.node, 'admin-test')
        self.assertEqual(self.path.read_text(encoding='utf-8'), original)
        self.assertIsNotNone(self.db.scalar(select(Node).where(Node.node_id == 'lab:remove-me')))

    def test_malformed_inventory_is_not_overwritten(self):
        self.path.write_text('not-an-inventory', encoding='utf-8')
        with self.assertRaises(ValueError):
            unregister_node(self.db, self.node, 'admin-test')
        self.assertEqual(self.path.read_text(encoding='utf-8'), 'not-an-inventory')

    def test_confirmation_and_roles(self):
        from types import SimpleNamespace
        app = FastAPI(); app.include_router(api.router)
        app.dependency_overrides[get_db] = lambda: self.db
        client = TestClient(app)
        config = SimpleNamespace(platform_require_auth=True, platform_internal_api_key='')
        with patch('app.api.auth.get_settings', return_value=config), patch.object(api, 'unregister_node') as remove:
            for role, code in [('viewer', 403), ('operator', 403), ('admin', 400)]:
                with patch('app.api.auth.platform_identity_for_token', return_value={'username':'test', 'role':role}), patch.object(api.service, 'get_node', return_value=self.node):
                    response = client.request('DELETE', '/api/nodes/lab:remove-me', json={'confirm_hostname':'wrong'})
                    self.assertEqual(response.status_code, code)
            remove.assert_not_called()
            with patch('app.api.auth.platform_identity_for_token', return_value={'username':'test', 'role':'admin'}), patch.object(api.service, 'get_node', return_value=self.node):
                remove.return_value=2
                response=client.request('DELETE', '/api/nodes/lab:remove-me', json={'confirm_hostname':'remove-me'})
                self.assertEqual(response.status_code, 200)
                remove.assert_called_once()
