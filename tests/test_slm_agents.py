import asyncio
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock, patch
from jinja2 import Environment, FileSystemLoader
from app.services.slm_agents import AgentLLMClient, AgentRunStore, AgentWorkflow, ROLES


class AgentTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix='kiki-agent-test-')
        self.addCleanup(self.tmp.cleanup)
        self.config = patch('app.services.slm_agents.get_settings', return_value=SimpleNamespace(data_dir=Path(self.tmp.name)))
        self.config.start()
        self.addCleanup(self.config.stop)

    async def test_role_prompt_is_idempotent(self):
        for role in ROLES:
            client = AgentLLMClient(role)
            messages = client._messages([{'role':'user','content':'hello'}])
            self.assertEqual(client._messages(messages), messages)
            self.assertIn(role, messages[0]['content'])

    async def test_valid_planner_executes_once(self):
        answers = [SimpleNamespace(content=json.dumps({'tool':'lab_status'})), SimpleNamespace(content='확인 완료')]
        workflow = AgentWorkflow()
        with patch.object(AgentLLMClient, 'chat', new=AsyncMock(side_effect=answers)), patch.object(workflow, '_tool', return_value={'status':'ok'}) as tool:
            run = await workflow.run('alice', 'check lab')
        self.assertEqual(run['status'], 'completed')
        tool.assert_called_once_with('lab_status', '', 'check lab')
        self.assertEqual(len(workflow.store.list('alice')), 1)
        self.assertEqual(workflow.store.list('bob'), [])

    async def test_unknown_model_tool_never_executes(self):
        workflow = AgentWorkflow()
        with patch.object(AgentLLMClient, 'chat', new=AsyncMock(return_value=SimpleNamespace(content='{"tool":"shell"}'))), patch.object(workflow, '_tool') as tool:
            run = await workflow.run('alice', 'run shell')
        self.assertEqual(run['status'], 'failed')
        tool.assert_not_called()

    async def test_fenced_selection_is_validated(self):
        workflow = AgentWorkflow()
        answers = [SimpleNamespace(content='```json\n{"tool":"lab_status"}\n```'), SimpleNamespace(content='ok')]
        with patch.object(AgentLLMClient, 'chat', new=AsyncMock(side_effect=answers)), patch.object(workflow, '_tool', return_value={'status':'ok'}):
            run = await workflow.run('alice', 'check')
        self.assertEqual(run['status'], 'completed')

    async def test_invalid_json_never_executes(self):
        workflow = AgentWorkflow()
        with patch.object(AgentLLMClient, 'chat', new=AsyncMock(return_value=SimpleNamespace(content='invalid'))), patch.object(workflow, '_tool') as tool:
            run = await workflow.run('alice', 'check')
        self.assertEqual(run['status'], 'failed')
        tool.assert_not_called()

    async def test_tool_failure_never_gets_success_summary(self):
        workflow = AgentWorkflow()
        with patch.object(workflow, '_tool', side_effect=RuntimeError('SSH unavailable')), patch.object(AgentLLMClient, 'chat', new=AsyncMock()) as llm:
            run = await workflow.run('alice', 'check', tool='lab_status')
        self.assertEqual(run['status'], 'failed')
        llm.assert_not_called()

    async def test_summary_failure_retains_evidence(self):
        workflow = AgentWorkflow()
        with patch.object(workflow, '_tool', return_value={'status':'ok'}), patch.object(AgentLLMClient, 'chat', new=AsyncMock(side_effect=TimeoutError())):
            run = await workflow.run('alice', 'check', tool='lab_status')
        self.assertEqual(run['status'], 'failed')
        self.assertEqual(run['events'][1]['state'], 'completed')

    async def test_model_question_not_in_command(self):
        with patch('app.services.slm_agents.subprocess.run', return_value=SimpleNamespace(returncode=0,stdout='ok',stderr='')) as process:
            AgentWorkflow()._tool('lab_status', '', 'rm -rf /')
        self.assertNotIn('rm -rf /', str(process.call_args))
        self.assertFalse(process.call_args.kwargs.get('shell', False))

    async def test_agent_page_has_icons_and_no_fake_live_state(self):
        root = Path(__file__).resolve().parents[1]
        env = Environment(loader=FileSystemLoader(root/'app/templates'))
        html = env.get_template('agents.html').render(active_page='agents',roles=ROLES,tools={},available=[],can_run=False)
        self.assertIn('<svg', html)
        self.assertIn('실행 성공을 뜻하지 않습니다', html)
        self.assertRegex(html, r'<button\b[^>]*id="agent-submit"[^>]*\bdisabled\b')
        self.assertIn('aria-describedby="agent-permission-help"', html)
