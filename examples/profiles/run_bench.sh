#!/usr/bin/env bash
# Прогон capacity-planner (dry-run) по всем профилям и сводный TSV.
# Использование: bash examples/profiles/run_bench.sh
set -u
cd "$(dirname "$0")/../.."   # корень проекта
EX=examples/profiles/extract.py

echo -e "slug\tshards\tnode_vcpu\tnode_ramGB\tnode_diskGB\tcl_now_vcpu\tcl_hor_vcpu\tcl_rec_vcpu\trec_ramGB\trec_diskTB\tci_vcpu\tscale\tmicroQPS\tp95ms\tsla_ok\topf\tmape\topf_vcpu\topf_ram\topf_disk\topf_iops"

for f in examples/profiles/*.yaml; do
  slug=$(basename "$f" .yaml)
  go run ./cmd/capacity-planner -config "$f" -dry-run 2>/dev/null | python3 "$EX" "$slug"
done
