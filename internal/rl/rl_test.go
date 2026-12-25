package rl

import (
	"errors"
	"testing"
)

func TestActionRatios(t *testing.T) {
	if len(ActionRatios) != NumActions {
		t.Fatalf("ActionRatios len %d != NumActions %d", len(ActionRatios), NumActions)
	}
	if Action(0).Ratio() != 1.00 || Action(3).Ratio() != 0.55 {
		t.Fatalf("unexpected ratios: %v", ActionRatios)
	}
}

// collectEnv — тривиальная среда для проверки Rollout/CollectDataset.
type collectEnv struct{ steps int }

func (c *collectEnv) Reset() State { c.steps = 0; return State{Slack: 0.2} }
func (c *collectEnv) Step(a Action) (State, float64, bool) {
	c.steps++
	return State{Slack: 0.1, GrowthIdx: 1 + float64(c.steps)/12}, float64(a) + 0.1, c.steps >= 12
}

func TestRolloutHonorsDone(t *testing.T) {
	tr, ret := Rollout(&collectEnv{}, func(State) Action { return 1 }, 1000, 0.99)
	if len(tr) != 12 {
		t.Fatalf("transitions = %d, want 12 (done должен остановить эпизод)", len(tr))
	}
	if !tr[len(tr)-1].Done {
		t.Fatalf("последний переход должен быть done")
	}
	if ret <= 0 {
		t.Fatalf("return = %v, want >0", ret)
	}
}

func TestCollectDatasetCoversActions(t *testing.T) {
	ds := CollectDataset([]Env{&collectEnv{}}, 4, 7)
	if len(ds.Transitions) < 12 {
		t.Fatalf("dataset transitions = %d, want >= 12", len(ds.Transitions))
	}
	seen := map[int]bool{}
	for _, tr := range ds.Transitions {
		seen[tr.Action] = true
	}
	if len(seen) != NumActions {
		t.Fatalf("covers %d actions, want %d (нужно покрытие)", len(seen), NumActions)
	}
}

// errEnv — StepEnv, падающий на N-м шаге.
type errEnv struct {
	steps int
	fail  int // номер шага (1-based), на котором упасть
	done  int
}

func (e *errEnv) ResetErr() (State, error) {
	e.steps = 0
	return State{Slack: 0.2}, nil
}
func (e *errEnv) StepErr(a Action) (State, float64, bool, error) {
	e.steps++
	if e.fail > 0 && e.steps == e.fail {
		return State{}, 0, true, errors.New("probe failed")
	}
	return State{Slack: 0.1, GrowthIdx: 1 + float64(e.steps)/12},
		float64(a) + 0.1, e.done > 0 && e.steps >= e.done, nil
}

func TestRolloutErrReturnsErrorAndPartial(t *testing.T) {
	tr, ret, err := RolloutErr(&errEnv{fail: 4}, func(State) Action { return 1 }, 100, 0.99)
	if err == nil {
		t.Fatalf("want error, got nil")
	}
	if len(tr) != 3 {
		t.Fatalf("partial transitions = %d, want 3", len(tr))
	}
	if ret <= 0 {
		t.Fatalf("partial return = %v, want >0", ret)
	}
}

func TestRolloutErrCompletesWithoutError(t *testing.T) {
	tr, _, err := RolloutErr(&errEnv{done: 3}, func(State) Action { return 2 }, 100, 0.99)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tr) != 3 {
		t.Fatalf("transitions = %d, want 3", len(tr))
	}
	if !tr[len(tr)-1].Done {
		t.Fatalf("last transition must be done")
	}
}
