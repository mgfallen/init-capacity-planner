package env

import (
	"math"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/rl"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

func testSpec() config.PreparedSpec {
	return config.PreparedSpec{
		PeakQPS:                  10000,
		WriteRatio:               0.2,
		ReadRatio:                0.8,
		WriteQPS:                 2000,
		ReadQPS:                  8000,
		AvgTransactionDurationMS: 15,
		QueryMix:                 [3]float64{0.7, 0.2, 0.1},
		WALRateMBs:               4.0,
		TotalDataSizeGB:          3000,
		WorkingSetGB:             10.8,
		TargetP95LatencyMS:       100,
		HorizonMonths:            24,
		QPSGrowthPercentPerYear:  30,
		DataGrowthPercentPerYear: 40,
		ShardCount:               8,
	}
}

func testMicro() model.TestMetrics {
	return model.TestMetrics{
		P95LatencyMs:    80,
		MeanLatencyMs:   50,
		CPUUtilPercent:  55,
		RAMUsagePercent: 60,
		CacheHitRatio:   0.9,
		QPS:             1754,
		TxThroughput:    1754,
	}
}

func TestEmpiricalCV(t *testing.T) {
	if got := EmpiricalCV([]float64{5, 5, 5, 5}); got != 0 {
		t.Fatalf("constant slice -> cv %v, want 0", got)
	}
	got := EmpiricalCV([]float64{1, 3})
	want := math.Sqrt(2.0) / 2.0 // std([1,3])=sqrt2, mean=2
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("cv %v, want %v", got, want)
	}
}

func TestOracleEnvRolloutHorizon(t *testing.T) {
	spec := testSpec()
	dp := transformer.DownscaleParams{ScaleFactor: 0.7, MicroDataGB: 2.2, MicroQPS: 1754,
		MicroConnections: 8, MicroBufferMB: 4797}
	ev := NewOracleEnv(spec, testMicro(), dp)

	tr, ret := rl.Rollout(ev, func(rl.State) rl.Action { return 0 }, spec.HorizonMonths, 0.99)
	if len(tr) != spec.HorizonMonths {
		t.Fatalf("transitions = %d, want %d", len(tr), spec.HorizonMonths)
	}
	if !tr[len(tr)-1].Done {
		t.Fatalf("last transition must be done")
	}
	for i := range tr {
		if math.IsNaN(tr[i].Reward) || math.IsInf(tr[i].Reward, 0) {
			t.Fatalf("transition %d has non-finite reward %v", i, tr[i].Reward)
		}
	}
	if math.IsNaN(ret) || math.IsInf(ret, 0) {
		t.Fatalf("non-finite episode return %v", ret)
	}
}

func TestOracleEnvGrowthIncreases(t *testing.T) {
	spec := testSpec()
	dp := transformer.DownscaleParams{ScaleFactor: 0.7, MicroDataGB: 2.2, MicroQPS: 1754,
		MicroConnections: 8, MicroBufferMB: 4797}
	ev := NewOracleEnv(spec, testMicro(), dp)
	tr, _ := rl.Rollout(ev, func(rl.State) rl.Action { return 2 }, 12, 0.99)
	first, last := tr[0].State.GrowthIdx, tr[len(tr)-1].State.GrowthIdx
	if last <= first {
		t.Fatalf("growth_idx не растёт по эпизоду: %v -> %v", first, last)
	}
}

func TestCollectDatasetReturnsRows(t *testing.T) {
	spec := testSpec()
	dp := transformer.DownscaleParams{ScaleFactor: 0.7, MicroDataGB: 2.2, MicroQPS: 1754,
		MicroConnections: 8, MicroBufferMB: 4797}
	ev := NewOracleEnv(spec, testMicro(), dp)
	ds := rl.CollectDataset([]rl.Env{ev}, 2, 42)
	if len(ds.Transitions) < spec.HorizonMonths*2 {
		t.Fatalf("dataset transitions = %d, want >= %d", len(ds.Transitions), spec.HorizonMonths*2)
	}
}

func TestHorizonP95Length(t *testing.T) {
	spec := testSpec()
	dp := transformer.DownscaleParams{ScaleFactor: 0.7, MicroDataGB: 2.2, MicroQPS: 1754,
		MicroConnections: 8, MicroBufferMB: 4797}
	base := model.ResourceVector{VCPU: 48, RAMMB: 6933, DiskGB: 3487}
	seq := HorizonP95(spec, base, testMicro(), dp, 0)
	if len(seq) != spec.HorizonMonths {
		t.Fatalf("horizon p95 len = %d, want %d", len(seq), spec.HorizonMonths)
	}
}
