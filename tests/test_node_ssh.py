import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

from fastapi import FastAPI
from fastapi.testclient import TestClient
from app.api.auth import require_platform_user
from app.api import routes_node_ssh as api
from app.core.db import get_db
from app.services.node_ssh import NodeSSHError, NodeSSHService, SSHTarget


class SSHServiceTests(unittest.TestCase):
    def setUp(self):
        self.service = NodeSSHService()
        self.target = SSHTarget('example.test', 42093, 'lab-user', None)

    def test_single_target_secret_only_on_stdin(self):
        secret = 'test-secret-not-for-storage'
        with patch('app.services.node_ssh.subprocess.run', return_value=SimpleNamespace(returncode=0, stdout='JOURNAL_READ_OK', stderr='')) as run:
            self.service.execute(self.target, secret)
        args = run.call_args.args[0]
        self.assertNotIn(secret, repr(args))
        self.assertEqual(run.call_args.kwargs['input'], secret + '\n')
        self.assertIn('StrictHostKeyChecking=yes', args)
        self.assertEqual(args[-2], 'example.test')
        self.assertIn('journalctl --system', args[-1])
        self.assertNotIn('sudo', args[-1])

    def test_error_does_not_echo_credentials(self):
        with patch('app.services.node_ssh.subprocess.run', return_value=SimpleNamespace(returncode=5, stdout='', stderr='password=secret')):
            with self.assertRaises(NodeSSHError) as caught:
                self.service.execute(self.target, 'secret')
        self.assertNotIn('secret', str(caught.exception))

    def test_unknown_host_blocks(self):
        with patch('app.services.node_ssh.subprocess.run', return_value=SimpleNamespace(returncode=255, stdout='', stderr='Host key verification failed')):
            with self.assertRaisesRegex(NodeSSHError, '호스트 키'):
                self.service.execute(self.target, 'test')

    def test_redacted_collection(self):
        with patch('app.services.node_ssh.subprocess.run', return_value=SimpleNamespace(returncode=0, stdout='ERROR password=abc test-secret', stderr='')):
            result = self.service.execute(self.target, 'test-secret', collect=True)
        self.assertNotIn('abc', result)
        self.assertNotIn('test-secret', result)

    def test_empty_collection_is_not_success(self):
        with patch('app.services.node_ssh.subprocess.run', return_value=SimpleNamespace(returncode=0, stdout='', stderr='')):
            with self.assertRaises(NodeSSHError):
                self.service.execute(self.target, 'x', collect=True)

    def test_invalid_limits_or_password_never_connect(self):
        with patch('app.services.node_ssh.subprocess.run') as run:
            for kwargs in ({'hours': 0}, {'lines': 2001}):
                with self.assertRaises(NodeSSHError):
                    self.service.execute(self.target, 'x', **kwargs)
            with self.assertRaises(NodeSSHError):
                self.service.execute(self.target, 'x\ny')
            run.assert_not_called()

    def test_inventory_resolves_exact_host_and_rejects_missing(self):
        self.service.settings = SimpleNamespace(inventory_list=['lab'])
        target = self.service.resolve('lab', 'logtest-worker-42093')
        self.assertEqual(target.port, 42093)
        self.assertEqual(target.known_hosts.name, 'logtest_known_hosts')
        with self.assertRaises(NodeSSHError):
            self.service.resolve('lab', 'all')
        with self.assertRaises(NodeSSHError):
            self.service.resolve('../lab', 'logtest-worker-42093')


class SSHAPITests(unittest.TestCase):
    def setUp(self):
        self.app = FastAPI()
        self.app.include_router(api.router)
        self.db = MagicMock()
        self.app.dependency_overrides[get_db] = lambda: self.db
        self.client = TestClient(self.app, base_url='http://localhost')
        self.path = '/api/nodes/lab:worker/ssh/'

    def test_viewer_and_anonymous_never_connect(self):
        config = SimpleNamespace(platform_require_auth=True, platform_internal_api_key='')
        with patch('app.api.auth.get_settings', return_value=config), patch.object(api.ssh, 'execute') as execute:
            for identity, code in [(None, 401), ({'username': 'viewer', 'role': 'viewer'}, 403)]:
                with patch('app.api.auth.platform_identity_for_token', return_value=identity):
                    for action in ['test', 'collect']:
                        self.assertEqual(self.client.post(self.path + action, json={'password': 'secret'}).status_code, code)
            execute.assert_not_called()

    def test_collect_creates_job_without_secret(self):
        self.app.dependency_overrides[require_platform_user] = lambda: {'username': 'operator', 'role': 'operator'}
        node = SimpleNamespace(inventory='lab', hostname='worker')
        job = SimpleNamespace(job_id='job-unit-test')
        with patch.object(api.nodes, 'get_node', return_value=node), patch.object(api.ssh, 'resolve', return_value=SSHTarget('example.test', 22, 'user', None)), patch.object(api.ssh, 'execute', return_value='ERROR sample journal') as execute, patch.object(api.jobs, 'create_job', return_value=job), patch.object(api.jobs.artifacts, 'write_text') as write, patch.object(api.jobs.artifacts, 'write_json') as manifest, patch.object(api.audit, 'record') as audit:
            response = self.client.post(self.path + 'collect', json={'password': 'never-persist-this'})
            self.assertEqual(response.status_code, 200)
            self.assertEqual(response.json()['analysis_url'], '/rag?job_id=job-unit-test')
            self.assertEqual(response.headers['cache-control'], 'no-store')
            self.assertEqual(execute.call_args.args[1], 'never-persist-this')
            self.assertNotIn('never-persist-this', repr(write.call_args) + repr(manifest.call_args) + repr(audit.call_args) + response.text)
            self.assertEqual(job.status, 'SUCCESS')

    def test_failure_does_not_create_success_job(self):
        self.app.dependency_overrides[require_platform_user] = lambda: {'username': 'op', 'role': 'operator'}
        with patch.object(api.nodes, 'get_node', return_value=SimpleNamespace(inventory='lab', hostname='worker')), patch.object(api.ssh, 'resolve', side_effect=NodeSSHError('호스트 키 확인 필요')), patch.object(api.jobs, 'create_job') as create, patch.object(api.audit, 'record'):
            self.assertEqual(self.client.post(self.path + 'collect', json={'password': 'secret'}).status_code, 400)
            create.assert_not_called()

    def test_password_requires_https_off_localhost(self):
        self.app.dependency_overrides[require_platform_user] = lambda: {'username': 'op', 'role': 'operator'}
        with patch.object(api.nodes, 'get_node', return_value=SimpleNamespace()), patch.object(api.ssh, 'execute') as execute:
            response = self.client.post('http://example.test' + self.path + 'test', json={'password': 'secret'})
            self.assertEqual(response.status_code, 400)
            execute.assert_not_called()

    def test_cookie_request_requires_csrf(self):
        from app.api.csrf import CSRFMiddleware
        self.app.add_middleware(CSRFMiddleware)
        self.app.dependency_overrides[require_platform_user] = lambda: {'username': 'op', 'role': 'operator'}
        self.client.cookies.set('kiki_user_token', 'unit-test-session')
        with patch.object(api.ssh, 'execute') as execute:
            response = self.client.post(self.path + 'collect', json={'password': 'secret'})
            self.assertEqual(response.status_code, 403)
            self.assertIn('CSRF', response.text)
            execute.assert_not_called()


class InventoryPreservationTests(unittest.TestCase):
    def test_structured_edit_keeps_ssh_settings(self):
        import yaml
        from app.api import routes_settings
        path = MagicMock()
        path.exists.return_value = True
        path.read_text.return_value = yaml.safe_dump({'all': {'children': {'logtest': {'hosts': {
            'worker': {'ansible_host': 'old.test', 'kiki_known_hosts_file': 'verified_keys',
                       'ansible_become': False, 'ansible_password': '{{ vault_password }}'}
        }}}}})
        with patch.object(routes_settings, '_inventory_path', return_value=path):
            routes_settings.save_inventory_host('lab', routes_settings.InventoryHostRequest(
                hostname='worker', group='logtest', ansible_host='new.test', ansible_user='lab'))
        saved = yaml.safe_load(path.write_text.call_args.args[0])['all']['children']['logtest']['hosts']['worker']
        self.assertEqual(saved['ansible_host'], 'new.test')
        self.assertEqual(saved['kiki_known_hosts_file'], 'verified_keys')
        self.assertFalse(saved['ansible_become'])
        self.assertEqual(saved['ansible_password'], '{{ vault_password }}')
