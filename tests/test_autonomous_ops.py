import unittest

from app.services.autonomous_ops import AutonomousOpsService, EvidenceEvent


class AutonomousOpsServiceTests(unittest.TestCase):
    def setUp(self) -> None:
        self.service = AutonomousOpsService.__new__(AutonomousOpsService)

    def test_gate_allows_only_high_confidence_single_pod_runbook(self) -> None:
        events = [
            EvidenceEvent(str(index), "kubernetes-log", "CrashLoopBackOff back-off restarting failed container", severity="error")
            for index in range(6)
        ]
        evidence = self.service._evidence_agent(events)
        plan = self.service._remediation_agent(evidence, "default", "api-abc")

        gate = self.service._action_gate(evidence, plan, "default", "api-abc", True, [])

        self.assertEqual(plan["runbook"], "restart_single_failed_pod")
        self.assertGreaterEqual(evidence["confidence"], 0.9)
        self.assertTrue(gate["allowed"])

    def test_gate_blocks_when_autonomy_is_disabled(self) -> None:
        evidence = self.service._evidence_agent([])
        plan = self.service._remediation_agent(evidence, "", "")

        gate = self.service._action_gate(evidence, plan, "", "", False, [])

        self.assertFalse(gate["allowed"])
        self.assertIn("비활성화", gate["reason"])

    def test_severity_normalizes_journald_and_kubernetes_errors(self) -> None:
        self.assertEqual(self.service._severity("kernel: Out of memory error"), "error")
        self.assertEqual(self.service._severity("systemd warning: restart pending"), "warning")
        self.assertEqual(self.service._severity("service started"), "info")


if __name__ == "__main__":
    unittest.main()
