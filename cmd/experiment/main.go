// Драйвер эксперимента валидности upscaler/downscaler.
//
// Считает, насколько варианты проекции промышленного P95 (cache-only, M/G/1,
// USL, combined) «не дичь» и сохраняют порядок оценки 15 профилей относительно
// независимого цифрового двойника прода:
//   * ранговые корреляции по P95 и по ресурсам (Kendall tau-b, Spearman rho);
//   * калибровку (MAPE P95) против двойника;
//   * SLA-точность/агрегатную метрику против двойника;
//   * инварианты монотонности (рост нагрузки/кэша не должен ухудшать P95).
//
// Использование:
//   go run ./cmd/experiment [-dir examples/profiles] [-out experiments/validity_results.json]
//   go run ./cmd/experiment -live experiments/live_scale.tsv   # масштабная инвариантность
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

var (
	dir     = flag.String("dir", "examples/profiles", "каталог профилей YAML")
	out     = flag.String("out", "", "путь JSON-вывода (пусто = не писать)")
	liveTsv = flag.String("live", "", "TSV живых замеров для масштабной инвариантности")
)

// projOf связывает имя варианта с проектором (замыкание коэффициентов).
func projOf(p transformer.Params) experiment.Projector {
	return func(c experiment.Case) transformer.Projection {
		return transformer.Project(c.Micro, c.BaseNode, c.Spec, c.Dp, p)
	}
}

// casesJSON — структура вывода для JSON (экспортируемые поля не требуются).
type output struct {
	Note      string                      `json:"note"`
	Oracle    oracleMeta                  `json:"oracle"`
	Scorecard experiment.Scorecard        `json:"scorecard"`
	Best      string                      `json:"best_variant"`
	Profiles  []profileOut                `json:"profiles"`
}

type oracleMeta struct {
	Desc string `json:"description"`
}

type profileOut struct {
	Name    string             `json:"name"`
	Target  float64            `json:"target_p95_ms"`
	OralP95 float64            `json:"oracle_p95_ms"`
	P95     map[string]float64 `json:"variant_p95_ms"`
}

func main() {
	flag.Parse()

	if *liveTsv != "" {
		runLive(*liveTsv)
		return
	}

	cases, err := experiment.LoadCases(*dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "experiment: %v\n", err)
		os.Exit(1)
	}

	variants := map[string]experiment.Projector{
		"v0_cache":   projOf(transformer.V0CacheOnly()),
		"v1_mg1":     projOf(transformer.V1MG1()),
		"v2_usl":     projOf(transformer.V2USL()),
		"v3_combined": projOf(transformer.V3Combined()),
	}

	truth := make([]transformer.Projection, len(cases))
	for i := range cases {
		truth[i] = experiment.Oracle(cases[i].Micro, cases[i].BaseNode, cases[i].Spec, cases[i].Dp)
	}

	sc := experiment.BuildScorecard(cases, variants, truth)

	printTable("VAL", sc)
	fmt.Printf("\nЛучший вариант по агрегату Composite: %s\n", sc.BestName())
	fmt.Println("Оракул (цифровой двойник): независимые коэффициенты CacheK=1.2, Cv2=1.2,")
	fmt.Println("  USL(σ=0.02,κ=0.00015), MissPenalty=5ms. НЕ совпадает ни с одним вариантом.")
	fmt.Println("Рамка: холодный старт не даёт абсолютной истины; валидируется порядок/калибровка.")

	// JSON-вывод.
	o := output{
		Note:      "scorecard валидности upscaler-вариантов относительно цифрового двойника",
		Oracle:    oracleMeta{Desc: "независимые коэффициенты CacheK=1.2 Cv2=1.2 USL(0.02,0.00015) penalty=5ms"},
		Scorecard: sc,
		Best:      sc.BestName(),
		Profiles:  make([]profileOut, 0, len(cases)),
	}
	for _, c := range cases {
		co := profileOut{Name: c.Name, Target: c.Spec.TargetP95LatencyMS, P95: map[string]float64{}}
		co.OralP95 = experiment.Oracle(c.Micro, c.BaseNode, c.Spec, c.Dp).ProdP95LatencyMs
		for name, proj := range variants {
			co.P95[name] = proj(c).ProdP95LatencyMs
		}
		o.Profiles = append(o.Profiles, co)
	}

	data, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "json: %v\n", err)
		os.Exit(1)
	}
	dst := *out
	if dst == "" {
		dst = "experiments/validity_results.json"
	}
	if err := writeFile(dst, data); err != nil {
		fmt.Fprintf(os.Stderr, "write: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("\nсохранено: %s\n", dst)
}

func printTable(tag string, sc experiment.Scorecard) {
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "%s\tKτ(p95)\tSp(p95)\tKτ(res)\tSp(res)\tMAPE%%\tSLA-acc\tSLA-F1\tload↑\tcache↑\tneg\tComposite\n", tag)
	for _, v := range sc.Variants {
		fmt.Fprintf(w, "%s\t%.3f\t%.3f\t%.3f\t%.3f\t%.1f\t%.2f\t%.2f\t%d\t%d\t%d\t%.3f\n",
			v.Name, v.KendallP95, v.SpearmanP95, v.KendallRes, v.SpearmanRes,
			v.MAPEPct, v.SLAAccuracy, v.SLAF1, v.LoadUp, v.CacheUp, v.NegP95, v.Composite)
	}
	w.Flush()
}

func runLive(path string) {
	rows, err := experiment.LoadLiveTSV(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "live: %v\n", err)
		os.Exit(1)
	}
	stats := experiment.ScaleStats(rows)
	cr, err := experiment.CrossScaleRank(rows)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rank: %v\n", err)
	} else {
		fmt.Printf("Cross-scale P95 rank stability (Kendall tau-b, min vs max scale): %.3f\n", cr)
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "profile\tscales\tP95 CV\tTPS/core CV")
	for _, s := range stats {
		fmt.Fprintf(w, "%s\t%d\t%.3f\t%.3f\n", s.Profile, s.Scales, s.P95CV, s.TPSPerCoreCV)
	}
	w.Flush()
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(dirOf(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[:i]
		}
	}
	return "."
}
