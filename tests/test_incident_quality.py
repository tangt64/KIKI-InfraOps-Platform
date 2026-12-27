import unittest
from unittest.mock import AsyncMock, MagicMock, patch

from app.services.autonomous_ops import AutonomousOpsService, EvidenceEvent
from app.services.evidence_quality import assess_quality, adviser_text_valid


class EvidenceQualityTests(unittest.TestCase):
    def test_single_boot_timestamp_is_insufficient(self):
        events = [EvidenceEvent(str(i), 'journald', '2026-09-09T00:28:24+0000 localhost kernel: boot') for i in range(300)]
        quality = assess_quality(events, {'hours':24, 'line_limit':300})
        self.assertEqual(quality['status'], 'insufficient')
        self.assertTrue(quality['boot_only'])
        self.assertEqual(quality['start'], quality['end'])
        self.assertTrue(any('한도' in n for n in quality['notes']))

    def test_missing_time_is_not_sufficient(self):
        self.assertEqual(assess_quality([EvidenceEvent('1','job-log','failed')])['status'], 'insufficient')
        self.assertEqual(assess_quality([])['status'], 'insufficient')

    def test_repeated_and_empty_adviser_responses_rejected(self):
        self.assertFalse(adviser_text_valid(''))
        self.assertFalse(adviser_text_valid(('같은 결론을 아무 근거 없이 반복하여 작성하고 있습니다. '*5)+'\n'))
        self.assertTrue(adviser_text_valid('확인된 사실: 서비스 실패 로그가 있습니다. 원인 가설은 실행 파일 누락이며 현재 상태와 경로를 추가로 확인해야 합니다.'))

    def test_general_server_signals(self):
        service = AutonomousOpsService.__new__(AutonomousOpsService)
        evidence = service._evidence_agent([EvidenceEvent('1', 'journald', 'Failed at step EXEC spawning /sbin/ifup: No such file or directory', severity='error')])
        self.assertEqual(evidence['signals']['missing_executable'], 1)
        self.assertEqual(evidence['signals']['service_failure'], 1)


class IncidentFlowTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.service = AutonomousOpsService.__new__(AutonomousOpsService)
        self.service._collection_metadata = MagicMock(return_value={})
        self.service._save_incident = MagicMock()
        self.service._execute = MagicMock()

    async def test_insufficient_general_logs_skip_llm_and_never_execute(self):
        self.service._job_log_events = MagicMock(return_value=[EvidenceEvent('1','journald','boot warning')])
        self.service._llm_adviser = AsyncMock()
        result = await self.service.analyze(job_id='job-x',source='job',namespace='injected',pod='pod',autonomous=True)
        self.assertEqual(result['verdict'], '판단 보류')
        self.assertEqual(result['target'], {'namespace':'','pod':''})
        self.assertFalse(result['execution']['attempted'])
        self.service._llm_adviser.assert_not_called()
        self.service._execute.assert_not_called()

    async def test_critic_receives_diagnosis(self):
        self.service._job_log_events = MagicMock(return_value=[
            EvidenceEvent('1','journald','2026-09-09T00:28:24+0000 host service failed',severity='error'),
            EvidenceEvent('2','journald','2026-09-09T01:28:24+0000 host service started')])
        self.service._llm_adviser = AsyncMock(return_value={'mode':'llm','content':'원인 가설 테스트'})
        result = await self.service.analyze(job_id='job-x',source='job')
        critic = self.service._llm_adviser.call_args_list[1]
        self.assertEqual(critic.args[0], 'critic')
        self.assertEqual(critic.args[1]['diagnosis'], result['agents']['diagnosis'])
        self.assertFalse(result['execution']['attempted'])
