"""gRPC-сервер CapacityPolicy с CQL и cold-start fallback."""

from __future__ import annotations

from policy_service import cli

if __name__ == "__main__":
    cli("cql")
