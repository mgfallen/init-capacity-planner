package agent_client

import (
	"context"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestLocalPolicyReturnsBaseWithSafety(t *testing.T) {
	base := model.ResourceVector{VCPU: 64, RAMMB: 65536, DiskGB: 1000, DiskIOPS: 10000}
	lp := LocalPolicy{}
	plan, err := lp.Adjust(context.Background(), base,
		model.TestMetrics{P95LatencyMs: 40, ErrorsPct: 0}, 100, 55)
	if err != nil {
		t.Fatalf("Adjust: %v", err)
	}
	if !plan.Valid {
		t.Fatal("plan must be valid")
	}
	if plan.Vector != base {
		t.Fatalf("local policy must not shrink below base: got %+v", plan.Vector)
	}
}

func TestApplySafetyFloorsEveryComponent(t *testing.T) {
	base := model.ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 1000, DiskThroughputMBs: 100, WALRateMBs: 5}
	// Агент «жадничает» — хочет сжать всё ниже базы.
	greedy := model.ResourceVector{VCPU: 2, RAMMB: 256, DiskGB: 20, DiskIOPS: 100, DiskThroughputMBs: 10, WALRateMBs: 1}
	overrides, floored := applySafety(base, greedy)
	if len(overrides) == 0 {
		t.Fatal("expected safety overrides to be triggered")
	}
	if floored != base {
		t.Fatalf("floor must raise greedy vector to base: got %+v", floored)
	}
}

func TestComputeRewardPenalizesSlaViolation(t *testing.T) {
	base := model.ResourceVector{VCPU: 10, RAMMB: 2048, DiskIOPS: 1000}
	ok := ComputeReward(base, base, model.TestMetrics{P95LatencyMs: 40, ErrorsPct: 0}, 100)
	bad := ComputeReward(base, base, model.TestMetrics{P95LatencyMs: 500, ErrorsPct: 8}, 100)
	if bad >= ok {
		t.Fatalf("SLA violation must reduce reward: ok=%v bad=%v", ok, bad)
	}
}

func TestSafeFloorPassthroughWhenNotNeeded(t *testing.T) {
	base := model.ResourceVector{VCPU: 10, RAMMB: 2048}
	final := model.ResourceVector{VCPU: 12, RAMMB: 4096}
	out := model.SafeFloor(final, base)
	if out != final {
		t.Fatalf("larger vector must pass through unchanged: %+v", out)
	}
}
