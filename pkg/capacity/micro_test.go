package capacity

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestAggregateMicro(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		samples []model.TestMetrics
		want    model.TestMetrics
	}{
		{name: "empty"},
		{
			name: "average",
			samples: []model.TestMetrics{
				{P95LatencyMs: 10, QPS: 100, P95Samples: 5},
				{P95LatencyMs: 20, QPS: 300, P95Samples: 7, P95Estimated: true},
			},
			want: model.TestMetrics{
				P95LatencyMs: 15, QPS: 200, P95Samples: 12, P95Estimated: true,
			},
		},
		{
			name:    "cache source",
			samples: []model.TestMetrics{{CacheHitSource: "measured"}},
			want:    model.TestMetrics{CacheHitSource: "measured"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := AggregateMicro(tt.samples); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
