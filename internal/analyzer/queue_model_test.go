package analyzer

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestAnalyzeProducesPositiveLowerBound(t *testing.T) {
	raw := config.RawSpec{
		InfrastructureConstraints: config.InfrastructureConstraints{TargetP95LatencyMS: 100},
		WorkloadCharacteristics: config.WorkloadCharacteristics{
			PeakQPS: 10000, ReadWriteRatio: "80:20", ZipfAlpha: 0.9,
			AvgTransactionDurationMS: 15,
			QueryComplexityMix: config.QueryComplexityMix{
				PointSelectsPercent: 70, RangeScansPercent: 20, ComplexJoinsPercent: 10,
			},
		},
		SchemaAndGrowth: config.SchemaAndGrowth{
			DailyNewRecords: 5_000_000, RetentionDays: 365, AvgRowRawBytes: 512,
			IndexesPerTable: 3, TOASTUsagePercent: 15,
		},
		ReplicationAndHA: config.ReplicationAndHA{ReplicationFactor: 3, ReplicationMode: "asynchronous"},
		MVCCAndConcurrency: config.MVCCAndConcurrency{
			ActiveClientConnections: 2000, TargetDeadTupleRatio: 0.15,
		},
	}
	ps, err := config.Normalize(raw)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	v := Analyze(ps)
	if v.VCPU <= 0 || v.RAMMB <= 0 || v.DiskGB <= 0 || v.DiskIOPS <= 0 {
		t.Fatalf("all resource components must be positive: %+v", v)
	}
}

func TestAnalyzeMonotonicInQPS(t *testing.T) {
	low := analyzeForQPS(t, 1000)
	high := analyzeForQPS(t, 20000)
	if low.VCPU >= high.VCPU {
		t.Fatalf("vCPU should grow with QPS: low=%d high=%d", low.VCPU, high.VCPU)
	}
	if low.DiskIOPS >= high.DiskIOPS {
		t.Fatalf("IOPS should grow with QPS: low=%d high=%d", low.DiskIOPS, high.DiskIOPS)
	}
}

func TestAnalyzeRAMGrowsWithConnections(t *testing.T) {
	ps := testedSpec(t, 10000)
	ps.ActiveConnections = 700
	base := Analyze(ps)
	ps.ActiveConnections = 5000
	v := Analyze(ps)
	if v.RAMMB <= base.RAMMB {
		t.Fatalf("RAM must grow with connections: base=%d -> %d", base.RAMMB, v.RAMMB)
	}
	want := base.RAMMB + 4300*int64(config.GetModelParams().ConnRAMMB)
	if v.RAMMB != want {
		t.Fatalf("RAM delta wrong: got %d, want %d", v.RAMMB, want)
	}
}

func testedSpec(t *testing.T, qps int) config.PreparedSpec {
	t.Helper()
	in := config.RawSpec{
		WorkloadCharacteristics: config.WorkloadCharacteristics{
			PeakQPS: qps, ReadWriteRatio: "50:50", ZipfAlpha: 1.1,
			AvgTransactionDurationMS: 5,
		},
		SchemaAndGrowth: config.SchemaAndGrowth{DailyNewRecords: 100_000, RetentionDays: 30, AvgRowRawBytes: 256},
	}
	ps, err := config.Normalize(in)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return ps
}

func analyzeForQPS(t *testing.T, qps int) model.ResourceVector {
	return Analyze(testedSpec(t, qps))
}
