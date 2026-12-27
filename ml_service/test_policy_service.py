"""Unit-тесты контракта CapacityPolicy без сети и без grpc-сервера."""

from __future__ import annotations

import os
import tempfile
import unittest

import agent_pb2 as pb

from policy_service import ACTION_RATIOS, make_servicer


def request(slack: float, cpu: float, errors: float = 0.0) -> pb.PolicyRequest:
    return pb.PolicyRequest(
        target_p95_latency_ms=100,
        upscaled_p95_latency_ms=100 * (1 - slack),
        metrics=pb.TestMetrics(cpu_util_percent=cpu * 100, errors_pct=errors),
        state=pb.PolicyState(
            slack=slack, headroom=0.1645, growth_idx=1.0, cpu_util=cpu
        ),
    )


class PolicyServiceTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.NamedTemporaryFile(delete=False, suffix=".jsonl")
        self.tmp.close()
        self.svc = make_servicer(
            "cql", weights="/nonexistent.npz", observe_out=self.tmp.name
        )

    def tearDown(self) -> None:
        os.unlink(self.tmp.name)

    def test_cold_start_is_ready_without_dataset(self) -> None:
        info = self.svc.Info(pb.PolicyInfoRequest(), None)
        self.assertTrue(info.ready)
        self.assertEqual(info.state_schema, "v1")
        self.assertEqual(info.samples, 0)
        self.assertEqual(tuple(info.action_ratios), ACTION_RATIOS)
        self.assertEqual(info.metadata["source"], "cold-start")

    def test_ratio_is_conservative_when_sla_is_tight(self) -> None:
        decision = self.svc.Decide(request(slack=0.0, cpu=0.95), None)
        self.assertEqual(decision.ratio, 1.0)
        self.assertTrue(decision.valid)

    def test_ratio_compresses_when_there_is_slack(self) -> None:
        decision = self.svc.Decide(request(slack=0.4, cpu=0.4), None)
        self.assertEqual(decision.ratio, min(ACTION_RATIOS))

    def test_observe_persists_transition(self) -> None:
        state = pb.PolicyState(slack=0.4, headroom=0.2, growth_idx=1, cpu_util=0.4)
        obs = pb.Observation(
            state=state,
            action=3,
            reward=5.0,
            next_state=state,
            done=True,
            month=1,
            policy_name="cql",
            profile="unit",
        )
        self.assertEqual(self.svc.Observe(obs, None).samples, 1)
        self.assertEqual(self.svc.Info(pb.PolicyInfoRequest(), None).samples, 1)
        with open(self.tmp.name, encoding="utf-8") as fh:
            self.assertIn('"profile": "unit"', fh.read())

    def test_invalid_action_is_rejected(self) -> None:
        class Context:
            def abort(self, code, details):
                raise ValueError(details)

        obs = pb.Observation(action=99)
        with self.assertRaises(ValueError):
            self.svc.Observe(obs, Context())


if __name__ == "__main__":
    unittest.main()
