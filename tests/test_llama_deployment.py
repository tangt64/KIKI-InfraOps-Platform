import importlib.util
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('prepare_model', ROOT / 'scripts/prepare_llama_model.py')
prepare = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prepare)


class LlamaDeploymentTests(unittest.TestCase):
    def test_model_validation(self):
        prepare.validate('Qwen/model', 'a' * 40, 'model.gguf')
        for filename in ['../model.gguf', '/model.gguf', 'model.bin']:
            with self.assertRaises(ValueError):
                prepare.validate('Qwen/model', 'a' * 40, filename)
        with self.assertRaises(ValueError):
            prepare.validate('Qwen/model', 'main', 'model.gguf')

    def test_stack_wiring_and_isolation(self):
        config = yaml.safe_load((ROOT / 'compose.llama.yml').read_text())
        self.assertEqual(config['name'], 'kiki-ops')
        self.assertEqual(config['volumes']['kiki-data']['name'], '${KIKI_OPS_DATA_VOLUME:-kiki-local_kiki-data}')
        llama = config['services']['llama']
        app = config['services']['app']
        self.assertTrue(llama['volumes'][0]['read_only'])
        for service in [llama, app]:
            self.assertTrue(service['ports'][0].startswith('127.0.0.1:'))
        env = app['environment']
        self.assertEqual(env['LLM_BASE_URL'], 'http://llama:8080/v1')
        self.assertEqual(env['KIKI_UPSTREAM_LLM_BASE_URL'], 'http://llama:8080')
        self.assertEqual(env['LLM_MODEL'], 'kiki-ops')
        self.assertEqual(env['PLATFORM_REQUIRE_AUTH'], 'true')

    def test_no_private_build_context(self):
        rules = (ROOT / '.dockerignore').read_text().splitlines()
        for rule in ['.env', '.env.*', 'data', 'models', '.git']:
            self.assertIn(rule, rules)
