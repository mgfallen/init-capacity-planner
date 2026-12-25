// Загрузка профилей и синтез детерминированных микро-метрик для эксперимента.
package experiment

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// LoadCases строит набор Case для всех профилей в каталоге из реального
func LoadCases(dir string) ([]Case, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || (!strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")) {
			continue
		}
		path := filepath.Join(dir, name)
		raw, err := config.LoadFromFile(path)
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", name, err)
		}
		prepared, err := config.Normalize(raw)
		if err != nil {
			return nil, fmt.Errorf("normalize %s: %w", name, err)
		}
		// Горизонт и декомпозиция до уровня ноды/шарда (как в main.go).
		future := planner.Project(prepared)
		nodeFuture := config.PerShard(future)
		baseNode := analyzer.Analyze(nodeFuture)
		dp := transformer.Downscale(nodeFuture, baseNode, 0)

		cases = append(cases, Case{
			Name:        strings.TrimSuffix(name, filepath.Ext(name)),
			Profile:     name,
			Spec:        nodeFuture,
			Dp:          dp,
			Micro:       synthMicro(baseNode, nodeFuture, dp),
			BaseNode:    baseNode,
			ClusterSpec: nodeFuture,
		})
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no YAML profiles found in %s", dir)
	}
	return cases, nil
}

// synthMicro — детерминированная модельная телеметрия микро-теста, различная
// между профилями, чтобы варианты проекции честно различались.
func synthMicro(base model.ResourceVector, ps config.PreparedSpec, dp transformer.DownscaleParams) model.TestMetrics {
	microVCPU := int64(math.Ceil(math.Max(1, float64(base.VCPU)*dp.ScaleFactor)))
	loadPerCore := float64(dp.MicroQPS) / float64(microVCPU)
	// Утилизация, производная от offered load (ресурсоёмкость ~1500 tps/ядро),
	// насыщаем на 92%, чтобы M/G/1 видел разную нагрузку профилей.
	util := 100.0 * math.Min(0.92, loadPerCore/1500.0)
	if util < 5 {
		util = 5
	}
	// Базовое время обслуживания и хвост задержки растут с «масштабностью» ядра.
	mean := 1.2 + 2.0*math.Min(1, float64(base.VCPU)/32)
	f95 := 1.6 + 0.9*math.Min(1, util/100)
	return model.TestMetrics{
		P95LatencyMs:    mean * f95,
		MeanLatencyMs:   mean,
		CPUUtilPercent:  util,
		RAMUsagePercent: 60,
		CacheHitRatio:   0, // вычисляется внутри варианта проекции (своё k)
		QPS:             float64(dp.MicroQPS),
		TxThroughput:    float64(dp.MicroQPS),
	}
}
