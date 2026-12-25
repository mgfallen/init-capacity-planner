// Команда shard-sweep — аналитическая развёртка «число шардов -> ресурсы» для
// Initial Capacity Planning (cold-start). Отвечает на вопрос «сколько нужно
// шардов», показывая, где кривая per-node ресурсов перестаёт уменьшаться, и где
// нода впервые укладывается в потолок одного инстанса (elbow).
//
// Важно: аналитическая модель scale-инвариантна по построению (Analyze всегда
// размеряет ноду на utilTarget=0.65, а per-node CPU ∝ 1/s), поэтому «скачок»
// появляется только от накладных (RAM-overhead/нода, coordinator-оверхед) и от
// ограничений инстанса. Отсюда определение elbow:
//
//	elbow = минимальное число шардов, при котором НЕ превышен потолок ноды
//	        (max-node-vcpu, max-node-ram-gb)
//
// Использование:
//
//	go run ./cmd/shard-sweep -config examples/capacity-spec.yaml -max-shards 12
//	go run ./cmd/shard-sweep -config ... -max-node-vcpu 16 -max-node-ram-gb 128 \
//	    -real real.json        # сверка Prediction vs Real (Δ-таблица)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

var (
	configPath = flag.String("config", "", "path to YAML workload specification")
	maxShards  = flag.Int("max-shards", 16, "upper bound of the shard sweep")
	maxVCPU    = flag.Int64("max-node-vcpu", 64, "per-node vCPU capacity ceiling")
	maxRAMGB   = flag.Int64("max-node-ram-gb", 512, "per-node RAM capacity ceiling (GB)")
	nodeFixed  = flag.Float64("node-fixed", 0, "fixed cost per node (ops/network), for the cost curve")
	realPath   = flag.String("real", "", "JSON with real measured values for Prediction vs Real")
	outPath    = flag.String("out", "", "path to write sweep table JSON (empty = stdout only)")
)

// costWeights — веса ресурсов в прокси-стоимости (как веса RUI в eval).
var costWeights = struct{ VCPU, RAMGB, DiskGB float64 }{0.40, 0.35, 0.25}

// row — одна точка развёртки по числу шардов (все величины уровня ноды/кластера).
type row struct {
	Shards int `json:"shards"`
	// Node — ресурсы одного шарда (ноды).
	Node model.ResourceVector `json:"node"`
	// Cluster — суммарные ресурсы кластера (с coordinator-оверхедом).
	Cluster model.ResourceVector `json:"cluster"`
	// P95MS — спроецированный промышленный P95 цифрового двойника на ноду.
	P95MS float64 `json:"p95_ms"`
	// SlackMS — запас до SLA (отрицательный = нарушение).
	SlackMS float64 `json:"slack_ms"`
	// Fits — укладывается ли нода в потолки инстанса.
	Fits bool `json:"fits"`
	// NodeVCPUReductionPct — маргинальное снижение per-node vCPU к шагу s-1.
	NodeVCPUReductionPct float64 `json:"node_vcpu_reduction_pct"`
	// Cost — прокси-стоимость кластера (весовая сумма + node-fixed на ноду).
	Cost float64 `json:"cost"`
}

// realDims — реальные значения (из примера Prediction vs Real).
type realDims struct {
	VCPU   float64 `json:"vcpu"`
	RAMGB  float64 `json:"ram_gb"`
	DiskGB float64 `json:"disk_gb"`
}

type realValues struct {
	Shards     int      `json:"shards"`
	TargetP95  float64  `json:"target_p95_ms"`
	PerNode    realDims `json:"per_node"`
	Cluster    realDims `json:"cluster"`
	P95MS      float64  `json:"p95_ms"`
	CPUUtilPct float64  `json:"cpu_util_pct"`
}

func main() {
	flag.Parse()
	if *configPath == "" {
		fmt.Fprintln(os.Stderr, "usage: shard-sweep -config <spec.yaml> [-max-shards N] [-max-node-vcpu N] [-max-node-ram-gb N] [-real real.json]")
		flag.Usage()
		os.Exit(2)
	}

	raw, err := config.LoadFromFile(*configPath)
	if err != nil {
		fatal("load config: %v", err)
	}
	prepared, err := config.Normalize(raw)
	if err != nil {
		fatal("normalize: %v", err)
	}

	rows := buildRows(prepared, *maxShards, *maxVCPU, *maxRAMGB, *nodeFixed)
	printTable(rows, prepared.TargetP95LatencyMS)

	elbow := Elbow(rows)
	fmt.Printf("\nelbow: минимальное число шардов под потолками (vCPU≤%d, RAM≤%dGB) = %d",
		*maxVCPU, *maxRAMGB, elbow)
	if elbow == 0 {
		fmt.Print(" (ни один вариант не уложился в потолки — увеличьте лимиты или шардов)")
	}
	fmt.Println()

	if *realPath != "" {
		rv, err := loadReal(*realPath)
		if err != nil {
			fatal("real: %v", err)
		}
		printDelta(rows, rv)
	}

	if *outPath != "" {
		if err := writeJSON(*outPath, rows); err != nil {
			fatal("write: %v", err)
		}
		fmt.Printf("saved: %s\n", *outPath)
	}
}

// buildRows прогоняет аналитический конвейер для s = 1..maxShards.
func buildRows(prepared config.PreparedSpec, maxShards int, maxVCPU, maxRAMGB int64, nodeFixed float64) []row {
	future := planner.Project(prepared)
	rows := make([]row, 0, maxShards)
	for s := 1; s <= maxShards; s++ {
		future.ShardCount = s
		nodeSpec := config.PerShard(future)
		node := analyzer.Analyze(nodeSpec)
		cluster := config.ClusterResources(node, nodeSpec)

		dp := transformer.Downscale(nodeSpec, node, 0)
		micro := model.TestMetrics{
			P95LatencyMs:  targetMB(prepared) * 0.80,
			MeanLatencyMs: targetMB(prepared) * 0.50,
			QPS:           float64(dp.MicroQPS),
			TxThroughput:  float64(dp.MicroQPS),
		}
		proj := experiment.Oracle(micro, node, nodeSpec, dp)

		fits := node.VCPU <= maxVCPU && node.RAMMB <= maxRAMGB*1024

		rows = append(rows, row{
			Shards:  s,
			Node:    node,
			Cluster: cluster,
			P95MS:   proj.ProdP95LatencyMs,
			SlackMS: proj.SlackMS,
			Fits:    fits,
			Cost:    float64(s) * (costWeighted(node) + nodeFixed),
		})
	}
	// маргинальное снижение per-node vCPU (r_s-1 -> r_s).
	for i := 1; i < len(rows); i++ {
		prev := float64(rows[i-1].Node.VCPU)
		if prev > 0 {
			rows[i].NodeVCPUReductionPct = (prev - float64(rows[i].Node.VCPU)) / prev * 100.0
		}
	}
	return rows
}

// Elbow — минимальное число шардов, при котором нода укладывается в потолки
// инстанса. 0, если ни один не укладывается.
func Elbow(rows []row) int {
	for _, r := range rows {
		if r.Fits {
			return r.Shards
		}
	}
	return 0
}

// costWeighted — весовая прокси-стоимость одной ноды (vCPU/RAM/диск).
func costWeighted(n model.ResourceVector) float64 {
	return costWeights.VCPU*float64(n.VCPU) +
		costWeights.RAMGB*float64(n.RAMMB)/1024.0 +
		costWeights.DiskGB*float64(n.DiskGB)
}

// targetMB — целевая P95 из спецификации (дефолт 100 мс).
func targetMB(ps config.PreparedSpec) float64 {
	if ps.TargetP95LatencyMS > 0 {
		return ps.TargetP95LatencyMS
	}
	return 100
}

func printTable(rows []row, target float64) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "shards\tnode_cpu\tnode_ramGB\tnode_diskGB\tcpu_red%%\tcluster_cpu\tcluster_ramGB\tcluster_diskGB\tp95\tSLA_slack\tfits\tcost\n")
	for _, r := range rows {
		mark := " "
		if r.Fits {
			mark = "*"
		}
		fmt.Fprintf(w, "%d\t%d\t%.1f\t%.1f\t%.2f\t%d\t%.1f\t%.1f\t%.1f\t%.1f\t%s\t%.1f\n",
			r.Shards,
			r.Node.VCPU, float64(r.Node.RAMMB)/1024, float64(r.Node.DiskGB),
			r.NodeVCPUReductionPct,
			r.Cluster.VCPU, float64(r.Cluster.RAMMB)/1024, float64(r.Cluster.DiskGB),
			r.P95MS, r.SlackMS, mark, r.Cost)
	}
	w.Flush()
	_ = target
}

// deltaPct — отклонение предсказания от реального: (pred-real)/real*100.
func deltaPct(pred, real float64) float64 {
	if real == 0 {
		return 0
	}
	return (pred - real) / real * 100.0
}

func printDelta(rows []row, rv realValues) {
	var r *row
	for i := range rows {
		if rows[i].Shards == rv.Shards {
			r = &rows[i]
			break
		}
	}
	if r == nil {
		fmt.Printf("\nreal: шардов в реальных данных=%d нет в sweep (max=%d)\n", rv.Shards, *maxShards)
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "Параметр\tPrediction\tReal\tΔ%")
	fmt.Fprintf(w, "CPU на 1 шард (Primary)\t%.2f vCPU\t%.0f vCPU\t%.1f%%\n",
		float64(r.Node.VCPU), rv.PerNode.VCPU, deltaPct(float64(r.Node.VCPU), rv.PerNode.VCPU))
	fmt.Fprintf(w, "RAM на 1 шард (Primary)\t%.1f GB\t%.0f GB\t%.1f%%\n",
		float64(r.Node.RAMMB)/1024, rv.PerNode.RAMGB, deltaPct(float64(r.Node.RAMMB)/1024, rv.PerNode.RAMGB))
	fmt.Fprintf(w, "Storage на 1 шард (Primary)\t%.1f GB\t%.0f GB\t%.1f%%\n",
		float64(r.Node.DiskGB), rv.PerNode.DiskGB, deltaPct(float64(r.Node.DiskGB), rv.PerNode.DiskGB))
	fmt.Fprintf(w, "Суммарный CPU (%d шардов)\t%.2f vCPU\t%.0f vCPU\t%.1f%%\n",
		rv.Shards, float64(r.Cluster.VCPU), rv.Cluster.VCPU, deltaPct(float64(r.Cluster.VCPU), rv.Cluster.VCPU))
	fmt.Fprintf(w, "Суммарная RAM (%d шардов)\t%.1f GB\t%.0f GB\t%.1f%%\n",
		rv.Shards, float64(r.Cluster.RAMMB)/1024, rv.Cluster.RAMGB, deltaPct(float64(r.Cluster.RAMMB)/1024, rv.Cluster.RAMGB))
	fmt.Fprintf(w, "Суммарный Storage (%d шардов)\t%.1f GB\t%.0f GB\t%.1f%%\n",
		rv.Shards, float64(r.Cluster.DiskGB), rv.Cluster.DiskGB, deltaPct(float64(r.Cluster.DiskGB), rv.Cluster.DiskGB))
	fmt.Fprintf(w, "P95 Latency на пике\t%.1f мс\t%.1f мс\t%.1f%%\n",
		r.P95MS, rv.P95MS, deltaPct(r.P95MS, rv.P95MS))
	modelUtil := config.GetModelParams().UtilTarget * 100
	fmt.Fprintf(w, "CPU Utilization (в пике)\t%.1f%%\t%.1f%%\t%.1f%%\n",
		modelUtil, rv.CPUUtilPct, deltaPct(modelUtil, rv.CPUUtilPct))
	w.Flush()
}

func loadReal(path string) (realValues, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return realValues{}, err
	}
	var rv realValues
	if err := json.Unmarshal(b, &rv); err != nil {
		return realValues{}, err
	}
	return rv, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "shard-sweep: "+format+"\n", args...)
	os.Exit(1)
}
