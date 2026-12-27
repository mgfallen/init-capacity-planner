"""gRPC-сервер CapacityPolicy с эвристическим baseline."""

from __future__ import annotations

from policy_service import cli

if __name__ == "__main__":
    cli("heuristic")
