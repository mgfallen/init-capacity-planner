package main

import (
	"math"
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/perfmodel"
	"github.com/mgfallen/init-capacity-planner/internal/rl"
)

func TestParseQPS(t *testing.T) {
	got, err := parseQPS("5000,10000,20000")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(got) != 3 || got[0] != 5000 || got[2] != 20000 {
		t.Fatalf("got %v, want [5000 10000 20000]", got)
	}
	if _, err := parseQPS("1.5,2.0"); err != nil {
		t.Fatalf("parse floats: %v", err)
	}
	if _, err := parseQPS("abc"); err == nil {
		t.Fatal("want error for non-numeric qps")
	}
	if _, err := parseQPS(""); err == nil {
		t.Fatal("want error for empty qps")
	}
}

func TestSortedProfiles(t *testing.T) {
	ds := perfmodel.Dataset{}
	ds.Add(perfmodel.Record{Profile: "beta", Cores: 2, TPS: 1, P95MS: 1})
	ds.Add(perfmodel.Record{Profile: "alpha", Cores: 2, TPS: 1, P95MS: 1})
	ds.Add(perfmodel.Record{Profile: "gamma", Cores: 4, TPS: 1, P95MS: 1})
	got := sortedProfiles(&ds)
	want := []string{"alpha", "beta", "gamma"}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestBuildPolicy(t *testing.T) {
	// Month 1: action 1 лучше (mean 10 > 5).
	// Month 2: action 2 лучше (mean 7 > 5), проверим усреднение нескольких шагов.
	// Month 3: один шаг action 0.
	tr := []rl.Transition{
		{Month: 1, Action: 0, Reward: 5},
		{Month: 1, Action: 1, Reward: 10},
		{Month: 2, Action: 2, Reward: 8},
		{Month: 2, Action: 2, Reward: 6},
		{Month: 2, Action: 3, Reward: 5},
		{Month: 3, Action: 0, Reward: 10},
	}
	rows := buildPolicy(tr)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if rows[0].Month != 1 || rows[0].Action != 1 || rows[0].MeanReward != 10 {
		t.Fatalf("month1: %+v", rows[0])
	}
	if rows[1].Month != 2 || rows[1].Action != 2 || rows[1].N != 2 {
		t.Fatalf("month2: %+v", rows[1])
	}
	if math.Abs(rows[1].MeanReward-7) > 1e-9 {
		t.Fatalf("month2 mean = %v, want 7", rows[1].MeanReward)
	}
	if rows[2].Month != 3 || rows[2].Action != 0 {
		t.Fatalf("month3: %+v", rows[2])
	}
}

func TestBuildPolicyEmpty(t *testing.T) {
	if rows := buildPolicy(nil); len(rows) != 0 {
		t.Fatalf("want empty policy, got %d rows", len(rows))
	}
}
