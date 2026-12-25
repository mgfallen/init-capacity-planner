package main

import (
	"math"
	"testing"
)

func TestParseCores(t *testing.T) {
	got, err := parseCores("1,2,4,8")
	if err != nil || len(got) != 4 {
		t.Fatalf("parse cores: %v %v", got, err)
	}
	if got[0] != 1 || got[3] != 8 {
		t.Fatalf("order: %v", got)
	}
	if _, err := parseCores("1, 1, 4"); err != nil {
		t.Fatalf("duplicates should be ok, got %v", err)
	}
	if _, err := parseCores(""); err == nil {
		t.Fatal("empty should error")
	}
	if _, err := parseCores("0,1"); err == nil {
		t.Fatal("0 should error")
	}
}

func TestParseLoads(t *testing.T) {
	got, err := parseLoads("0.5,1.0,1.5")
	if err != nil || len(got) != 3 {
		t.Fatalf("parse loads: %v %v", got, err)
	}
	if got[0] != 0.5 || got[2] != 1.5 {
		t.Fatalf("values: %v", got)
	}
	if _, err := parseLoads("0"); err == nil {
		t.Fatal("0 should error")
	}
	if _, err := parseLoads(""); err == nil {
		t.Fatal("empty should error")
	}
}

func TestNominalRows(t *testing.T) {
	rows := []meas{
		{Cores: 2, Load: 0.5},
		{Cores: 2, Load: 1.0},
		{Cores: 4, Load: 0.5},
		{Cores: 4, Load: 1.0},
	}
	nom := nominalRows(rows)
	if len(nom) != 2 {
		t.Fatalf("nominal rows = %d, want 2", len(nom))
	}
	for _, r := range nom {
		if r.Load != 1.0 {
			t.Fatalf("non-nominal row leaked: %+v", r)
		}
	}
}

func TestRecommend(t *testing.T) {
	rows := []meas{{Cores: 1, P95MS: 300}, {Cores: 2, P95MS: 150}, {Cores: 4, P95MS: 90}}
	if r := recommend(rows, 100); r != 4 {
		t.Fatalf("recommend(100) = %d, want 4", r)
	}
	if r := recommend(rows, 50); r != 0 {
		t.Fatalf("recommend(50) = %d, want 0 (не достигнут)", r)
	}
}

// TestFitUSL идеальная USL-кривая восстанавливается с точностью до 2%.
func TestFitUSL(t *testing.T) {
	sigma, kappa := 0.03, 0.0002
	cores := []int64{1, 2, 4, 8, 16}
	tps := make([]float64, len(cores))
	for i, n := range cores {
		tps[i] = uslRatio(float64(n), sigma, kappa)
	}
	rows := make([]meas, len(cores))
	for i := range cores {
		rows[i] = meas{Cores: cores[i], TPS: tps[i]}
	}
	gs, gk, ok := fitUSL(rows)
	if !ok {
		t.Fatal("fit not ok")
	}
	if math.Abs(gs-sigma) > 0.02 || math.Abs(gk-kappa) > 0.0001 {
		t.Fatalf("fit sigma=%f kappa=%f, want %f %f", gs, gk, sigma, kappa)
	}
}
