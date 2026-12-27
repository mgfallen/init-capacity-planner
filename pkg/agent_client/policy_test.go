package agent_client

import (
	"context"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestLocalPolicy_Decide(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 64, RAMMB: 65536, DiskGB: 1000, DiskIOPS: 10000}
	tests := []struct {
		name      string
		metrics   model.TestMetrics
		wantRatio float64
	}{
		{name: "ok", metrics: model.TestMetrics{P95LatencyMs: 40}},
		{name: "sla violation", metrics: model.TestMetrics{P95LatencyMs: 500, ErrorsPct: 8}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			decision, err := LocalPolicy{}.Decide(context.Background(), State{}, base, tt.metrics, 100, 55)
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if !decision.Valid || decision.Ratio != tt.wantRatio {
				t.Fatalf("unexpected decision: %+v", decision)
			}
		})
	}
}

func TestLocalPolicy_Info(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		wantSchema string
		wantReady  bool
	}{
		{name: "ok", wantSchema: "v1", wantReady: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			info, err := LocalPolicy{}.Info(context.Background())
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if info.StateSchema != tt.wantSchema || info.Ready != tt.wantReady {
				t.Fatalf("unexpected info: %+v", info)
			}
		})
	}
}

func TestApplySafety(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{
		VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 1000,
		DiskThroughputMBs: 100, WALRateMBs: 5,
	}
	tests := []struct {
		name          string
		final         model.ResourceVector
		wantOverrides bool
		want          model.ResourceVector
	}{
		{
			name:          "greedy vector is floored",
			final:         model.ResourceVector{VCPU: 2, RAMMB: 256, DiskGB: 20, DiskIOPS: 100, DiskThroughputMBs: 10, WALRateMBs: 1},
			wantOverrides: true,
			want:          base,
		},
		{
			name:  "larger vector passes through",
			final: model.ResourceVector{VCPU: 12, RAMMB: 4096, DiskGB: 200, DiskIOPS: 2000, DiskThroughputMBs: 200, WALRateMBs: 10},
			want:  model.ResourceVector{VCPU: 12, RAMMB: 4096, DiskGB: 200, DiskIOPS: 2000, DiskThroughputMBs: 200, WALRateMBs: 10},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			overrides, got := applySafety(base, tt.final)
			if (len(overrides) > 0) != tt.wantOverrides {
				t.Fatalf("overrides = %v", overrides)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestComputeReward(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 10, RAMMB: 2048, DiskIOPS: 1000}
	tests := []struct {
		name    string
		metrics model.TestMetrics
		want    float64
	}{
		{name: "ok", metrics: model.TestMetrics{P95LatencyMs: 40}, want: 10},
		{name: "sla violation", metrics: model.TestMetrics{P95LatencyMs: 500}, want: -5},
		{name: "errors", metrics: model.TestMetrics{P95LatencyMs: 40, ErrorsPct: 8}, want: -40},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ComputeReward(base, base, tt.metrics, 100); got != tt.want {
				t.Fatalf("reward = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSafeFloor(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 10, RAMMB: 2048}
	tests := []struct {
		name  string
		final model.ResourceVector
		want  model.ResourceVector
	}{
		{name: "passthrough", final: model.ResourceVector{VCPU: 12, RAMMB: 4096}, want: model.ResourceVector{VCPU: 12, RAMMB: 4096}},
		{name: "raise", final: model.ResourceVector{VCPU: 2, RAMMB: 256}, want: base},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := model.SafeFloor(tt.final, base); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
