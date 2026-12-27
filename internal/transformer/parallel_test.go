package transformer

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// TestUpscaleCacheDegradationTable — табличный параллельный тест деградации
// Cache Hit Ratio при обратном проецировании (Блок 6): при росте рабочего
// набора доля попаданий падает, что добавляет задержку P95.
func TestUpscaleCacheDegradationTable(t *testing.T) {
	cases := []struct {
		name         string
		workingSetGB float64
		prodRAMMB    int64
		targetMS     float64
		wantSlaMet   bool
	}{
		{name: "big_growth_and_lax_budget", workingSetGB: 500, prodRAMMB: 32768, targetMS: 100, wantSlaMet: true},
		{name: "modest_growth_comfortable", workingSetGB: 120, prodRAMMB: 32768, targetMS: 100, wantSlaMet: true},
		{name: "tight_latency_budget_violates_sla", workingSetGB: 500, prodRAMMB: 32768, targetMS: 20, wantSlaMet: false},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ps := config.PreparedSpec{WorkingSetGB: tc.workingSetGB, TargetP95LatencyMS: tc.targetMS}
			base := model.ResourceVector{RAMMB: tc.prodRAMMB}
			dp := DownscaleParams{MicroDataGB: 2.2, MicroBufferMB: 3796}
			micro := model.TestMetrics{P95LatencyMs: 20, CacheHitRatio: 0.95}

			up := Upscale(base, ps, micro, dp)

			// При росте рабочего набора относительно микро-теста hit деградирует.
			if up.ProdCacheHitRatio >= up.MicroCacheHitRatio {
				t.Errorf("expected cache hit degradation: prod=%v micro=%v",
					up.ProdCacheHitRatio, up.MicroCacheHitRatio)
			}
			// Дополнительные промахи добавляют задержку.
			if up.ProdP95LatencyMs <= micro.P95LatencyMs {
				t.Errorf("expected prod P95 (%v) > micro P95 (%v)", up.ProdP95LatencyMs, micro.P95LatencyMs)
			}
			if up.ProdCacheHitRatio <= 0 || up.ProdCacheHitRatio >= 1 {
				t.Errorf("prod cache hit out of range (0,1): %v", up.ProdCacheHitRatio)
			}
			if up.ProdSlaMet != tc.wantSlaMet {
				t.Errorf("ProdSlaMet = %v, want %v (P95=%v slack=%v)",
					up.ProdSlaMet, tc.wantSlaMet, up.ProdP95LatencyMs, up.ProdSlaSlackMS)
			}
		})
	}
}

// TestCalibrateClientsTable — клиенты pgbench ограничены оценкой Литтла.
func TestCalibrateClientsTable(t *testing.T) {
	cases := []struct {
		name     string
		limit    int
		qps      int64
		targetMS float64
		want     int
	}{
		{name: "one_shard_target", limit: 300, qps: 1602, targetMS: 100, want: 193},
		{name: "low_qps_floor", limit: 300, qps: 5, targetMS: 100, want: 8},
		{name: "limit_wins", limit: 8, qps: 10000, targetMS: 100, want: 8},
		{name: "default_target", limit: 100, qps: 100, targetMS: 0, want: 12},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := calibrateClients(tc.limit, tc.qps, tc.targetMS); got != tc.want {
				t.Fatalf("calibrateClients(%d, %d, %v) = %d, want %d",
					tc.limit, tc.qps, tc.targetMS, got, tc.want)
			}
		})
	}
}

// TestDownscaleBoundsTable — табличный параллельный тест границ сжатия (Блок 4).
func TestDownscaleBoundsTable(t *testing.T) {
	cases := []struct {
		name         string
		workingSetGB float64
		activeConns  int
	}{
		{name: "large_ws_constrains", workingSetGB: 500, activeConns: 2000},
		{name: "small_ws_no_constraint", workingSetGB: 1, activeConns: 64},
		{name: "zero_conns_default", workingSetGB: 100, activeConns: 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ps := config.PreparedSpec{
				PeakQPS: 10000, WorkingSetGB: tc.workingSetGB, ActiveConnections: tc.activeConns,
			}
			base := model.ResourceVector{VCPU: 64, RAMMB: 65536}
			dp := Downscale(ps, base, 4096)
			if dp.ScaleFactor <= 0 || dp.ScaleFactor > 1 {
				t.Fatalf("scale factor out of (0,1]: %v", dp.ScaleFactor)
			}
			if dp.MicroQPS <= 0 || dp.MicroConnections <= 0 || dp.MicroBufferMB <= 0 {
				t.Fatalf("micro params must be positive: %+v", dp)
			}
		})
	}
}
