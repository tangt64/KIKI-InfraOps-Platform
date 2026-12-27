import unittest
from types import SimpleNamespace
from unittest.mock import patch

from fastapi import HTTPException
from starlette.requests import Request
from app.api.auth import require_platform_user


class PromptAccessTests(unittest.TestCase):
    def call(self, path, method='POST', identity=None):
        request = Request({'type': 'http', 'method': method, 'path': path, 'headers': []})
        config = SimpleNamespace(platform_require_auth=True, platform_internal_api_key='')
        with patch('app.api.auth.get_settings', return_value=config), patch(
            'app.api.auth.platform_identity_for_token', return_value=identity
        ):
            return require_platform_user(request, None, None, 'test-token')

    def test_viewer_can_only_use_text_inference(self):
        viewer = {'username': 'qa', 'role': 'viewer'}
        for path in ['/api/prompt/run', '/api/prompt/run/stream', '/prompt']:
            self.assertEqual(self.call(path, identity=viewer)['role'], 'viewer')
        for path in ['/api/autonomy/incidents/analyze', '/api/settings/llm', '/jobs/x/run', '/api/prompt/run/extra']:
            with self.assertRaises(HTTPException) as caught:
                self.call(path, identity=viewer)
            self.assertEqual(caught.exception.status_code, 403)

    def test_anonymous_inference_still_denied(self):
        with self.assertRaises(HTTPException) as caught:
            self.call('/api/prompt/run/stream')
        self.assertEqual(caught.exception.status_code, 401)
