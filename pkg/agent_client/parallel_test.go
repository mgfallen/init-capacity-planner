package agent_client

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// TestApplySafetyTable — табличный параллельный тест Safety Overrides (Блок 7).
func TestApplySafetyTable(t *testing.T) {
	base := model.ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 1000, DiskThroughputMBs: 100, WALRateMBs: 5}

	type expect struct {
		all  bool // полностью поднят до базы
		part bool // частично поднят (некоторые компоненты считаются с базой)
		none bool // коррекции не требуется
	}
	cases := []struct {
		name   string
		final  model.ResourceVector
		exp    expect
	}{
		{
			name:  "fully_greedy_all_floored",
			final: model.ResourceVector{VCPU: 2, RAMMB: 128, DiskGB: 10, DiskIOPS: 50, DiskThroughputMBs: 5, WALRateMBs: 1},
			exp:   expect{all: true},
		},
		{
			name:  "partially_below",
			final: model.ResourceVector{VCPU: 8, RAMMB: 4096, DiskGB: 120, DiskIOPS: 800, DiskThroughputMBs: 150, WALRateMBs: 6},
			exp:   expect{part: true},
		},
		{
			name:  "all_above_no_correction",
			final: model.ResourceVector{VCPU: 12, RAMMB: 4096, DiskGB: 150, DiskIOPS: 1200, DiskThroughputMBs: 200, WALRateMBs: 7},
			exp:   expect{none: true},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			overrides, floored := applySafety(base, tc.final)

			// Инвариант: ни один компонент не может быть ниже базы.
			if floored.VCPU < base.VCPU || floored.RAMMB < base.RAMMB ||
				floored.DiskGB < base.DiskGB || floored.DiskIOPS < base.DiskIOPS ||
				floored.DiskThroughputMBs < base.DiskThroughputMBs {
				t.Fatalf("final vector below base after safety: %+v", floored)
			}

			switch {
			case tc.exp.all:
				if floored != base {
					t.Fatalf("expected full floor to base, got %+v", floored)
				}
				if len(overrides) == 0 {
					t.Fatal("expected safety override records")
				}
			case tc.exp.part:
				if floored == base {
					t.Fatalf("expected partial floor (not full) to base: %+v", floored)
				}
				if floored == tc.final {
					t.Fatalf("expected some components to be raised: %+v", floored)
				}
				if len(overrides) == 0 {
					t.Fatal("expected override records for raised components")
				}
			case tc.exp.none:
				if floored != tc.final || len(overrides) != 0 {
					t.Fatalf("expected no correction, got %+v overrides=%v", floored, overrides)
				}
			}
		})
	}
}

// TestValueFunctionMonotonicityTable — табличный параллельный тест свойств
// функции награды: нарушение SLA снижает награду, избыточность — тоже.
func TestValueFunctionMonotonicityTable(t *testing.T) {
	base := model.ResourceVector{VCPU: 10, RAMMB: 2048, DiskIOPS: 1000}

	cases := []struct {
		name    string
		a, b    model.TestMetrics // a должна иметь награду >= b
		inv     bool              // true — наоборот
	}{
		{
			name: "sla_violation_penalized",
			a:    model.TestMetrics{P95LatencyMs: 40, ErrorsPct: 0},
			b:    model.TestMetrics{P95LatencyMs: 500, ErrorsPct: 8},
		},
		{
			name: "higher_errors_penalized",
			a:    model.TestMetrics{ErrorsPct: 0},
			b:    model.TestMetrics{ErrorsPct: 6},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ra := ComputeReward(base, base, tc.a, 100)
			rb := ComputeReward(base, base, tc.b, 100)
			if tc.inv {
				if ra <= rb {
					t.Fatalf("expected ra < rb, got ra=%v rb=%v", ra, rb)
				}
				return
			}
			if ra < rb {
				t.Fatalf("expected ra >= rb, got ra=%v rb=%v", ra, rb)
			}
		})
	}
}
