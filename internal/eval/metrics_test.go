package eval

import (
	"math"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func int64Vector(vcpu, ram, disk, iops int64) model.ResourceVector {
	return model.ResourceVector{VCPU: vcpu, RAMMB: ram, DiskGB: disk, DiskIOPS: iops}
}

func TestMAPETable(t *testing.T) {
	cases := []struct {
		name      string
		actual    []float64
		predicted []float64
		want      float64
	}{
		{"perfect", []float64{10, 20, 30}, []float64{10, 20, 30}, 0},
		{"each_over_by_10pct", []float64{100, 200}, []float64{110, 220}, 10}, // |(A-P)/A| avg = 0.1
		{"under_by_20_then_over", []float64{100, 100}, []float64{80, 120}, 20},
		{"asymmetric", []float64{100, 50}, []float64{90, 60}, 15}, // |0.1|+|0.2| avg=0.15
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := MAPE(tc.actual, tc.predicted); math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("MAPE = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMAPESkipsZeroActual(t *testing.T) {
	got := MAPE([]float64{100, 0, 50}, []float64{110, 999, 55})
	// 0-ой actual исключён: MAPE = (|0.1| + |0.1|)/2 = 0.10 -> 10%
	if math.Abs(got-10) > 1e-9 {
		t.Fatalf("MAPE with zero-actual = %v, want 10", got)
	}
}

func TestOPFTable(t *testing.T) {
	cases := []struct {
		name      string
		allocated float64
		required  float64
		want      float64
	}{
		{"exact", 100, 100, 0},
		{"overprovision_by_30pct", 130, 100, 0.3},
		{"underprovision", 80, 100, -0.2},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := OPF(tc.allocated, tc.required); math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("OPF = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRUIWeights(t *testing.T) {
	w := Weights{CPU: 0.4, RAM: 0.4, Disk: 0.2}
	// cpu=1.0, ram=0.5, disk=0.5 -> 1.0*0.4 + 0.5*0.4 + 0.5*0.2 = 0.4+0.2+0.1 = 0.7
	if got := RUI(1.0, 0.5, 0.5, w); math.Abs(got-0.7) > 1e-9 {
		t.Fatalf("RUI = %v, want 0.7", got)
	}
	// RUI of percentages via RUIOfVector: cpu=100, ram=50, disk=50 -> same 0.7
	if got := RUIOfVector(100, 50, 50, w); math.Abs(got-0.7) > 1e-9 {
		t.Fatalf("RUIOfVector = %v, want 0.7", got)
	}
	// -0 weights -> normalize-safe
	if got := RUI(1, 1, 1, Weights{}); math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("RUI with empty weights: %v, want 1.0", got)
	}
}

func TestOPFVector(t *testing.T) {
	required := int64Vector(100, 2048, 500, 1000)
	allocated := int64Vector(130, 2048, 500, 1200)
	mean, per := OPFVector(allocated, required)
	if math.Abs(per["vcpu"]-0.3) > 1e-9 {
		t.Fatalf("vcpu OPF = %v, want 0.3", per["vcpu"])
	}
	if math.Abs(per["ram_mb"]) > 1e-9 {
		t.Fatalf("ram OPF should be 0: %v", per["ram_mb"])
	}
	wantMean := (0.3 + 0 + 0 + 0.2) / 4
	if math.Abs(mean-wantMean) > 1e-9 {
		t.Fatalf("mean OPF = %v, want %v", mean, wantMean)
	}
}
