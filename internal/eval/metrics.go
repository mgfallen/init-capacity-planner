// Package eval содержит метрики качества прогноза ёмкости (Блок методики,
// раздел 2.5 отчёта):
//   - MAPE — средняя абсолютная процентная ошибка между фактическими и
//     вычисленными ресурсами;
//   - OPF  — коэффициент избыточного резервирования (Overprovisioning Factor):
//     доля излишне заложенных мощностей относительно минимально необходимых;
//   - RUI  — индекс утилизации ресурсов (взвешенная сумма загрузок CPU/RAM/диск).
package eval

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// Weights — веса ресурсов в индексе использования RUI.
type Weights struct {
	CPU  float64 `json:"cpu"`
	RAM  float64 `json:"ram"`
	Disk float64 `json:"disk"`
}

// DefaultWeights — веса по умолчанию (CPU/RAM/Disk), нормируемые до единицы.
func DefaultWeights() Weights { return Weights{CPU: 0.40, RAM: 0.35, Disk: 0.25} }

// Normalized возвращает веса, приведённые к сумме 1.
func (w Weights) Normalized() Weights {
	s := w.CPU + w.RAM + w.Disk
	if s == 0 {
		return DefaultWeights()
	}
	return Weights{CPU: w.CPU / s, RAM: w.RAM / s, Disk: w.Disk / s}
}

// MAPE — средняя абсолютная процентная ошибка прогноза (%), формула 1 из
// раздела 2.5: (1/n) * sum |(R_actual - R_pred)/R_actual| * 100.
// Позиции с нулевым фактическим значением исключаются из суммирования
// (для них процентная ошибка не определена).
func MAPE(actual, predicted []float64) float64 {
	if len(actual) != len(predicted) || len(actual) == 0 {
		return math.NaN()
	}
	var sum, n float64
	for i := range actual {
		if actual[i] == 0 {
			continue
		}
		sum += math.Abs((actual[i] - predicted[i]) / actual[i])
		n++
	}
	if n == 0 {
		return math.NaN()
	}
	return sum / n * 100.0
}

// MAPEVector — MAPE между двумя ресурсными векторами по основным компонентам.
func MAPEVector(actual, predicted model.ResourceVector) float64 {
	return MAPE([]float64{
		float64(actual.VCPU), float64(actual.RAMMB), float64(actual.DiskGB), float64(actual.DiskIOPS),
	}, []float64{
		float64(predicted.VCPU), float64(predicted.RAMMB), float64(predicted.DiskGB), float64(predicted.DiskIOPS),
	})
}

// OPF — коэффициент избыточного резервирования одного ресурса (формула 2):
// OPF = (R_allocated - R_required) / R_required.
// >0 — переизбыток, <0 — недорезервирование, 0 — точно по потребности.
func OPF(allocated, required float64) float64 {
	if required == 0 {
		return math.NaN()
	}
	return (allocated - required) / required
}

// OPFVector — OPF по каждому из ключевых компонентов вектора и его среднее.
func OPFVector(allocated, required model.ResourceVector) (mean float64, perComponent map[string]float64) {
	perComponent = map[string]float64{
		"vcpu":      OPF(float64(allocated.VCPU), float64(required.VCPU)),
		"ram_mb":    OPF(float64(allocated.RAMMB), float64(required.RAMMB)),
		"disk_gb":   OPF(float64(allocated.DiskGB), float64(required.DiskGB)),
		"disk_iops": OPF(float64(allocated.DiskIOPS), float64(required.DiskIOPS)),
	}
	var sum, n float64
	for _, v := range perComponent {
		if !math.IsNaN(v) {
			sum += v
			n++
		}
	}
	if n > 0 {
		mean = sum / n
	}
	return mean, perComponent
}

// RUI — индекс утилизации ресурсов (формула 3):
// RUI = w_cpu*U_cpu + w_ram*U_ram + w_disk*U_disk,
// где U — загрузка ресурса в долях (0..1) на границе выполнения SLA.
// Целевой режим RUI ~ 1: плотное использование кластера без избыточности.
func RUI(cpuUtil, ramUtil, diskUtil float64, w Weights) float64 {
	w = w.Normalized()
	return w.CPU*cpuUtil + w.RAM*ramUtil + w.Disk*diskUtil
}

// RUIOfVector — RUI по наблюдаемой утилизации модели (тест / мониторинг).
func RUIOfVector(cpuPct, ramPct, diskPct float64, w Weights) float64 {
	return RUI(cpuPct/100.0, ramPct/100.0, diskPct/100.0, w)
}
