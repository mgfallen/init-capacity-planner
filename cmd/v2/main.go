// Команда v2 — History-Driven Capacity Planning: report, rl, apply.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/env"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/perfmodel"
	"github.com/mgfallen/init-capacity-planner/internal/rl"
	"github.com/mgfallen/init-capacity-planner/internal/testbench"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
	"github.com/mgfallen/init-capacity-planner/pkg/agent_client"
	"github.com/mgfallen/init-capacity-planner/pkg/capacity"
)

func main() {
	usage := "usage: v2 <report|rl> [flags]"
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "report":
		runReport(os.Args[2:])
	case "rl":
		runRL(os.Args[2:])
	case "apply":
		runApply(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n%s\n", os.Args[1], usage)
		os.Exit(2)
	}
}

// report — таблица CoresFor(QPS) по профилям из собранной истории стенда.
func runReport(args []string) {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	hist := fs.String("hist", "", "path to perf_hist.json (history)")
	qpsFlag := fs.String("qps", "5000,10000,20000", "comma-separated QPS points")
	sla := fs.Float64("sla", 100, "target P95 SLA, ms")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *hist == "" {
		fmt.Fprintln(os.Stderr, "report: -hist is required")
		os.Exit(2)
	}
	qps, err := parseQPS(*qpsFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "report: bad -qps: %v\n", err)
		os.Exit(2)
	}
	ds, err := perfmodel.Load(*hist)
	if err != nil {
		log.Fatalf("report: load history: %v", err)
	}
	profiles := sortedProfiles(ds)

	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "qps\tprofile\tcores\tp95_ms")
	for _, q := range qps {
		for _, p := range profiles {
			need := perfmodel.CoresFor(ds, p, q, *sla)
			if need.Cores == 0 {
				fmt.Fprintf(w, "%.0f\t%s\tN/A (SLA %.0fms недостижима)\t-\n", q, p, *sla)
				continue
			}
			fmt.Fprintf(w, "%.0f\t%s\t%d\t%.2f\n", q, p, need.Cores, need.P95MS)
		}
	}
	w.Flush()
}

// parseQPS разбирает список точек QPS "5000,10000".
func parseQPS(s string) ([]float64, error) {
	var out []float64
	for _, tok := range strings.Split(s, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		v, err := strconv.ParseFloat(tok, 64)
		if err != nil {
			return nil, fmt.Errorf("%q: %v", tok, err)
		}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty qps list")
	}
	return out, nil
}

// sortedProfiles — уникальные профили истории в алфавитном порядке.
func sortedProfiles(ds *perfmodel.Dataset) []string {
	seen := map[string]bool{}
	for _, r := range ds.Records {
		seen[r.Profile] = true
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// rl собирает датасет, обучает CQL и применяет политику.
func runRL(args []string) {
	fs := flag.NewFlagSet("rl", flag.ExitOnError)
	cfgPath := fs.String("config", "", "path to YAML workload spec")
	episodes := fs.Int("episodes", 1, "RL episodes (rollouts)")
	runs := fs.Int("runs", 2, "repeated micro-test runs per step")
	horizon := fs.Int("horizon", 0, "horizon in months (0 = from spec)")
	microCPU := fs.Int("micro-cpu", 2, "CPU cores of micro-test container")
	dataset := fs.String("dataset", "ml_service/offline_dataset.json", "output offline dataset")
	seed := fs.Int64("seed", 7, "RNG seed for random policy")
	dryRun := fs.Bool("dry-run", false, "сбор датасета на цифровом двойнике (без Docker)")
	py := fs.String("py", "python3", "python interpreter for train_cql/server_cql; '' = skip ML")
	weights := fs.String("weights", "ml_service/cql_weights.npz", "output CQL weights path")
	apply := fs.Bool("apply", false, "после обучения применить политику через gRPC (embeded server_cql.py)")
	port := fs.Int("port", 50053, "gRPC port for embedded server_cql.py")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *cfgPath == "" {
		fmt.Fprintln(os.Stderr, "rl: -config is required")
		os.Exit(2)
	}
	if *runs < 1 || *episodes < 1 {
		fmt.Fprintln(os.Stderr, "rl: -episodes and -runs must be >= 1")
		os.Exit(2)
	}

	raw, err := config.LoadFromFile(*cfgPath)
	if err != nil {
		log.Fatalf("rl: load spec: %v", err)
	}
	prepared, err := config.Normalize(raw)
	if err != nil {
		log.Fatalf("rl: normalize spec: %v", err)
	}
	// Эпизод разворачивается на уровне одной ноды (шарда).
	node := config.PerShard(prepared)
	if *horizon > 0 {
		node.HorizonMonths = *horizon
	}
	base := analyzer.Analyze(node)
	dp := transformer.Downscale(node, base, 0)
	log.Printf("rl: node horizon=%dм micro_data=%.2fGB micro_qps=%d clients=%d episodes=%d runs=%d",
		node.HorizonMonths, dp.MicroDataGB, dp.MicroQPS, dp.MicroConnections, *episodes, *runs)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Minute)
	defer cancel()

	var ev rl.StepEnv
	if *dryRun {
		ev = env.NewOracleEnv(node, syntheticMicro(node, dp), dp)
		log.Printf("rl: среда = цифровой двойник (dry-run, Docker не нужен)")
	} else {
		ev = env.NewMicroEnv(node, dp, *runs, testbench.RealProbe(ctx, *runs, int64(*microCPU)))
	}
	rng := rand.New(rand.NewSource(*seed))
	pol := rl.RandomPolicy(rng)

	var transitions []rl.Transition
	for ep := 1; ep <= *episodes; ep++ {
		tr, ret, err := rl.RolloutErr(ev, pol, node.HorizonMonths, 0.99)
		if err != nil {
			// Честно: упавший эпизод сохраняет только реально снятые шаги.
			log.Printf("rl: episode %d/%d ABORTED (реальные шаги=%d, return=%.2f): %v",
				ep, *episodes, len(tr), ret, err)
		} else {
			log.Printf("rl: episode %d/%d: шагов=%d return=%.2f", ep, *episodes, len(tr), ret)
		}
		transitions = append(transitions, tr...)
	}

	ds := rl.Dataset{Transitions: transitions}
	if err := rl.SaveDataset(ds, *dataset); err != nil {
		log.Fatalf("rl: save dataset: %v", err)
	}
	log.Printf("rl: датасет записан: %s (переходов=%d)", *dataset, len(transitions))
	printPolicy(transitions)

	if *py != "" {
		log.Printf("rl: обучение CQL: %s ml_service/train_cql.py --weights %s", *py, *weights)
		if err := runTraining(*py, *weights); err != nil {
			log.Printf("rl: обучение CQL пропущено: %v", err)
		}
	}
	if *apply {
		if err := doApply(ctx, *cfgPath, *microCPU, *py, *port, *dryRun); err != nil {
			log.Fatalf("rl: apply: %v", err)
		}
	}
}

// policyRow — лучший вариант для месяца по среднему reward в данных.
type policyRow struct {
	Month      int
	Action     int
	Ratio      float64
	MeanReward float64
	N          int
}

// buildPolicy группирует переходы по месяцу и находит argmax среднего reward.
func buildPolicy(transitions []rl.Transition) []policyRow {
	type agg struct{ n, sum float64 }
	grid := map[int]map[int]*agg{}
	for _, tr := range transitions {
		by := grid[tr.Month]
		if by == nil {
			by = map[int]*agg{}
			grid[tr.Month] = by
		}
		a := by[tr.Action]
		if a == nil {
			a = &agg{}
			by[tr.Action] = a
		}
		a.n++
		a.sum += tr.Reward
	}
	months := make([]int, 0, len(grid))
	for m := range grid {
		months = append(months, m)
	}
	sort.Ints(months)
	out := make([]policyRow, 0, len(months))
	for _, m := range months {
		best := -1
		bestMean := -1e9
		var bestN int
		for act, a := range grid[m] {
			if mean := a.sum / a.n; mean > bestMean {
				bestMean = mean
				best = act
				bestN = int(a.n)
			}
		}
		out = append(out, policyRow{Month: m, Action: best, Ratio: rl.ActionRatios[best],
			MeanReward: bestMean, N: bestN})
	}
	return out
}

// printPolicy выводит эмпирическую политику по месяцам.
func printPolicy(transitions []rl.Transition) {
	rows := buildPolicy(transitions)
	if len(rows) == 0 {
		fmt.Println("политика: данных нет (эпизоды пусты)")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "месяц\tdействие\theadroom_dоля\tmean_reward\tn_шагов")
	for _, r := range rows {
		fmt.Fprintf(w, "%d\t%d\t%.2f\t%.3f\t%d\n", r.Month, r.Action, r.Ratio, r.MeanReward, r.N)
	}
	w.Flush()
}

// apply прогоняет микро-тест, поднимает server_cql.py и применяет решение.
func runApply(args []string) {
	fs := flag.NewFlagSet("apply", flag.ExitOnError)
	cfgPath := fs.String("config", "", "path to YAML workload spec")
	microCPU := fs.Int("micro-cpu", 2, "CPU cores of micro-test container")
	dryRun := fs.Bool("dry-run", false, "микро-тест модельный (без Docker)")
	py := fs.String("py", "python3", "python interpreter for server_cql.py")
	port := fs.Int("port", 50053, "gRPC port for embedded server_cql.py")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *cfgPath == "" {
		fmt.Fprintln(os.Stderr, "apply: -config is required")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := doApply(ctx, *cfgPath, *microCPU, *py, *port, *dryRun); err != nil {
		log.Fatalf("apply: %v", err)
	}
}

// syntheticMicro — модельная телеметрия микро-теста (dry-run без Docker).
func syntheticMicro(node config.PreparedSpec, dp transformer.DownscaleParams) model.TestMetrics {
	target := node.TargetP95LatencyMS
	if target <= 0 {
		target = 100
	}
	return model.TestMetrics{
		P95LatencyMs:  target * 0.80,
		MeanLatencyMs: target * 0.50,
		QPS:           float64(dp.MicroQPS),
		TxThroughput:  float64(dp.MicroQPS),
	}
}

// runTraining запускает python ml_service/train_cql.py --weights <path>.
func runTraining(py, weights string) error {
	cmd := exec.Command(py, "ml_service/train_cql.py", "--weights", weights)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("train_cql: %w", err)
	}
	return nil
}

// waitReady ждёт готовности server_cql.py.
func waitReady(addr string, timeout time.Duration, out *bytes.Buffer) error {
	deadline := time.Now().Add(timeout)
	for {
		c, err := agent_client.NewGRPCNamed(addr, "")
		if err == nil {
			_ = c.Close()
			return nil
		}
		if strings.Contains(out.String(), "Traceback") &&
			!strings.Contains(out.String(), "address already in use") {
			return fmt.Errorf("server_cql упал при старте:\n%s", out.String())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("server_cql не поднялся за %v: %v\n%s", timeout, err, out.String())
		}
		time.Sleep(2 * time.Second)
	}
}

// doApply выполняет микро-тест, upscale, Decide и печать вектора.
func doApply(ctx context.Context, cfgPath string, microCPU int, py string, port int, dryRun bool) error {
	raw, err := config.LoadFromFile(cfgPath)
	if err != nil {
		return err
	}
	prepared, err := config.Normalize(raw)
	if err != nil {
		return fmt.Errorf("normalize spec: %w", err)
	}
	node := config.PerShard(prepared)
	base := analyzer.Analyze(node)
	dp := transformer.Downscale(node, base, 0)

	var micro model.TestMetrics
	if dryRun {
		micro = syntheticMicro(node, dp)
	} else {
		micro, err = testbench.RunMicroTest(ctx, dp, int64(microCPU))
		if err != nil {
			return fmt.Errorf("micro-test: %w", err)
		}
	}
	up := transformer.Upscale(base, node, micro, dp)
	log.Printf("apply: micro p95=%.2fms upscaled_p95=%.2fms target=%.0fms",
		micro.P95LatencyMs, up.ProdP95LatencyMs, node.TargetP95LatencyMS)

	// Embedded CQL-сервер: server_cql.py на весах, обученных на реальном датасете.
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, py, "ml_service/server_cql.py", "--port", strconv.Itoa(port))
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start server_cql: %w", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if err := waitReady(addr, 2*time.Minute, &out); err != nil {
		return err
	}
	log.Printf("apply: server_cql готов на %s", addr)

	c, err := agent_client.NewGRPCNamed(addr, "")
	if err != nil {
		return err
	}
	defer c.Close()

	info, err := c.Info(ctx)
	if err != nil {
		return fmt.Errorf("Info: %w", err)
	}
	headroom := info.HeadroomFraction
	if headroom <= 0 {
		headroom = capacity.DefaultHeadroom(config.GetModelParams())
	}
	state := capacity.Features(base, base, micro, node.TargetP95LatencyMS,
		up.ProdP95LatencyMs, headroom, config.GetModelParams().UtilTarget)
	decision, err := c.Decide(ctx, state, base, micro, node.TargetP95LatencyMS, up.ProdP95LatencyMs)
	if err != nil {
		return fmt.Errorf("Decide: %w", err)
	}
	if !decision.Valid {
		return fmt.Errorf("agent returned invalid decision")
	}
	final := capacity.HeadroomVector(base, decision.Ratio, headroom)
	plan := model.FinalCapacityPlan{
		Vector:                 final,
		Reward:                 capacity.Reward(base, final, micro, node.TargetP95LatencyMS),
		AppliedSafetyOverrides: []string{fmt.Sprintf("policy-headroom-%.3f", decision.Ratio*headroom)},
		PolicyNote: fmt.Sprintf("%s/%s ratio=%.2f headroom=%.3f",
			info.Name, info.Version, decision.Ratio, decision.Ratio*headroom),
		Valid: true,
	}

	type result struct {
		Base       model.ResourceVector `json:"base"`
		Final      model.ResourceVector `json:"final"`
		Reward     float64              `json:"reward"`
		Overrides  []string             `json:"safety_overrides"`
		PolicyNote string               `json:"policy_note"`
	}
	b, err := json.MarshalIndent(result{
		Base: base, Final: plan.Vector, Reward: plan.Reward,
		Overrides: plan.AppliedSafetyOverrides, PolicyNote: plan.PolicyNote,
	}, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	return nil
}
