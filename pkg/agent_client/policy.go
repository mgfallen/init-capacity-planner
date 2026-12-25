package agent_client

import (
	"fmt"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// applySafety применяет Safety Override к каждому компоненту вектора: итог не
// может опуститься ниже базовой нижней границы, рассчитанной аналитическим
// ядром. Возвращает список сработавших правил и скорректированный вектор.
func applySafety(base, final model.ResourceVector) ([]string, model.ResourceVector) {
	floored := model.SafeFloor(final, base)
	var overrides []string
	if floored.VCPU > final.VCPU {
		overrides = append(overrides, fmt.Sprintf("vcpu floor %d", floored.VCPU))
	}
	if floored.RAMMB > final.RAMMB {
		overrides = append(overrides, fmt.Sprintf("ram floor %dMB", floored.RAMMB))
	}
	if floored.DiskGB > final.DiskGB {
		overrides = append(overrides, fmt.Sprintf("disk floor %dGB", floored.DiskGB))
	}
	if floored.DiskIOPS > final.DiskIOPS {
		overrides = append(overrides, fmt.Sprintf("iops floor %d", floored.DiskIOPS))
	}
	if floored.DiskThroughputMBs > final.DiskThroughputMBs {
		overrides = append(overrides, fmt.Sprintf("dsk-thr floor %.1fMB/s", floored.DiskThroughputMBs))
	}
	return overrides, floored
}

// applySafetyOverridesOnly возвращает только перечень правил (без вектора) для
// случая, когда коррекции не требуется.
func applySafetyOverridesOnly(_, _ model.ResourceVector) []string {
	return []string{"base-vector-pass-through"}
}

// ComputeReward вычисляет функцию награды (Блок 7): штраф за нарушение SLA
// (ошибки/перегруз) и санкцию за избыточное резервирование.
func ComputeReward(base, final model.ResourceVector, metrics model.TestMetrics, targetP95 float64) float64 {
	reward := 0.0

	// Терм SLA: жёсткий штраф за провалы и перегрузку.
	switch {
	case metrics.ErrorsPct > 5.0:
		reward -= 50.0
	case metrics.ErrorsPct > 1.0:
		reward -= 20.0
	}
	if targetP95 > 0 && metrics.P95LatencyMs > targetP95 {
		reward -= 15.0
	}

	// Терм избыточности: чем ближе итоговый вектор к минимально необходимому,
	// тем выше награда (целевая функция — минимизация overprovisioning).
	ratio := 0.0
	n := 0
	add := func(f, b float64) {
		if b > 0 {
			ratio += f / b
			n++
		}
	}
	add(float64(final.VCPU), float64(base.VCPU))
	add(float64(final.RAMMB), float64(base.RAMMB))
	add(float64(final.DiskIOPS), float64(base.DiskIOPS))
	if n > 0 {
		ratio /= float64(n)
	}
	// Нейтральная точка ratio=1: награда без санкций; избыток >10% штрафуется.
	excess := (ratio - 1.0) * 100.0
	reward += 10.0 - 0.5*excess

	return reward
}
