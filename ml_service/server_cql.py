"""
gRPC-сервер Блока 7 с НАСТОЯЩИМ CQL-агентом (cql_policy → cql.py).

Отличие от server.py: вместо эвристической обёртки (ratio=1.00) используется
обученная консервативная Q-функция, которая сама выбирает долю доверительного
запаса (ratio), сжимая перевыделение, но не опускаясь ниже аналитической базы
(Safety Floor).

Запуск:
    python ml_service/server_cql.py --port 50053
"""

from __future__ import annotations

import argparse
from concurrent import futures

import grpc

import agent_pb2 as capacity_pb2
import agent_pb2_grpc as capacity_pb2_grpc

from cql_policy import CQLPolicy, HEADROOM_FRACTION


class CapacityAgentServicer(capacity_pb2_grpc.CapacityAgentServicer):
    def __init__(self) -> None:
        # Настоящий CQL: веса из train_cql.py (реальный датасет) либо синтетика.
        print("CQL: загрузка/обучение политики...", flush=True)
        self.policy = CQLPolicy()
        print(f"CQL: политика [{self.policy.source}]", flush=True)

    def _headroom_factor(self, ratio: float) -> float:
        """final = base·(1 + ratio·hf), всегда >= base (hf>0)."""
        return 1.0 + ratio * HEADROOM_FRACTION

    def Adjust(self, request, context):
        base = request.base
        m = request.metrics

        # Масштаб-свободное состояние: base95 — upscaled P95 (как в train_cql);
        # если 0 — берём P95 микро-теста. cpu — реальная телеметрия микро-теста.
        base95 = request.upscaled_p95_latency_ms or m.p95_latency_ms or 80.0
        target = request.target_p95_latency_ms or 100.0
        slack = max(0.0, (target - base95) / max(target, 1e-9))

        ratio = self.policy.choose_ratio(slack, base95, m.cpu_util_percent)

        scale = self._headroom_factor(ratio)

        final = capacity_pb2.ResourceVector(
            vcpu=max(1, int(base.vcpu * scale)),
            ram_mb=max(int(base.ram_mb * scale), base.ram_mb),
            disk_gb=base.disk_gb,
            disk_iops=max(int(base.disk_iops * scale), 100),
            disk_throughput_mbps=base.disk_throughput_mbps,
            wal_rate_mbs=base.wal_rate_mbs,
        )

        # Safety Override (Блок 7): итог не ниже аналитической нижней границы.
        safety_rules = []
        for name, cur, floor in (
            ("vcpu", final.vcpu, base.vcpu),
            ("ram", final.ram_mb, base.ram_mb),
            ("disk_iops", final.disk_iops, base.disk_iops),
            ("disk_gb", final.disk_gb, base.disk_gb),
        ):
            if cur < floor:
                setattr(final, name, floor)
                safety_rules.append(f"{name}-floor-{floor}")

        reward = self.reward(base, final, m, target)
        return capacity_pb2.AdjustResponse(
            final=final,
            reward=reward,
            applied_safety_overrides=safety_rules,
            policy_note=f"real-cql ratio={ratio:.2f} keep_headroom={ratio*HEADROOM_FRACTION:.3f}",
            valid=True,
        )

    @staticmethod
    def reward(base, final, m, target_p95):
        r = 0.0
        if m.errors_pct > 2.0 or (target_p95 > 0 and m.p95_latency_ms > target_p95):
            r -= 30.0
        r += 10.0 * max(0.0, target_p95 - m.p95_latency_ms) / max(target_p95, 1e-9)
        excess = max(1.0, final.vcpu / max(base.vcpu, 1), final.ram_mb / max(base.ram_mb, 1))
        r -= 5.0 * excess
        return round(r, 4)


def serve(port: int) -> None:
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=10))
    capacity_pb2_grpc.add_CapacityAgentServicer_to_server(CapacityAgentServicer(), server)
    server.add_insecure_port(f"127.0.0.1:{port}")
    print(f"real-CQL capacity-agent listening on :{port}")
    server.start()
    server.wait_for_termination()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="Real CQL capacity agent gRPC server")
    parser.add_argument("--port", type=int, default=50053)
    args = parser.parse_args()
    serve(args.port)
