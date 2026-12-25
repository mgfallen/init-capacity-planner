// Package sizing — определение размера одного шарда (ноды) не через фиксированную
// утилизацию, а через SLA-констрейн: наименьшее число ядер, при котором
// предсказанный (цифровой двойник, V3: кэш+M/G/1+USL) промышленный P95 <= target.
// Утилизация при этом — выход модели, а не вход.
//
// Не путать с analyzer.Analyze (нижняя граница по util=0.65): SLAVCPU всегда
// >= analyzer-базы (Safety Floor) и добавляет к размеру честный запас по хвосту.
package sizing

import (
	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// SLAVCPU возвращает минимальное число ядер ноды, при котором предсказанный
// промышленный P95 (цифровой двойник: кэш + M/G/1 + USL, мягкие коэффициенты
// оракула) не превышает target. Утилизация при этом — выход, а не вход.
// reached=false означает, что даже на maxVCPU SLA не достигается.
func SLAVCPU(ps config.PreparedSpec, micro model.TestMetrics, dp transformer.DownscaleParams, target float64, maxVCPU int64) (cores int64, reached bool) {
	if target <= 0 {
		target = ps.TargetP95LatencyMS
	}
	if target <= 0 {
		target = 100
	}
	if maxVCPU <= 0 {
		maxVCPU = 128
	}
	base := analyzer.Analyze(ps) // RAM/диск/IOPS фиксированны ядром (микро-масштаб)
	lo := base.VCPU
	if lo < 1 {
		lo = 1
	}
	for m := lo; m <= maxVCPU; m++ {
		p := experiment.OracleProjectAt(micro, base, ps, dp, m)
		if p.ProdP95LatencyMs <= target {
			return m, true
		}
	}
	return maxVCPU, false
}
