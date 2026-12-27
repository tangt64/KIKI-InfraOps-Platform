import argparse
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from scripts.start_local_pod import plan


class LocalPodTests(unittest.TestCase):
    def test_plan_is_private_persistent_and_non_destructive(self):
        with tempfile.TemporaryDirectory() as directory:
            model = Path(directory) / 'test.gguf'
            model.touch()
            args = argparse.Namespace(model=str(model), name='kiki-test', port=8011,
                llama_image=None, app_image='localhost/kiki:test', gpu=False, skip_build=False)
            # Mount argument validation targets Linux paths; substitute only resolution on Windows.
            with patch.dict(os.environ, KIKI_SECRET_KEY='x'*40, KIKI_ADMIN_USER='local-admin'), \
                 patch('scripts.start_local_pod.Path.resolve', return_value=Path('/model.gguf')), \
                 patch('scripts.start_local_pod.Path.is_file', return_value=True):
                commands = plan(args)
                flat = str(commands)
                self.assertIn('127.0.0.1:8011:8000', flat)
                self.assertIn('http://127.0.0.1:8080/v1', flat)
                self.assertIn('kiki-test-data:/app/data', flat)
                self.assertNotIn('x'*40, flat)
                self.assertFalse(any('rm' in cmd for cmd in commands))
                self.assertNotIn('nvidia.com/gpu=all', flat)
                args.gpu = True
                self.assertIn('nvidia.com/gpu=all', str(plan(args)))
                args.name = '../unsafe'
                with self.assertRaises(ValueError):
                    plan(args)

    def test_missing_model_fails_before_execution(self):
        args = argparse.Namespace(model='/no-such-kiki-model.gguf', name='kiki-test', port=8011)
        with self.assertRaises(ValueError):
            plan(args)
