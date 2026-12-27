// Команда calibrate — эмпирическая калибровка размера ноды на реальной БД.
//
// Гоняет pgbench на одном и том же сжатом ворклоаде при разном числе ядер
// (core-sweep), измеряет P95/TPS/утилизацию и:
//   - строит кривую P95(cores) и USL-подгонку (σ, κ) по TPS-спидупу;
//   - рекомендует минимальное число ядер, где P95 <= SLA (реальный elbow);
//   - измеряет «истинную» утилизацию ворклоада вместо фиксированной 0.65;
//   - сравнивает реальные P95 с аналитическим двойником (OracleProjectAt).
//
// Требует Docker (testcontainers). Требуется DOCKER_HOST до Colima-сокета:
//
//	DOCKER_HOST=unix:///Users/<you>/.colima/default/docker.sock \
//	  go run ./cmd/calibrate -config examples/capacity-spec.yaml -cores 1,2,4,8
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/perfmodel"
	"github.com/mgfallen/init-capacity-planner/internal/telemetry"
	"github.com/mgfallen/init-capacity-planner/internal/testbench"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

var (
	configFlag  = flag.String("config", "", "path to YAML workload specification")
	coresFlag   = flag.String("cores", "1,2,4,8", "comma-separated core counts to sweep")
	clients     = flag.Int("clients", 32, "pgbench concurrent clients")
	threads     = flag.Int("threads", 4, "pgbench threads")
	duration    = flag.Int("duration", 30, "pgbench duration, seconds")
	outPath     = flag.String("out", "", "path to write JSON (empty = stdout only)")
	image       = flag.String("image", "postgres:16-alpine", "postgres image")
	memMB       = flag.Int("mem-mb", 1536, "container memory limit, MB (в пределах RAM VM)")
	loadsFlag   = flag.String("load", "1.0", "comma-separated load ratios (clients = -clients*ratio)")
	profileFlag = flag.String("profile", "", "history profile label (default: spec basename)")
	histPath    = flag.String("hist", "", "append history records to <json> (perfmodel.Dataset)")
)

// meas — реальные метрики микро-теста для одного числа ядер и нагрузки.
type meas struct {
	Cores      int64   `json:"cores"`
	Load       float64 `json:"load"`
	P95MS      float64 `json:"p95_ms"`
	MeanMS     float64 `json:"mean_ms"`
	TPS        float64 `json:"tps"`
	CPUUtilPct float64 `json:"cpu_util_pct"`
	RAMUtilPct float64 `json:"ram_util_pct"`
	CacheHit   float64 `json:"cache_hit"`
	PredP95MS  float64 `json:"pred_p95_ms"` // аналитический двойник
	PredSlaMet bool    `json:"pred_sla_met"`
}

func main() {
	flag.Parse()
	if *configFlag == "" {
		fmt.Fprintln(os.Stderr, "usage: calibrate -config <spec.yaml> -cores '1,2,4,8' [-clients N] [-duration S]")
		flag.Usage()
		os.Exit(2)
	}
	coreList, err := parseCores(*coresFlag)
	if err != nil {
		fatal("cores: %v", err)
	}
	loads, err := parseLoads(*loadsFlag)
	if err != nil {
		fatal("load: %v", err)
	}

	prepared, err := loadSpec(*configFlag)
	if err != nil {
		fatal("%v", err)
	}
	nodeSpec := config.PerShard(prepared)
	baseNode := analyzer.Analyze(nodeSpec)
	dp := transformer.Downscale(nodeSpec, baseNode, 0)

	// История стенда: продолжаем накопленную, либо начинаем новую.
	hist := &perfmodel.Dataset{}
	if *histPath != "" {
		if d, err := perfmodel.Load(*histPath); err == nil && len(d.Records) > 0 {
			hist = d
		}
	}
	profile := *profileFlag
	if profile == "" {
		profile = strings.TrimSuffix(filepath.Base(*configFlag), filepath.Ext(*configFlag))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	rows := make([]meas, 0, len(coreList)*len(loads))
	for _, m := range coreList {
		for _, load := range loads {
			cli := max(1, int(float64(*clients)*load))
			mt, err := runSweep(ctx, nodeSpec, baseNode, dp, int(m), cli)
			if err != nil {
				fatal("прогон на %d ядрах / load %.2f: %v", m, load, err)
			}
			pred := experiment.OracleProjectAt(mt, baseNode, nodeSpec, dp, m)
			rows = append(rows, meas{
				Cores:      m,
				Load:       load,
				P95MS:      mt.P95LatencyMs,
				MeanMS:     mt.MeanLatencyMs,
				TPS:        mt.TxThroughput,
				CPUUtilPct: mt.CPUUtilPercent,
				RAMUtilPct: mt.RAMUsagePercent,
				CacheHit:   mt.CacheHitRatio,
				PredP95MS:  pred.ProdP95LatencyMs,
				PredSlaMet: pred.ProdSlaMet,
			})
			hist.Add(perfmodel.Record{
				Profile: profile, Cores: m, LoadRatio: load,
				TPS: mt.TxThroughput, P95MS: mt.P95LatencyMs,
				CPUUtil: mt.CPUUtilPercent, RAMUtil: mt.RAMUsagePercent,
				CacheHit: mt.CacheHitRatio,
			})
			// Инкрементальное сохранение обоих выходов: данные не теряются
			// при падении на следующей точке.
			saveRows(rows, *outPath, prepared.TargetP95LatencyMS)
			saveHist(hist, *histPath)
			fmt.Printf("[done] cores=%d load=%.2f clients=%d real_p95=%.2fms tps=%.0f cpu=%.1f%% pred_p95=%.2fms\n",
				m, load, cli, mt.P95LatencyMs, mt.TxThroughput, mt.CPUUtilPercent, pred.ProdP95LatencyMs)
		}
	}

	// Рекомендация и USL считаются по номинальной нагрузке (load=1.0).
	nominal := nominalRows(rows)
	sigma, kappa, uslOK := fitUSL(nominal)
	printTable(rows, sigma, kappa, uslOK, prepared.TargetP95LatencyMS)

	rec := recommend(nominal, prepared.TargetP95LatencyMS)
	if rec == 0 {
		fmt.Printf("\nрекомендация: SLA не достигнута ни на одном числе ядер (цель %.0f мс)\n",
			prepared.TargetP95LatencyMS)
	} else {
		fmt.Printf("\nрекомендация размера ноды: %d ядер (миним. с real P95<=%.0f мс)\n",
			rec, prepared.TargetP95LatencyMS)
		for _, r := range nominal {
			if r.Cores == rec {
				fmt.Printf("истинная утилизация ворклоада на %d ядрах: %.1f%% (вместо default 65%%)\n",
					rec, r.CPUUtilPct)
			}
		}
	}

	if *outPath != "" {
		out := struct {
			Cores []meas `json:"cores_sweep"`
			USL   struct {
				Sigma, Kappa float64
				OK           bool
			}
			Recommended int64
			TargetP95   float64
		}{Cores: rows, Recommended: rec, TargetP95: prepared.TargetP95LatencyMS}
		out.USL.Sigma, out.USL.Kappa, out.USL.OK = sigma, kappa, uslOK
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			fatal("json: %v", err)
		}
		if err := os.WriteFile(*outPath, b, 0o644); err != nil {
			fatal("write: %v", err)
		}
		fmt.Printf("saved: %s\n", *outPath)
	}
}

// saveRows инкрементально пишет измеренные строки в JSON (без USL/рекомендации),
// чтобы данные не терялись при падении на следующем числе ядер.
func saveRows(rows []meas, path string, target float64) {
	if path == "" {
		return
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	out := struct {
		Cores     []meas  `json:"cores_sweep"`
		TargetP95 float64 `json:"target_p95_ms"`
	}{Cores: rows, TargetP95: target}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		fmt.Printf("warning: incremental save: %v\n", err)
	}
}

// parseCores разбирает "1,2,4,8" в отсортированный список уникальных ядер.
func parseCores(s string) ([]int64, error) {
	var out []int64
	seen := map[int64]bool{}
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, err
		}
		if v < 1 {
			return nil, fmt.Errorf("cores <= 0: %d", v)
		}
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty cores list")
	}
	return out, nil
}

func loadSpec(path string) (config.PreparedSpec, error) {
	raw, err := config.LoadFromFile(path)
	if err != nil {
		return config.PreparedSpec{}, fmt.Errorf("load %s: %w", path, err)
	}
	p, err := config.Normalize(raw)
	if err != nil {
		return config.PreparedSpec{}, fmt.Errorf("normalize: %w", err)
	}
	return p, nil
}

// runSweep запускает один pgbench-прогон микро-теста на `cores` ядрах и
// `cli` одновременных клиентов (нагрузка).
func runSweep(ctx context.Context, nodeSpec config.PreparedSpec, base model.ResourceVector, dp transformer.DownscaleParams, cores, cli int) (model.TestMetrics, error) {
	// Память фиксируем флагом (меняем только CPU); лимит — в пределах RAM VM,
	// иначе OOM-kill postmaster при инициализации БД.
	memBytes := int64(*memMB) * 1024 * 1024
	runner := testbench.DockerRunner{Collector: telemetry.NewCgroupCollector()}
	res, err := runner.Run(ctx, testbench.Config{
		Image:           *image,
		Database:        "capdb",
		Username:        "cap",
		Password:        "cap",
		Scale:           10,
		Clients:         cli,
		Threads:         *threads,
		DurationSeconds: *duration,
		Limits: telemetry.Limits{
			MemoryBytes: memBytes,
			NanoCPUs:    int64(cores) * 1e9,
		},
	})
	if err != nil {
		return model.TestMetrics{}, err
	}
	return res.Metrics, nil
}

// parseLoads разбирает "0.5,1.0,1.5" в список положительных нагрузочных долей.
func parseLoads(s string) ([]float64, error) {
	var out []float64
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		v, err := strconv.ParseFloat(p, 64)
		if err != nil {
			return nil, err
		}
		if v <= 0 {
			return nil, fmt.Errorf("load <= 0: %v", v)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty load list")
	}
	return out, nil
}

// saveHist инкрементально пишет накопленную историю стенда (-hist).
func saveHist(ds *perfmodel.Dataset, path string) {
	if path == "" {
		return
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	if err := ds.Save(path); err != nil {
		fmt.Printf("warning: save hist: %v\n", err)
	}
}

// nominalRows отбирает замеры номинальной нагрузки (load ≈ 1.0) — для
// рекомендации размера и USL-подгонки.
func nominalRows(rows []meas) []meas {
	out := make([]meas, 0, len(rows))
	for _, r := range rows {
		// Точное сравнение load с 1: сетка задаётся явно, номинальная — ровно 1.
		if r.Load <= 1.0+1e-9 && r.Load >= 1.0-1e-9 {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return rows
	}
	return out
}

// fitUSL подгоняет (σ, κ) по эмпирическому TPS-спидупу: r(n)=n/(1+σ(n−1)+κ·n(n−1)).
// Решение 2x2 по двум точкам с cores>1; ok=false при нехватке точек.
func fitUSL(rows []meas) (sigma, kappa float64, ok bool) {
	var pts [][2]float64 // n, r(n)
	for _, r := range rows {
		if r.Cores == rows[0].Cores { // базисная точка tps(cores_min)
			continue
		}
		if rows[0].TPS <= 0 {
			return 0, 0, false
		}
		pts = append(pts, [2]float64{float64(r.Cores), r.TPS / rows[0].TPS})
	}
	if len(pts) < 2 {
		return 0, 0, false
	}
	// две точки (n1,r1), (n2,r2):
	//   σ(n−1) + κ·n(n−1) = n/r − 1
	n1, r1 := pts[len(pts)-2][0], pts[len(pts)-2][1]
	n2, r2 := pts[len(pts)-1][0], pts[len(pts)-1][1]
	a1, b1 := n1-1, n1*n1-n1
	a2, b2 := n2-1, n2*n2-n2
	det := a1*b2 - a2*b1
	if det == 0 {
		return 0, 0, false
	}
	sig := ((n1/r1-1)*b2 - (n2/r2-1)*b1) / det
	kap := ((n1/r1 - 1) - sig*a1) / b1
	return sig, kap, true
}

// uslRatio — предсказанный спидуп USL на n ядрах.
func uslRatio(n, sigma, kappa float64) float64 {
	d := 1 + sigma*(n-1) + kappa*n*(n-1)
	if d <= 0 {
		return 0
	}
	return n / d
}

// recommend — минимальное число ядер с реальным P95 <= target (0 = нет).
func recommend(rows []meas, target float64) int64 {
	best := int64(0)
	for _, r := range rows {
		if r.P95MS <= target {
			return r.Cores
		}
	}
	return best
}

func printTable(rows []meas, sigma, kappa float64, uslOK bool, target float64) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "load\tcores\tp95_ms\ttps\ttps_speedup\tcpu%\tram%\tpred_p95\tpred_sla")
	// База спидупа — номинальная нагрузка (load=1) на минимальных ядрах.
	nom := nominalRows(rows)
	baseTPS := 0.0
	if len(nom) > 0 {
		baseTPS = nom[0].TPS
	}
	for _, r := range rows {
		sp := 1.0
		if baseTPS > 0 {
			sp = r.TPS / baseTPS
		}
		fmt.Fprintf(w, "%.1f\t%d\t%.2f\t%.0f\t%.3f\t%.1f\t%.1f\t%.2f\t%v\n",
			r.Load, r.Cores, r.P95MS, r.TPS, sp, r.CPUUtilPct, r.RAMUtilPct, r.PredP95MS, r.PredSlaMet)
	}
	w.Flush()
	if uslOK {
		fmt.Printf("USL: sigma=%.5f kappa=%.6f (eff 2c=%.2f, 8c=%.2f)\n",
			sigma, kappa, uslRatio(2, sigma, kappa), uslRatio(8, sigma, kappa))
	} else {
		fmt.Println("USL: точек core-sweep < 2, подгонка невозможна")
	}
	_ = target
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "calibrate: "+format+"\n", args...)
	os.Exit(1)
}
