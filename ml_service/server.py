"""
gRPC-сервер Python-микросервиса CQL (Блок 7: ML/RL Adapter & Policy Update).

Принимает от Go-оркестратора базовый вектор ресурсов и метрики микро-теста,
вычисляет финальный ресурсный вектор (Блок 8), сжимая избыточность с помощью
консервативного RL-агента и применяя Safety Overrides (запрет недорезервирования).

Запуск:
    python -m grpc_tools.protoc -I api/proto --python_out=ml_service \
        --grpc_python_out=ml_service api/proto/agent.proto
    python ml_service/server.py --port 50051
"""

from __future__ import annotations

import argparse
from concurrent import futures

import grpc

# Сгенерированные стабы (см. инструкцию генерации выше).
import agent_pb2 as capacity_pb2
import agent_pb2_grpc as capacity_pb2_grpc

from agent import CQLAgent, State


class CapacityAgentServicer(capacity_pb2_grpc.CapacityAgentServicer):
    def __init__(self) -> None:
        self.agent = CQLAgent(use_learning=False)

    def Adjust(self, request, context):
        base = request.base
        m = request.metrics

        state = State(
            base_vcpu=base.vcpu,
            base_ram_mb=base.ram_mb,
            base_disk_iops=base.disk_iops,
            base_disk_gb=base.disk_gb,
            p95_latency_ms=m.p95_latency_ms,
            target_p95_latency_ms=request.target_p95_latency_ms,
            cpu_util_percent=m.cpu_util_percent,
            ram_usage_percent=m.ram_usage_percent,
            cache_hit_ratio=m.cache_hit_ratio,
            qps=m.qps,
            errors_pct=m.errors_pct,
        )

        ratio = self.agent.act(state)

        # Формируем финальный вектор как сжатие базы.
        final = capacity_pb2.ResourceVector(
            vcpu=max(1, int(base.vcpu * ratio)),
            ram_mb=max(int(base.ram_mb * ratio), base.ram_mb // 4),
            disk_gb=base.disk_gb,
            disk_iops=max(int(base.disk_iops * ratio), 100),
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

        reward = self.reward(base, final, m, request.target_p95_latency_ms)

        return capacity_pb2.AdjustResponse(
            final=final,
            reward=reward,
            applied_safety_overrides=safety_rules,
            policy_note=f"cql-agent ratio={ratio:.2f}",
            valid=True,
        )

    @staticmethod
    def reward(base, final, m, target_p95):
        """Функция награды: SLA-запас минус избыточность."""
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
    print(f"CQL capacity-agent listening on :{port}")
    server.start()
    server.wait_for_termination()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description="CQL capacity agent gRPC server")
    parser.add_argument("--port", type=int, default=50051)
    args = parser.parse_args()
    serve(args.port)
