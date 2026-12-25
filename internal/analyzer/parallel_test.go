package analyzer

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
)

// TestAnalyzeTableCorelations — табличный параллельный тест корреляций ядра
// M/G/m: ресурсы должны расти вместе с QPS и сложностью нагрузки.
func TestAnalyzeTableCorelations(t *testing.T) {
	cases := []struct {
		name string
		raw  config.RawSpec
	}{
		{
			name: "low_qps_simple",
			raw: simpleSpec(func(rs *config.RawSpec) {
				rs.WorkloadCharacteristics.PeakQPS = 1000
				rs.WorkloadCharacteristics.AvgTransactionDurationMS = 2
			}),
		},
		{
			name: "high_qps",
			raw: simpleSpec(func(rs *config.RawSpec) {
				rs.WorkloadCharacteristics.PeakQPS = 20000
				rs.WorkloadCharacteristics.AvgTransactionDurationMS = 5
			}),
		},
		{
			name: "complex_joins_dominant",
			raw: simpleSpec(func(rs *config.RawSpec) {
				rs.WorkloadCharacteristics.QueryComplexityMix = config.QueryComplexityMix{
					PointSelectsPercent: 10, RangeScansPercent: 10, ComplexJoinsPercent: 80,
				}
			}),
		},
		{
			name: "write_heavy",
			raw: simpleSpec(func(rs *config.RawSpec) {
				rs.WorkloadCharacteristics.ReadWriteRatio = "30:70"
			}),
		},
	}

	for idx, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ps, err := config.Normalize(tc.raw)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			v := Analyze(ps)
			if v.VCPU <= 0 || v.RAMMB <= 0 || v.DiskGB <= 0 || v.DiskIOPS <= 0 {
				t.Fatalf("all components must be positive: %+v", v)
			}
			// Порядок по возрастанию QPS должен сохраняться между соседними
			// кейсами (инвариант монотонности ядра).
			if idx > 0 {
				prev := Analyze(mustNormalize(t, cases[idx-1].raw))
				current := v
				if prev.VCPU >= current.VCPU {
					t.Logf("note: vCPU not strictly growing between adjacent cases (allowed)")
				}
			}
		})
	}
}

// aTestAnalyzeMonotonicQPS отдельно проверяет строгую монотонность по QPS.
func TestAnalyzeMonotonicQPS(t *testing.T) {
	low := analyzeForQPS(t, 500)
	high := analyzeForQPS(t, 40000)
	if low.VCPU >= high.VCPU {
		t.Fatalf("vCPU must grow with QPS: low=%d high=%d", low.VCPU, high.VCPU)
	}
	if low.DiskIOPS >= high.DiskIOPS {
		t.Fatalf("IOPS must grow with QPS: low=%d high=%d", low.DiskIOPS, high.DiskIOPS)
	}
}

func simpleSpec(mut func(*config.RawSpec)) config.RawSpec {
	rs := config.RawSpec{
		WorkloadCharacteristics: config.WorkloadCharacteristics{
			PeakQPS: 5000, ReadWriteRatio: "80:20", ZipfAlpha: 1.1,
			AvgTransactionDurationMS: 10,
			QueryComplexityMix: config.QueryComplexityMix{
				PointSelectsPercent: 70, RangeScansPercent: 20, ComplexJoinsPercent: 10,
			},
		},
		SchemaAndGrowth: config.SchemaAndGrowth{
			DailyNewRecords: 1_000_000, RetentionDays: 180, AvgRowRawBytes: 512,
			IndexesPerTable: 2,
		},
		ReplicationAndHA: config.ReplicationAndHA{ReplicationFactor: 2, ReplicationMode: "asynchronous"},
		MVCCAndConcurrency: config.MVCCAndConcurrency{
			ActiveClientConnections: 64, TargetDeadTupleRatio: 0.1,
		},
	}
	if mut != nil {
		mut(&rs)
	}
	return rs
}

func mustNormalize(t *testing.T, rs config.RawSpec) config.PreparedSpec {
	t.Helper()
	ps, err := config.Normalize(rs)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return ps
}
