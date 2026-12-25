// Package bench — микро-бенчмарк вычислительно чистых этапов гибридной модели
// Initial Capacity Planning (без Docker). Служит для оценки накладных расходов
// модели и стабильности прогноза при большом числе прогонов.
// Запуск: go test -bench=. -benchmem ./internal/bench
package bench

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/eval"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// benchmarkSpec — стабильная входная спецификация примера (шардированный кластер).
func benchmarkSpec() config.RawSpec {
	return config.RawSpec{
		InfrastructureConstraints: config.InfrastructureConstraints{
			TargetP95LatencyMS: 100,
		},
		WorkloadCharacteristics: config.WorkloadCharacteristics{
			PeakQPS:                 10000,
			ReadWriteRatio:          "80:20",
			ZipfAlpha:               0.9,
			AvgTransactionDurationMS: 15,
			QueryComplexityMix: config.QueryComplexityMix{
				PointSelectsPercent: 70, RangeScansPercent: 20, ComplexJoinsPercent: 10,
			},
		},
		SchemaAndGrowth: config.SchemaAndGrowth{
			DailyNewRecords: 5000000, RetentionDays: 365, AvgRowRawBytes: 512,
			IndexesPerTable: 3, TOASTUsagePercent: 15,
		},
		PartitioningStrategy: config.PartitioningStrategy{
			Enabled: true, TotalPartitionsCount: 52, ActivePartitionsCount: 4, PruningEfficiency: 0.85,
		},
		ReplicationAndHA: config.ReplicationAndHA{ReplicationFactor: 3},
		MVCCAndConcurrency: config.MVCCAndConcurrency{
			AvgTransactionDurationMS: 15, ActiveClientConnections: 2000, TargetDeadTupleRatio: 0.15,
		},
		Sharding: config.ShardingConfig{
			Enabled: true, ShardCount: 8, Distribution: "hash", HotspotImbalance: 0.20,
			CoordinatorOverheadPercent: 5,
		},
		Planning: config.PlanningConfig{
			HorizonMonths: 24, QPSGrowthPercentPerYear: 30, DataGrowthPercentPerYear: 40,
			ConfidenceLevel: 0.90, UncertaintyCV: 0.10,
		},
	}
}

func BenchmarkPipeline(b *testing.B) {
	raw := benchmarkSpec()
	prepared, err := config.Normalize(raw)
	if err != nil {
		b.Fatal(err)
	}
	future := planner.Project(prepared)
	nodeFuture := config.PerShard(future)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		baseNode := analyzer.Analyze(nodeFuture)
		dp := transformer.Downscale(nodeFuture, baseNode, 0)
		micro := model.TestMetrics{
			P95LatencyMs: nodeFuture.TargetP95LatencyMS * 0.8,
			QPS:          float64(dp.MicroQPS),
		}
		up := transformer.Upscale(baseNode, nodeFuture, micro, dp)
		_, hi := planner.ConfidenceVector(baseNode, prepared.UncertaintyCV, prepared.ConfidenceLevel)
		rec := model.SafeFloor(hi, baseNode)
		model.SafeFloor(rec, analyzer.Analyze(config.PerShard(prepared)))
		cluster := config.ClusterResources(rec, nodeFuture)
		eval.OPFVector(cluster, rec)
		eval.RUIOfVector(60, 50, 0, eval.DefaultWeights())
		_ = up
	}
}

func BenchmarkNormalize(b *testing.B) {
	raw := benchmarkSpec()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := config.Normalize(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAnalyze(b *testing.B) {
	prepared, _ := config.Normalize(benchmarkSpec())
	node := config.PerShard(planner.Project(prepared))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		analyzer.Analyze(node)
	}
}

func BenchmarkUpscale(b *testing.B) {
	prepared, _ := config.Normalize(benchmarkSpec())
	base := analyzer.Analyze(config.PerShard(planner.Project(prepared)))
	dp := transformer.Downscale(config.PerShard(planner.Project(prepared)), base, 0)
	micro := model.TestMetrics{P95LatencyMs: 80, QPS: float64(dp.MicroQPS)}
	nSpec := config.PerShard(planner.Project(prepared))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		transformer.Upscale(base, nSpec, micro, dp)
	}
}
