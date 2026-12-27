package testbench

import (
	"context"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/env"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/telemetry"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// RunMicroTest выполняет один микро-прогон на стенде с активными
// ModelParams. Оставлено для CLI и обратной совместимости.
func RunMicroTest(ctx context.Context, dp transformer.DownscaleParams, cores int64) (model.TestMetrics, error) {
	return RunMicroTestWithParams(ctx, dp, cores, config.GetModelParams())
}

// RunMicroTestWithParams выполняет один микро-прогон с явными коэффициентами
// модели (в частности, P95TailFactor) — для конкурентного серверного пути.
func RunMicroTestWithParams(ctx context.Context, dp transformer.DownscaleParams,
	cores int64, p config.ModelParams) (model.TestMetrics, error) {
	metrics, err := RunMicroTestsWithParams(ctx, dp, cores, p, 1)
	if err != nil {
		return model.TestMetrics{}, err
	}
	return metrics[0], nil
}

// RunMicroTestsWithParams выполняет runs с дефолтными 30/180 секундами.
func RunMicroTestsWithParams(ctx context.Context, dp transformer.DownscaleParams,
	cores int64, p config.ModelParams, runs int) ([]model.TestMetrics, error) {
	return RunMicroTestsWithSettings(ctx, dp, cores, p, runs, defaultWarmupSeconds, defaultMeasureSeconds)
}

// RunMicroTestsWithSettings выполняет runs с явными warmup/measure секундами.
func RunMicroTestsWithSettings(ctx context.Context, dp transformer.DownscaleParams,
	cores int64, p config.ModelParams, runs, warmupSeconds, measureSeconds int) ([]model.TestMetrics, error) {
	runner := DockerRunner{Collector: telemetry.NewCgroupCollector()}
	results, err := runner.RunMany(ctx, Config{
		Image:           defaultPostgresImage,
		Database:        "capdb",
		Username:        "cap",
		Password:        "cap",
		Scale:           10,
		Clients:         dp.MicroConnections,
		Threads:         4,
		DurationSeconds: measureSeconds,
		WarmupSeconds:   warmupSeconds,
		Rate:            int(dp.MicroQPS), // per-shard target QPS; не весь кластер
		P95TailFactor:   p.P95TailFactor,
		Limits: telemetry.Limits{
			MemoryBytes: int64(dp.MicroDataGB * 1024 * 1024 * 1024),
			NanoCPUs:    cores * 1e9,
		},
	}, runs)
	if err != nil {
		return nil, err
	}
	metrics := make([]model.TestMetrics, 0, len(results))
	for _, result := range results {
		metrics = append(metrics, result.Metrics)
	}
	return metrics, nil
}

// RealProbe строит env.ProbeFunc для MicroEnv: повторные реальные микро-прогоны
// (runs штук) на фиксированных ядрах микро-контейнера, агрегирует P95 и
// CPU-утилизацию средними.
func RealProbe(ctx context.Context, runs int, microCPU int64) env.ProbeFunc {
	if runs < 1 {
		runs = 1
	}
	return func(spec config.PreparedSpec, base model.ResourceVector) (float64, float64, error) {
		dp := transformer.Downscale(spec, base, 0)
		var p95s, cpus []float64
		for i := 0; i < runs; i++ {
			mt, err := RunMicroTest(ctx, dp, microCPU)
			if err != nil {
				return 0, 0, err
			}
			p95s = append(p95s, mt.P95LatencyMs)
			cpus = append(cpus, mt.CPUUtilPercent/100.0)
		}
		return env.Mean(p95s), env.Mean(cpus), nil
	}
}
