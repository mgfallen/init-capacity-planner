// Package rl определяет формальное описание задачи Initial Capacity Planning
// как эпизодического процесса принятия решений (MDP) и инструменты сбора
// офлайн-данных для обучения CQL из повторных прогонов микро-теста (среды).
//
// В отличие от прежней одношаговой схемы (contextual bandit: один Adjust), здесь
// эпизод = горизонт планирования, а шаг = месяц роста нагрузки. На каждом шаге
// агент выбирает долю доверительного запаса (headroom), среда возвращает
// следующий признак состояния и награду, и они накапливаются в возврат эпизода.
// Это делает TD-обучение (target-сеть, gama, bootstrap) по-настоящему работающим.
package rl

import (
	"encoding/json"
	"math/rand"
	"os"
)

// ActionRatios — дискретные доли доверительного запаса, которые агент может
// держать на шаге (final = base·(1 + a·hf)). Наследуется от RATIOS в ml_service.
var ActionRatios = []float64{1.00, 0.85, 0.70, 0.55}

// NumActions — число дискретных действий.
const NumActions = 4

// Action — индекс в ActionRatios (0..NumActions-1).
type Action int

// Ratio возвращает долю headroom для этого действия.
func (a Action) Ratio() float64 {
	return ActionRatios[a]
}

// State — масштаб-инвариантные признаки состояния (все нормированные к ~[0,1]).
type State struct {
	// Slack — запас по SLA: max(0, (target-p95)/target).
	Slack float64 `json:"slack"`
	// Headroom — текущий относительный запас поверх базы (final-base)/base.
	Headroom float64 `json:"headroom"`
	// GrowthIdx — индекс роста нагрузки Load_t/Load_0 (1.0 на старте).
	GrowthIdx float64 `json:"growth_idx"`
	// CPUUtil — наблюдаемая утилизация CPU на шаге (0..1).
	CPUUtil float64 `json:"cpu_util"`
}

// Features возвращает признаки состояния как плоский вектор (для сети CQL).
func (s State) Features() [4]float64 {
	return [4]float64{s.Slack, s.Headroom, s.GrowthIdx, s.CPUUtil}
}

// Env — среда эпизодического RL: горизонт планирования, шаг = месяц.
// Реализации: OracleEnv (цифровой двойник, без Docker) и MicroEnv (реальные
// повторные микро-прогоны).
type Env interface {
	// Reset возвращает начальное состояние эпизода.
	Reset() State
	// Step применяет действие, возвращает следующее состояние, награду и
	// признак завершения эпизода.
	Step(a Action) (State, float64, bool)
}

// Transition — один переход (достаточно для обучения CQL: s,a,r,s',done).
type Transition struct {
	State  State   `json:"state"`
	Action int     `json:"action"`
	Reward float64 `json:"reward"`
	Next   State   `json:"next"`
	Done   bool    `json:"done"`
	Month  int     `json:"month"` // месяц (шаг) внутри эпизода, 1-based
}

// Dataset — офлайн-набор переходов, передаваемый в ml_service для обучения.
type Dataset struct {
	Transitions []Transition `json:"transitions"`
}

// Policy — стратегия выбора действия по состоянию.
type Policy func(State) Action

// RandomPolicy — случайная стратегия (исследование для покрытия данных).
func RandomPolicy(rng *rand.Rand) Policy {
	return func(State) Action {
		return Action(rng.Intn(NumActions))
	}
}

// StepEnv — среда, сообщающая об ошибке шага. Для реальных микропрогонов:
// сбой Docker-теста не должен молча подменяться синтетикой в датасете.
type StepEnv interface {
	ResetErr() (State, error)
	StepErr(a Action) (State, float64, bool, error)
}

// RolloutErr разворачивает эпизод на StepEnv: при ошибке шага эпизод
// прерывается, возвращаются частично накопленные переходы и ошибка.
func RolloutErr(ev StepEnv, p Policy, hz int, gamma float64) ([]Transition, float64, error) {
	var tr []Transition
	ret := 0.0
	g := 1.0
	s, err := ev.ResetErr()
	if err != nil {
		return nil, 0, err
	}
	for t := 0; t < hz; t++ {
		a := p(s)
		ns, r, done, err := ev.StepErr(a)
		if err != nil {
			return tr, ret, err
		}
		tr = append(tr, Transition{State: s, Action: int(a), Reward: r, Next: ns, Done: done, Month: t + 1})
		ret += g * r
		g *= gamma
		s = ns
		if done {
			break
		}
	}
	return tr, ret, nil
}

// Rollout разворачивает один эпизод длины hz с заданной стратегией: возвращает
// собранные переходы и дисконтированный возврат эпизода.
func Rollout(ev Env, p Policy, hz int, gamma float64) ([]Transition, float64) {
	var tr []Transition
	ret := 0.0
	g := 1.0
	s := ev.Reset()
	for t := 0; t < hz; t++ {
		a := p(s)
		ns, r, done := ev.Step(a)
		tr = append(tr, Transition{State: s, Action: int(a), Reward: r, Next: ns, Done: done, Month: t + 1})
		ret += g * r
		g *= gamma
		s = ns
		if done {
			break
		}
	}
	return tr, ret
}

// CollectDataset собирает набор переходов из нескольких сред по nEpisodes
// эпизодов на каждую (стратегия — случайная, для покрытия пространства
// состояние-действие). Возвращает плоский список переходов.
func CollectDataset(envs []Env, nEpisodes int, seed int64) Dataset {
	rng := rand.New(rand.NewSource(seed))
	pol := RandomPolicy(rng)
	var ds Dataset
	for _, ev := range envs {
		hz := 24 // горизонт по умолчанию; среды могут уточнять длину через done
		for ep := 0; ep < nEpisodes; ep++ {
			tr, _ := Rollout(ev, pol, hz, 0.99)
			ds.Transitions = append(ds.Transitions, tr...)
		}
	}
	return ds
}

// SaveDataset записывает датасет в JSON.
func SaveDataset(ds Dataset, path string) error {
	b, err := json.MarshalIndent(ds, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
