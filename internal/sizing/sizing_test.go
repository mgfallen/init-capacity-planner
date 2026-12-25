package sizing

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/model"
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

// nodeSpec — спецификация уровня одного шарда (как в конвейере PerShard).
func nodeSpec() config.PreparedSpec {
	return config.PerShard(testSpec())
}

func TestSLAVCPUAboveSafetyFloor(t *testing.T) {
	ps := nodeSpec()
	base := analyzer.Analyze(ps)
	dp := transformer.Downscale(ps, base, 0)
	m, ok := SLAVCPU(ps, testMicro(), dp, 250, 128)
	if !ok {
		t.Fatalf("SLA не достигнут даже на 128 ядрах")
	}
	if m < base.VCPU {
		t.Fatalf("SLAVCPU=%d < analyzer base=%d (Safety Floor нарушен)", m, base.VCPU)
	}
}

func TestSLAVCPUHonorsTarget(t *testing.T) {
	ps := nodeSpec()
	base := analyzer.Analyze(ps)
	dp := transformer.Downscale(ps, base, 0)
	m, ok := SLAVCPU(ps, testMicro(), dp, 250, 128)
	if !ok {
		t.Fatal("not reached")
	}
	p := experiment.OracleProjectAt(testMicro(), base, ps, dp, m)
	if p.ProdP95LatencyMs > 250 {
		t.Fatalf("на рекомендованном m=%d предсказанный P95=%.1f > target", m, p.ProdP95LatencyMs)
	}
}

func TestSLAVCPUTightTargetNeedsMoreCores(t *testing.T) {
	ps := nodeSpec()
	base := analyzer.Analyze(ps)
	dp := transformer.Downscale(ps, base, 0)
	mLax, okLax := SLAVCPU(ps, testMicro(), dp, 400, 256)
	mTight, okTight := SLAVCPU(ps, testMicro(), dp, 180, 256)
	if !okLax || !okTight {
		t.Fatalf("не достигли: lax=%v tight=%v", okLax, okTight)
	}
	if mTight < mLax {
		t.Fatalf("жёстче target (180<400) дал меньше ядер: %d < %d", mTight, mLax)
	}
}

func TestSLAVCPUMoreCoresLessP95(t *testing.T) {
	ps := nodeSpec()
	base := analyzer.Analyze(ps)
	dp := transformer.Downscale(ps, base, 0)
	prev := 0.0
	for m := base.VCPU; m <= base.VCPU+8; m++ {
		b := base
		b.VCPU = m
		p := transformer.Project(testMicro(), b, ps, dp, transformer.V3Combined())
		if prev > 0 && p.ProdP95LatencyMs > prev+1e-6 {
			t.Fatalf("рост ядер m=%d повысил P95: %.1f -> %.1f", m, prev, p.ProdP95LatencyMs)
		}
		prev = p.ProdP95LatencyMs
	}
}
