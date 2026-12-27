"""CapacityPolicy: Python выбирает ratio, Go применяет его и Safety Floor."""

from __future__ import annotations

import argparse
import json
import os
import threading
import time
from concurrent import futures
from dataclasses import dataclass, field
from typing import Dict, Iterable, List, Optional

import grpc

import agent_pb2 as pb
import agent_pb2_grpc as pb_grpc

# Единая схема признаков (совпадает с internal/rl.State и train_cql).
STATE_SCHEMA = "v1"
STATE_DIM = 4

# Действия — доля оставляемого запаса.
ACTION_RATIOS = (1.00, 0.85, 0.70, 0.55)
HEADROOM_FRACTION = 0.1645  # 1.645 * cv(0.10), как в config.ModelParams


def clamp01(value: float) -> float:
    return max(0.0, min(1.0, float(value)))


def state_to_features(state: pb.PolicyState) -> List[float]:
    return [
        clamp01(state.slack),
        clamp01(state.headroom),
        clamp01(state.growth_idx),
        clamp01(state.cpu_util),
    ]


def derive_state(request: pb.PolicyRequest, headroom: float) -> pb.PolicyState:
    """Аварийное построение состояния, если Go не передал PolicyState."""
    metrics = request.metrics
    target = request.target_p95_latency_ms or 100.0
    base95 = request.upscaled_p95_latency_ms or metrics.p95_latency_ms or target * 0.8
    return pb.PolicyState(
        slack=clamp01((target - base95) / max(target, 1e-9)),
        headroom=clamp01(headroom),
        growth_idx=1.0,
        cpu_util=clamp01(metrics.cpu_util_percent / 100.0),
    )


@dataclass
class Transition:
    state: List[float]
    action: int
    reward: float
    next_state: List[float]
    done: bool
    month: int
    policy: str
    profile: str
    created_at: float = field(default_factory=time.time)

    def to_json(self) -> str:
        return json.dumps(
            {
                "state": self.state,
                "action": self.action,
                "reward": self.reward,
                "next_state": self.next_state,
                "done": self.done,
                "month": self.month,
                "policy": self.policy,
                "profile": self.profile,
                "created_at": self.created_at,
            },
            ensure_ascii=False,
        )


class OnlineBuffer:
    """Потокобезопасный буфер переходов с опциональной записью в JSONL."""

    def __init__(self, path: Optional[str] = None) -> None:
        self._lock = threading.Lock()
        self._items: List[Transition] = []
        self._path = path
        if path:
            directory = os.path.dirname(path)
            if directory:
                os.makedirs(directory, exist_ok=True)

    def add(self, transition: Transition) -> int:
        with self._lock:
            self._items.append(transition)
            if self._path:
                try:
                    with open(self._path, "a", encoding="utf-8") as fh:
                        fh.write(transition.to_json() + "\n")
                except OSError as exc:  # сервис не должен падать из-за диска
                    print(f"online buffer: cannot write {self._path}: {exc}", flush=True)
            return len(self._items)

    def __len__(self) -> int:
        with self._lock:
            return len(self._items)


class PolicyModel:
    name = "base"
    version = "0.0.0"
    description = "base policy"
    algorithm = "base"
    source = "built-in"
    trained = False

    def decide(self, state: List[float], request: pb.PolicyRequest) -> float:
        raise NotImplementedError


class HeuristicModel(PolicyModel):
    """Консервативный baseline: не сжимает запас при риске SLA."""

    name = "heuristic"
    version = "1.0.0"
    description = "rule-based baseline; works with zero training data"
    algorithm = "heuristic"

    def decide(self, state: List[float], request: pb.PolicyRequest) -> float:
        slack, _headroom, _growth, cpu = state
        metrics = request.metrics
        target = request.target_p95_latency_ms or 100.0
        if metrics.errors_pct > 2.0 or cpu > 0.90:
            return 1.00
        if request.upscaled_p95_latency_ms > target:
            return 1.00
        if slack > 0.35 and cpu < 0.75:
            return 0.55
        if slack > 0.20:
            return 0.70
        if slack > 0.08:
            return 0.85
        return 1.00


class CQLModel(PolicyModel):
    """CQL поверх тех же действий. Без весов — cold-start через эвристику."""

    name = "cql"
    algorithm = "conservative-q-learning"

    def __init__(self, weights_path: str) -> None:
        self._fallback = HeuristicModel()
        self._policy = None
        self.source = "cold-start"
        self.version = "0.1.0-cold-start"
        self.trained = False
        if os.path.exists(weights_path):
            try:
                from cql_policy import CQLPolicy

                self._policy = CQLPolicy(weights_path=weights_path)
                self.source = f"weights:{weights_path}"
                self.version = "1.1.0"
                self.trained = True
            except Exception as exc:  # веса битые — сервис остаётся живым
                print(f"CQL: cannot load {weights_path}: {exc}; cold-start", flush=True)
        else:
            print(f"CQL: {weights_path} not found; cold-start heuristic", flush=True)
        if self.trained:
            self.description = "CQL trained on offline/online transitions"
        else:
            self.description = "CQL cold-start: heuristic until training data appears"

    def decide(self, state: List[float], request: pb.PolicyRequest) -> float:
        safe = self._fallback.decide(state, request)
        if self._policy is None:
            return safe
        slack, _headroom, _growth, cpu = state
        base95 = request.upscaled_p95_latency_ms or request.metrics.p95_latency_ms
        learned = float(self._policy.choose_ratio(slack, base95, cpu * 100.0))
        # Эвристика — нижняя граница запаса для CQL.
        return max(learned, safe)


class PolicyRegistry:
    def __init__(self, default: str, weights_path: str) -> None:
        models: Dict[str, PolicyModel] = {
            "heuristic": HeuristicModel(),
            "cql": CQLModel(weights_path),
        }
        self._models = models
        self.default = default if default in models else "heuristic"

    def get(self, name: str) -> PolicyModel:
        return self._models.get(name) or self._models[self.default]

    def default_model(self) -> PolicyModel:
        return self._models[self.default]


class CapacityPolicyServicer(pb_grpc.CapacityPolicyServicer):
    def __init__(self, registry: PolicyRegistry, buffer: OnlineBuffer) -> None:
        self.registry = registry
        self.buffer = buffer

    def Info(self, request: pb.PolicyInfoRequest, context) -> pb.PolicyInfo:
        model = self.registry.get(request.policy_name) if request.policy_name else self.registry.default_model()
        samples = len(self.buffer)
        metadata = {
            "algorithm": model.algorithm,
            "source": model.source,
            "trained": "true" if model.trained else "false",
            "online_samples": str(samples),
            "state_dim": str(STATE_DIM),
            "action_space": ",".join(f"{r:.2f}" for r in ACTION_RATIOS),
            "reward": "10 - 0.5*excess_pct - sla_penalty",
            "cold_start": "heuristic" if not model.trained else "disabled",
        }
        return pb.PolicyInfo(
            name=model.name,
            version=model.version,
            state_schema=STATE_SCHEMA,
            action_ratios=list(ACTION_RATIOS),
            headroom_fraction=HEADROOM_FRACTION,
            ready=True,
            samples=samples,
            description=model.description,
            metadata=metadata,
        )

    def Decide(self, request: pb.PolicyRequest, context) -> pb.PolicyResponse:
        model = self.registry.get(request.policy_name) if request.policy_name else self.registry.default_model()
        if request.HasField("state"):
            state_msg = request.state
            diagnostics: List[str] = []
        else:
            state_msg = derive_state(request, HEADROOM_FRACTION)
            diagnostics = ["state was not provided; derived from metrics"]
        features = state_to_features(state_msg)

        ratio = clamp01(model.decide(features, request))
        target = request.target_p95_latency_ms or 100.0
        base95 = request.upscaled_p95_latency_ms or request.metrics.p95_latency_ms
        reward = self._reward(ratio, request.metrics, target, base95)

        if not model.trained:
            diagnostics.append(
                f"cold-start: {model.name} uses heuristic; samples={len(self.buffer)}"
            )
        diagnostics.append(f"state_schema={STATE_SCHEMA} action_ratios={list(ACTION_RATIOS)}")
        return pb.PolicyResponse(
            ratio=ratio,
            reward=reward,
            policy_name=model.name,
            model_version=model.version,
            diagnostics=diagnostics,
            valid=True,
        )

    def Observe(self, request: pb.Observation, context) -> pb.ObserveResponse:
        if request.action < 0 or request.action >= len(ACTION_RATIOS):
            context.abort(
                grpc.StatusCode.INVALID_ARGUMENT,
                f"action must be in [0,{len(ACTION_RATIOS) - 1}], got {request.action}",
            )
        transition = Transition(
            state=state_to_features(request.state),
            action=int(request.action),
            reward=float(request.reward),
            next_state=state_to_features(request.next_state),
            done=bool(request.done),
            month=int(request.month),
            policy=request.policy_name,
            profile=request.profile,
        )
        samples = self.buffer.add(transition)
        return pb.ObserveResponse(samples=samples)

    @staticmethod
    def _reward(ratio: float, metrics: pb.TestMetrics, target: float, base95: float) -> float:
        reward = 10.0 - 0.5 * ratio * HEADROOM_FRACTION * 100.0
        if base95 and base95 > target:
            reward -= 15.0
        if metrics.errors_pct > 2.0:
            reward -= 30.0
        return round(reward, 4)


def make_servicer(model: str = "cql", weights: Optional[str] = None,
                  observe_out: Optional[str] = None) -> CapacityPolicyServicer:
    here = os.path.dirname(os.path.abspath(__file__))
    weights_path = weights or os.environ.get(
        "CQL_WEIGHTS", os.path.join(here, "cql_weights.npz")
    )
    observe_path = observe_out or os.environ.get(
        "ONLINE_DATASET", os.path.join(here, "online_dataset.jsonl")
    )
    registry = PolicyRegistry(model, weights_path)
    return CapacityPolicyServicer(registry, OnlineBuffer(observe_path))


def serve(port: int, model: str = "cql", weights: Optional[str] = None,
          observe_out: Optional[str] = None, workers: int = 10) -> None:
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=workers))
    pb_grpc.add_CapacityPolicyServicer_to_server(
        make_servicer(model, weights, observe_out), server
    )
    server.add_insecure_port(f"127.0.0.1:{port}")
    server.start()
    print(f"capacity-policy [{model}] listening on 127.0.0.1:{port}", flush=True)
    server.wait_for_termination()


def cli(default_model: str) -> None:
    parser = argparse.ArgumentParser(description="CapacityPolicy gRPC service")
    parser.add_argument("--port", type=int, default=50053)
    parser.add_argument("--model", default=default_model, choices=["cql", "heuristic"])
    parser.add_argument("--weights", default=None)
    parser.add_argument("--observe-out", default=None)
    parser.add_argument("--workers", type=int, default=10)
    args = parser.parse_args()
    serve(args.port, args.model, args.weights, args.observe_out, args.workers)


if __name__ == "__main__":
    cli("cql")
