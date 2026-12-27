#!/usr/bin/env python3
# Извлекает сводную строку TSV из JSON-отчёта capacity-planner (на stdin).
# Использование: cap-json | python3 extract.py <slug>
import json, sys

d = json.load(sys.stdin)
slug = sys.argv[1] if len(sys.argv) > 1 else "?"
s = d["sharding"]; n = d["per_node_resources"]; now = d["resources_now"]
hor = d["resources_horizon"]; rec = d["recommended"]; ci = d["confidence_interval"]["vcpu"]
dp = d["downscale"]; up = d["upscaled"]; em = d["eval_metrics"]
o = em["opf_component"]

print(f'{slug}\t{s["shard_count"]}\t{n["vcpu"]}\t{n["ram_mb"]/1024:.1f}\t{n["disk_gb"]/1024:.1f}'
      f'\t{now["vcpu"]}\t{hor["vcpu"]}\t{rec["vcpu"]}\t{rec["ram_mb"]/1024:.0f}\t{rec["disk_gb"]/1024:.1f}'
      f'\t[{ci["lo"]},{ci["hi"]}]\t{dp["scale_factor"]:.2f}\t{dp["micro_qps"]}'
      f'\t{up["prod_p95_latency_ms"]:.0f}\t{"Y" if up["prod_sla_met"] else "N"}'
      f'\t{em["opf_mean"]:.3f}\t{em["mape_vs_base"]:.1f}'
      f'\t{o["vcpu"]:.3f}\t{o["ram_mb"]:.3f}\t{o["disk_gb"]:.3f}\t{o["disk_iops"]:.3f}')
