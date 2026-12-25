package capacity

import "github.com/mgfallen/init-capacity-planner/internal/model"

// localPolicy — политика «консервативного нуля» без gRPC-агента. Она не
// меняет базовый вектор, но сохраняет контракт отчёта (награда, Safety
// Override, пояснение), чтобы серверный фасад не тянул за собой ML-агента.
func localPolicy(base model.ResourceVector, metrics model.TestMetrics,
	targetP95 float64) model.FinalCapacityPlan {
	return model.FinalCapacityPlan{
		Vector:                 base,
		Reward:                 computeReward(base, base, metrics, targetP95),
		AppliedSafetyOverrides: []string{"base-vector-pass-through"},
		PolicyNote:             "local-policy: ml_service unavailable, using analytical base vector",
		Valid:                  true,
	}
}

// computeReward повторяет функцию награды Блока 7: штраф за нарушение SLA
// (ошибки/перегруз) и санкция за избыточное резервирование.
func computeReward(base, final model.ResourceVector, metrics model.TestMetrics,
	targetP95 float64) float64 {
	reward := 0.0

	switch {
	case metrics.ErrorsPct > 5.0:
		reward -= 50.0
	case metrics.ErrorsPct > 1.0:
		reward -= 20.0
	}
	if targetP95 > 0 && metrics.P95LatencyMs > targetP95 {
		reward -= 15.0
	}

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
	excess := (ratio - 1.0) * 100.0
	reward += 10.0 - 0.5*excess

	return reward
}
