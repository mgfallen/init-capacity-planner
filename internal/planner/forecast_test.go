package planner

import (
	"math"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
)

func TestNominalQuantileTable(t *testing.T) {
	cases := []struct {
		name string
		p    float64
		want float64 // эталон квантиля стандартного нормального
	}{
		{"median", 0.5, 0.0},
		{"z90_two_sided_upper", 0.95, 1.644853627},
		{"z95_two_sided_upper", 0.975, 1.959963985},
		{"z99_two_sided_upper", 0.995, 2.575829304},
		{"lower_domain", 0.05, -1.644853627},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := NominalQuantile(tc.p)
			if math.Abs(got-tc.want) > 1e-3 {
				t.Fatalf("NominalQuantile(%v) = %v, want ~%v", tc.p, got, tc.want)
			}
		})
	}
}

func TestForecastGrowthTable(t *testing.T) {
	cases := []struct {
		name   string
		value  float64
		yearly float64
		months float64
		want   float64
	}{
		{"no_growth_keeps_value", 1000, 0, 24, 1000},
		{"100pct_per_year_doubles", 1000, 100, 12, 2000},
		{"fractional_year_compound_root", 4, 100, 6, math.Pow(2, 0.5) * 4},
		{"zero_value_stays_zero", 0, 50, 24, 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ForecastGrowth(tc.value, tc.yearly, tc.months)
			if math.Abs(got-tc.want) > 1e-6 {
				t.Fatalf("ForecastGrowth = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestConfidenceIntervalTable(t *testing.T) {
	cases := []struct {
		name string
		est  float64
		cv   float64
		cl   float64
		// симметричные границы: lo = est*(1 - z*cv), hi = est*(1 + z*cv)
	}{
		{"90pct_cv10", 100, 0.10, 0.90},
		{"95pct_cv20", 100, 0.20, 0.95},
		{"high_cv_clamp_low", 10, 0.5, 0.99},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lo, hi := ConfidenceInterval(tc.est, tc.cv, tc.cl)
			z := NominalQuantile((1 + tc.cl) / 2)
			wantLo := math.Max(0, tc.est*(1-z*tc.cv))
			wantHi := tc.est * (1 + z*tc.cv)
			if math.Abs(lo-wantLo) > 1e-6 || math.Abs(hi-wantHi) > 1e-6 {
				t.Fatalf("CI(%v,%v,%v) = [%v,%v], want [%v,%v]", tc.est, tc.cv, tc.cl, lo, hi, wantLo, wantHi)
			}
			if lo > hi {
				t.Fatalf("lo > hi: %v > %v", lo, hi)
			}
		})
	}
}

func TestProjectMonotonicWithGrowth(t *testing.T) {
	ps := config.PreparedSpec{
		PeakQPS: 1000, WriteQPS: 200, ReadQPS: 800, WorkingSetGB: 50,
		TotalDataSizeGB: 100, WALRateMBs: 5,
		HorizonMonths:            24,
		QPSGrowthPercentPerYear:  50,
		DataGrowthPercentPerYear: 50,
	}
	out := Project(ps)
	if out.PeakQPS <= ps.PeakQPS {
		t.Fatalf("QPS must grow: %v -> %v", ps.PeakQPS, out.PeakQPS)
	}
	if out.TotalDataSizeGB <= ps.TotalDataSizeGB {
		t.Fatalf("data must grow: %v -> %v", ps.TotalDataSizeGB, out.TotalDataSizeGB)
	}
	if out.WorkingSetGB > out.TotalDataSizeGB {
		t.Fatalf("working set %v must not exceed data %v", out.WorkingSetGB, out.TotalDataSizeGB)
	}
	// WAL масштабируется с ростом записи.
	if out.WALRateMBs <= ps.WALRateMBs {
		t.Fatalf("WAL must grow: %v -> %v", ps.WALRateMBs, out.WALRateMBs)
	}
}

func TestProjectNoGrowthIsNoop(t *testing.T) {
	ps := config.PreparedSpec{
		PeakQPS: 1000, WriteQPS: 200, ReadQPS: 800, WorkingSetGB: 50,
		TotalDataSizeGB: 100, WALRateMBs: 5, HorizonMonths: 12,
	}
	out := Project(ps)
	if out.PeakQPS != ps.PeakQPS || out.TotalDataSizeGB != ps.TotalDataSizeGB {
		t.Fatalf("no growth must keep values: %+v", out)
	}
}
