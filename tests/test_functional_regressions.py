import importlib.util
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

from fastapi import Depends, FastAPI
from fastapi.testclient import TestClient
from app.services.log_analyzer import LogAnalyzerService

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('qa_logops', ROOT / 'apps/kiki-infra-agent/Containers/kiki_logops.py')
logops = importlib.util.module_from_spec(spec)
spec.loader.exec_module(logops)


class FunctionalRegressionTests(unittest.TestCase):
    def test_http_shim_translates_redirect_option(self):
        shim_spec = importlib.util.spec_from_file_location('qa_requests', ROOT / 'apps/kiki-infra-agent/Containers/requests.py')
        shim = importlib.util.module_from_spec(shim_spec)
        shim_spec.loader.exec_module(shim)
        with patch.object(shim.httpx, 'request') as request:
            shim.request('GET', 'http://localhost/api/jobs', allow_redirects=False)
            self.assertFalse(request.call_args.kwargs['follow_redirects'])
            self.assertNotIn('allow_redirects', request.call_args.kwargs)

    def test_recap_counts_not_keyword_presence(self):
        for failed, unreachable, rescued, ignored in [(0,0,0,0),(1,0,0,0),(0,1,0,0),(0,0,1,0),(0,0,0,1)]:
            line = f'lab : ok=10 changed=0 unreachable={unreachable} failed={failed} skipped=3 rescued={rescued} ignored={ignored}'
            with self.subTest(line=line), patch.object(Path, 'read_text', return_value=line):
                result = LogAnalyzerService()._analyze_file(Path('sample.log'))
                self.assertEqual(result.error_count, int(bool(failed or unreachable)))
                self.assertEqual(result.warning_count, int(bool(rescued or ignored)))
                self.assertEqual(result.recap['lab']['failed'], failed)

    def test_real_error_still_counted(self):
        with patch.object(Path, 'read_text', return_value='service failed: permission denied'):
            self.assertEqual(LogAnalyzerService()._analyze_file(Path('sample.log')).error_count, 1)

    def test_logops_user_context_and_no_leak(self):
        app = FastAPI(dependencies=[Depends(logops.logops_user_context)])
        @app.get('/probe')
        def probe():
            logops._request('GET', '/api/jobs')
            return {'ok': True}
        with patch.dict(os.environ, {'KIKI_INTERNAL_API_KEY': 'service-test'}), patch.object(logops.requests, 'request') as request:
            request.return_value.status_code = 200
            request.return_value.text = '{}'
            with TestClient(app) as client:
                client.get('/probe', headers={'X-KIKI-USER-TOKEN': 'viewer-test'})
                self.assertEqual(request.call_args.kwargs['headers'], {'X-KIKI-USER-TOKEN': 'viewer-test'})
                self.assertFalse(request.call_args.kwargs['allow_redirects'])
                client.get('/probe')
                self.assertEqual(request.call_args.kwargs['headers'], {'X-KIKI-INTERNAL-KEY': 'service-test'})
            self.assertEqual(logops._request_user_token.get(), '')

    def test_logops_status_checks_authorization(self):
        with patch.object(logops, '_request', side_effect=[{'status':'ok'}, logops.LogOpsError('401')]):
            self.assertFalse(logops.logops_status()['api']['ok'])

    def test_generation_failure_is_not_executable(self):
        code = r'''
from fastapi import FastAPI
from fastapi.testclient import TestClient
from unittest.mock import patch, AsyncMock
from app.api import routes_jobs as routes
from app.api.auth import require_platform_user
from app.core.db import Base, engine
Base.metadata.create_all(engine)
app=FastAPI(); app.include_router(routes.router)
app.dependency_overrides[require_platform_user]=lambda: {'role':'operator','username':'test'}
with TestClient(app) as client, patch.object(routes.llm_client,'generate',new=AsyncMock(side_effect=RuntimeError('offline'))):
    r=client.post('/api/jobs',json={'title':'QA','inventory':'wsl-lab','group_name':'wsl_lab','prompt':'debug only'})
    assert r.status_code==502, r.text
    job_id=r.json()['detail']['job_id']
    job=client.get('/api/jobs/'+job_id).json()
    assert job['status']=='FAILED' and not job['generated_yaml'], job
    for action in ['dryrun','approve','run']:
        assert client.post('/api/jobs/'+job_id+'/'+action).status_code==400
    assert not routes.artifacts.resolve_playbook_entrypoint(job_id).exists()
'''
        with tempfile.TemporaryDirectory(prefix='kiki-regression-') as directory:
            env = dict(os.environ, DATA_DIR=directory, DATABASE_URL='sqlite:///' + (Path(directory)/'qa.db').as_posix(), ALLOWED_INVENTORIES='wsl-lab')
            result = subprocess.run([sys.executable, '-B', '-c', code], cwd=ROOT, env=env, capture_output=True, text=True, timeout=40)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
