#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Генератор бенчмарк-профилей Initial Capacity Planning (Блок 1, YAML).

Создаёт 15 детерминированных профилей в examples/profiles/*.yaml,
покрывающих шардирование, партиционирование и разнообразные нагрузки.
Каждый профиль = полный контракт postgres_capacity_profile.
"""
import os

OUT = os.path.dirname(os.path.abspath(__file__))


def yaml(name, # noqa: C901
         peak_qps=5000, rw="80:20", zipf=0.9, avg_tx=15,
         point=70, rng=20, join=10,
         daily=5000000, retention=365, row=512, indexes=3, toast=15,
         part_enabled=False, part_type="range", part_total=0, part_active=0, prune=0.85,
         repl=3, conn=2000, dead=0.15,
         shard_enabled=False, shard_count=1, dist="hash", imbalance=0.0, coord=0.0,
         horizon=24, qps_growth=30, data_growth=40, conf=0.90, cv=0.10,
         p95=100, env="production", storage="nvme", latency=1.5, arch="amd64"):
    return f"""apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec

# {name}
infrastructure_constraints:
  target_environment: "{env}"
  storage_class: "{storage}"
  inter_node_latency_ms: {latency}
  cpu_architecture: "{arch}"
  target_p95_latency_ms: {p95}

workload_characteristics:
  peak_qps: {peak_qps}
  read_write_ratio: "{rw}"
  data_access_pattern: "zipfian"
  zipf_alpha: {zipf}
  avg_transaction_duration_ms: {avg_tx}
  query_complexity_mix:
    point_selects_percent: {point}
    range_scans_percent: {rng}
    complex_joins_percent: {join}

schema_and_growth:
  daily_new_records: {daily}
  retention_days: {retention}
  avg_row_raw_bytes: {row}
  indexes_per_table: {indexes}
  toast_usage_percent: {toast}

partitioning_strategy:
  enabled: {"true" if part_enabled else "false"}
  partition_type: "{part_type}"
  total_partitions_count: {part_total}
  active_partitions_count: {part_active}
  pruning_efficiency: {prune}

replication_and_ha:
  replication_factor: {repl}
  replication_mode: "asynchronous"
  cross_az_replication: {"true" if repl >= 3 else "false"}

mvcc_and_concurrency:
  avg_transaction_duration_ms: {avg_tx}
  connection_pooling: true
  pooler_mode: "transaction"
  active_client_connections: {conn}
  target_dead_tuple_ratio: {dead}

sharding:
  enabled: {"true" if shard_enabled else "false"}
  shard_count: {shard_count}
  distribution: "{dist}"
  hotspot_imbalance: {imbalance}
  coordinator_overhead_percent: {coord}

planning:
  horizon_months: {horizon}
  qps_growth_percent_per_year: {qps_growth}
  data_growth_percent_per_year: {data_growth}
  confidence_level: {conf}
  uncertainty_cv: {cv}
"""


def main():
    profiles = {
        # 1. Тяжёлый мульти-тенант: 8 шардов, hash, высокий RPS
        "01-sharded-multitenant": dict(
            name="Шардированный мульти-тенант (8×hash, 10k RPS)",
            peak_qps=10000, shard_enabled=True, shard_count=8, dist="hash",
            imbalance=0.20, coord=5, conn=2000),
        # 2. Шардирование range, меньше шардов
        "02-sharded-range": dict(
            name="Шардированный range (4×hash-range, 6k RPS)",
            peak_qps=6000, shard_enabled=True, shard_count=4, dist="range",
            imbalance=0.30, coord=8, conn=1500),
        # 3. Партиционирование без шардирования (time-series, одна нода)
        "03-partitioned-timeseries": dict(
            name="Партиционированный time-series (1 нода)",
            peak_qps=3000, part_enabled=True, part_type="range", part_total=52,
            part_active=4, prune=0.85, zipf=0.7, rng=40),
        # 4. Append-heavy write журнал
        "04-write-heavy-append": dict(
            name="Write-heavy append (30:70, WAL)",
            peak_qps=4000, rw="30:70", zipf=0.8, dead=0.20, daily=20000000,
            retention=90),
        # 5. Reada-heavy OLTP point
        "05-read-heavy-oltp": dict(
            name="Read-heavy OLTP (90:10, point)",
            peak_qps=8000, rw="90:10", point=90, rng=8, join=2, p95=50),
        # 6. Join-heavy аналитика
        "06-join-heavy-analytics": dict(
            name="Join-heavy аналитика (RPS невысокий, CPU тяжёлый)",
            peak_qps=800, point=10, rng=20, join=70, avg_tx=80, p95=300,
            conn=400, indexes=8),
        # 7. Высокая асимметрия (hotspot, zipf=1.5)
        "07-high-skew-hotspot": dict(
            name="Высокая асимметрия (hotspot, zipf=1.5)",
            peak_qps=5000, zipf=1.5, part_enabled=True, part_total=100,
            part_active=2, prune=0.95),
        # 8. Равномерный доступ (zipf=0.2), большая выборка
        "08-low-skew-uniform": dict(
            name="Равномерный доступ (zipf=0.2)",
            peak_qps=5000, zipf=0.2),
        # 9. Высокая репликация (factor=5, cross-az)
        "09-high-replication": dict(
            name="Высокая репликация (factor=5, cross-az)",
            peak_qps=4000, repl=5, conn=1200),
        # 10. MVCC/heavy concurrency + bloat
        "10-mvcc-heavy": dict(
            name="Тяжёлая конкуренция MVCC (dead tuples)",
            peak_qps=3500, dead=0.40, avg_tx=40, conn=4000),
        # 11. Крупное хранилище (warehouse), низкий RPS
        "11-large-warehouse": dict(
            name="Крупное хранилище (низкий RPS, много данных)",
            peak_qps=300, rw="20:80", rng=50, join=30, daily=8000000,
            retention=1095, indexes=6, conn=300, repl=2),
        # 12. Маленький сервис (без шардинга, низкий RPS)
        "12-small-service": dict(
            name="Малый сервис (1 нода, 500 RPS)",
            peak_qps=500, conn=100, repl=2, qps_growth=15, data_growth=20),
        # 13. Строгое SLA (P95=50мс) + высокая неопределённость
        "13-strict-sla-uncertain": dict(
            name="Строгое SLA (50мс) + высокая неопределённость (cv=0.2)",
            peak_qps=6000, p95=50, cv=0.20, conf=0.95),
        # 14. Гибрид: шардирование + партиционирование
        "14-sharded-partitioned": dict(
            name="Гибрид: 6×hash + партиционирование",
            peak_qps=12000, shard_enabled=True, shard_count=6, dist="hash",
            imbalance=0.15, coord=6, part_enabled=True, part_total=52,
            part_active=4, prune=0.85, conn=3000),
        # 15. Баланс нагрузки и данных, средний профиль
        "15-balanced-mixed": dict(
            name="Сбалансированный смешанный профиль",
            peak_qps=5000, rw="70:30", point=60, rng=25, join=15, repl=3,
            zipf=1.0, dead=0.15, conn=1500),
    }

    os.makedirs(OUT, exist_ok=True)
    for slug, kw in profiles.items():
        text = yaml(name=kw.pop("name"), **kw)
        path = os.path.join(OUT, slug + ".yaml")
        with open(path, "w") as f:
            f.write(text)
        print(f"wrote {slug}.yaml  ({len(text.split())} слов)")


if __name__ == "__main__":
    main()
