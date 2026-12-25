package main

import (
	"math"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func specForTest() config.PreparedSpec {
	return config.PreparedSpec{
		PeakQPS:                    10000,
		WriteRatio:                 0.2,
		ReadRatio:                  0.8,
		WriteQPS:                   2000,
		ReadQPS:                    8000,
		AvgTransactionDurationMS:   15,
		QueryMix:                   [3]float64{0.7, 0.2, 0.1},
		WALRateMBs:                 4.0,
		TotalDataSizeGB:            3000,
		WorkingSetGB:               10.8,
		TargetP95LatencyMS:         100,
		HorizonMonths:              24,
		QPSGrowthPercentPerYear:    30,
		DataGrowthPercentPerYear:   40,
		ShardCount:                 8,
		ReplicationFactor:          3,
		CoordinatorOverheadPercent: 5,
	}
}

func TestNodeResourcesDecreaseWithShards(t *testing.T) {
	rows := buildRows(specForTest(), 12, 16, 128, 0)
	if len(rows) != 12 {
		t.Fatalf("rows = %d, want 12", len(rows))
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].Node.VCPU > rows[i-1].Node.VCPU {
			t.Fatalf("per-node vCPU на шаге %d вырос: %d -> %d",
				i, rows[i-1].Node.VCPU, rows[i].Node.VCPU)
		}
		if rows[i].Node.RAMMB > rows[i-1].Node.RAMMB {
			t.Fatalf("per-node RAM на шаге %d вырос", i)
		}
	}
}

func TestFitsIsMonotone(t *testing.T) {
	rows := buildRows(specForTest(), 12, 16, 128, 0)
	seen := false
	for _, r := range rows {
		if r.Fits {
			seen = true
		} else if seen {
			t.Fatalf("fits не монотонно на шаге %d (после true снова false)", r.Shards)
		}
	}
}

func TestElbowFindsFirstFit(t *testing.T) {
	rows := buildRows(specForTest(), 12, 64, 512, 0)
	e := Elbow(rows)
	if e == 0 {
		t.Fatalf("elbow = 0, ожидали первый подходящий шард")
	}
	for _, r := range rows {
		if r.Shards < e && r.Fits {
			t.Fatalf("elbow=%d, но шард %d уже fits", e, r.Shards)
		}
	}
}

func TestElbowRespectsCaps(t *testing.T) {
	rows := buildRows(specForTest(), 12, 64, 512, 0)
	if e := Elbow(rows); e != 5 {
		t.Fatalf("elbow при (vCPU≤64,RAM≤512) = %d, want 5", e)
	}
	// более низкий потолок vCPU не может уменьшить elbow
	rowsTight := buildRows(specForTest(), 12, 48, 512, 0)
	if eTight := Elbow(rowsTight); eTight < Elbow(rows) {
		t.Fatalf("более низкий потолок дал меньший elbow: %d < %d", eTight, Elbow(rows))
	}
}

func TestDeltaPct(t *testing.T) {
	if got := deltaPct(13.28, 16); math.Abs(got-(-17.0)) > 0.5 {
		t.Fatalf("deltaPct(13.28,16) = %.2f, want ~-17", got)
	}
	if got := deltaPct(402.25, 320); math.Abs(got-25.7) > 0.5 {
		t.Fatalf("deltaPct(402.25,320) = %.2f, want ~+25.7", got)
	}
	if got := deltaPct(10, 0); got != 0 {
		t.Fatalf("deltaPct с real=0 должен быть 0, got %v", got)
	}
}

func TestCostGrowsOverall(t *testing.T) {
	rows := buildRows(specForTest(), 12, 64, 512, 0)
	// прокси-стоимость кластера в целом растёт с числом шардов (накладные на
	// ноду), локальные флуктуации из-за ceil-шаrов не проверяем
	if rows[len(rows)-1].Cost <= rows[0].Cost {
		t.Fatalf("cost не вырос от s=1 до s=%d: %.1f -> %.1f",
			rows[len(rows)-1].Shards, rows[0].Cost, rows[len(rows)-1].Cost)
	}
}

var _ = model.ResourceVector{} // импорт используется в buildRows-контексте тестов
