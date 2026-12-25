// Package env реализует среду эпизодического RL для Initial Capacity Planning.
//
// Эпизод = горизонт планирования (шаг = месяц роста нагрузки). На каждом шаге
// агент выбирает долю доверительного запаса, среда возвращает следующий признак
// состояния и награду (SLA-штраф за нарушения минус штраф за перевыделение).
//
// Есть две реализации "физики" одного шага:
//   - OracleEnv — цифровой двойник прода (transformer.Project + experiment.Oracle),
//     без Docker; используется в dry-run и для обучения;
//   - MicroEnv — реальные повторные микро-прогоны (testbench + Docker);
//
// а также вспомогательная эмпирическая оценка неопределённости P95 по горизонту
// (HorizonP95 / EmpiricalCV), подставляемая в доверительный интервал вместо
// фиксированного uncertain_cv.
package env

import (
	"fmt"
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/experiment"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/rl"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// ProbeFunc измеряет метрики микро-теста для заданной (спроецированной на месяц
// m) ноды. Возвращает P95 (мс) и утилизацию CPU (0..1).
type ProbeFunc func(spec config.PreparedSpec, base model.ResourceVector) (p95MS float64, cpuUtil01 float64, err error)

// core — общая логика шага для обеих реализаций среды.
type core struct {
	spec0  config.PreparedSpec // нода-уровень, месяц 0 (сегодня)
	target float64             // целевая P95
	hz     int                 // горизонт (число шагов = месяцев)
	dp0    transformer.DownscaleParams
	probe  ProbeFunc

	month    int
	prevP95  float64
	prevHead float64
	prevUtil float64
}

// specAt возвращает спецификацию ноды к месяцу m (рост QPS и данных).
func (c *core) specAt(m int) config.PreparedSpec {
	s := c.spec0
	gq := s.QPSGrowthPercentPerYear
	load := planner.ForecastGrowth(s.PeakQPS, gq, float64(m))
	s.PeakQPS = load
	s.WriteQPS = load * s.WriteRatio
	s.ReadQPS = load * s.ReadRatio
	if s.PeakQPS > 0 {
		s.WALRateMBs = c.spec0.WALRateMBs * (load / c.spec0.PeakQPS)
	}
	gd := s.DataGrowthPercentPerYear
	s.TotalDataSizeGB = planner.ForecastGrowth(c.spec0.TotalDataSizeGB, gd, float64(m))
	s.WorkingSetGB = math.Min(
		planner.ForecastGrowth(c.spec0.WorkingSetGB, gd, float64(m)),
		s.TotalDataSizeGB,
	)
	return s
}

func (c *core) baseAt(spec config.PreparedSpec) model.ResourceVector {
	return analyzer.Analyze(spec)
}

// growthIdx — отношение нагрузки в месяце m к исходной (Load_m/Load_0).
func (c *core) growthIdx(m int) float64 {
	if c.spec0.PeakQPS <= 0 {
		return 1
	}
	return planner.ForecastGrowth(c.spec0.PeakQPS, c.spec0.QPSGrowthPercentPerYear, float64(m)) / c.spec0.PeakQPS
}

// Reset возвращает начальное состояние эпизода (месяц 1, полный headroom).
func (c *core) Reset() rl.State {
	c.month = 1
	c.prevHead = config.GetModelParams().HeadroomFraction()
	spec := c.specAt(1)
	base := c.baseAt(spec)
	p95, util, err := c.probe(spec, base)
	if err != nil || p95 <= 0 {
		p95 = c.target * 0.8
	}
	c.prevP95 = p95
	c.prevUtil = util
	return rl.State{
		Slack:     clamp01((c.target - p95) / c.target),
		Headroom:  clamp01(c.prevHead),
		GrowthIdx: c.growthIdx(1),
		CPUUtil:   clamp01(util),
	}
}

// Step применяет действие к текущему месяцу и возвращает состояние следующего.
func (c *core) Step(a rl.Action) (rl.State, float64, bool) {
	m := c.month
	spec := c.specAt(m)
	base := c.baseAt(spec)

	hf := config.GetModelParams().HeadroomFraction()
	baseVCPU := float64(base.VCPU)
	if baseVCPU < 1 {
		baseVCPU = 1
	}
	finalVCPU := int64(math.Ceil(baseVCPU * (1 + a.Ratio()*hf)))

	p95, util, err := c.probe(spec, base)
	if err != nil || p95 <= 0 {
		p95 = c.prevP95
		if p95 <= 0 {
			p95 = c.target * 0.8
		}
	}
	if util < 0 {
		util = c.prevUtil
	}

	excess := (float64(finalVCPU)/baseVCPU - 1.0) * 100
	penalty := 0.0
	if p95 > c.target {
		penalty += 15.0
	}
	reward := 10.0 - 0.5*excess - penalty

	head := float64(finalVCPU)/baseVCPU - 1.0
	mnext := m + 1
	ns := rl.State{
		Slack:     clamp01((c.target - p95) / c.target),
		Headroom:  clamp01(head),
		GrowthIdx: c.growthIdx(mnext),
		CPUUtil:   clamp01(util),
	}
	done := mnext > c.hz

	c.month = mnext
	c.prevP95 = p95
	c.prevHead = head
	c.prevUtil = util
	return ns, reward, done
}

// resetErr — строгий Reset: ошибка пробы (реального микро-теста) не
// подменяется синтетикой, а возвращается вызывающему.
func (c *core) resetErr() (rl.State, error) {
	c.month = 1
	c.prevHead = config.GetModelParams().HeadroomFraction()
	spec := c.specAt(1)
	base := c.baseAt(spec)
	p95, util, err := c.probe(spec, base)
	if err != nil {
		return rl.State{}, err
	}
	if p95 <= 0 {
		return rl.State{}, fmt.Errorf("probe returned non-positive P95=%.2f", p95)
	}
	c.prevP95, c.prevUtil = p95, util
	return rl.State{
		Slack:     clamp01((c.target - p95) / c.target),
		Headroom:  clamp01(c.prevHead),
		GrowthIdx: c.growthIdx(1),
		CPUUtil:   clamp01(util),
	}, nil
}

// stepErr — строгий Step: сбой пробы обрывает эпизод с ошибкой.
func (c *core) stepErr(a rl.Action) (rl.State, float64, bool, error) {
	m := c.month
	spec := c.specAt(m)
	base := c.baseAt(spec)

	hf := config.GetModelParams().HeadroomFraction()
	baseVCPU := float64(base.VCPU)
	if baseVCPU < 1 {
		baseVCPU = 1
	}
	finalVCPU := int64(math.Ceil(baseVCPU * (1 + a.Ratio()*hf)))

	p95, util, err := c.probe(spec, base)
	if err != nil {
		return rl.State{}, 0, true, err
	}
	if p95 <= 0 {
		return rl.State{}, 0, true, fmt.Errorf("probe returned non-positive P95=%.2f", p95)
	}

	excess := (float64(finalVCPU)/baseVCPU - 1.0) * 100
	penalty := 0.0
	if p95 > c.target {
		penalty += 15.0
	}
	reward := 10.0 - 0.5*excess - penalty

	head := float64(finalVCPU)/baseVCPU - 1.0
	mnext := m + 1
	ns := rl.State{
		Slack:     clamp01((c.target - p95) / c.target),
		Headroom:  clamp01(head),
		GrowthIdx: c.growthIdx(mnext),
		CPUUtil:   clamp01(util),
	}
	done := mnext > c.hz

	c.month = mnext
	c.prevP95, c.prevHead, c.prevUtil = p95, head, util
	return ns, reward, done, nil
}

// OracleEnv — среда на цифровом двойнике прода (не требует Docker).
type OracleEnv struct {
	core core
}

// NewOracleEnv собирает OracleEnv. micro — синтетическая/модельная телеметрия
// микро-теста, используемая как базовая точка для проекции.
func NewOracleEnv(spec config.PreparedSpec, micro model.TestMetrics, dp transformer.DownscaleParams) *OracleEnv {
	oc := OracleEnv{}
	oc.core.spec0 = spec
	oc.core.target = spec.TargetP95LatencyMS
	if oc.core.target <= 0 {
		oc.core.target = 100
	}
	oc.core.hz = spec.HorizonMonths
	if oc.core.hz <= 0 {
		oc.core.hz = 24
	}
	oc.core.dp0 = dp
	oc.core.probe = func(s config.PreparedSpec, b model.ResourceVector) (float64, float64, error) {
		proj := experiment.Oracle(micro, b, s, dp)
		util := micro.CPUUtilPercent / 100.0
		return proj.ProdP95LatencyMs, util, nil
	}
	return &oc
}

func (oc *OracleEnv) Reset() rl.State { return oc.core.Reset() }
func (oc *OracleEnv) Step(a rl.Action) (rl.State, float64, bool) {
	return oc.core.Step(a)
}
func (oc *OracleEnv) ResetErr() (rl.State, error)      { return oc.core.resetErr() }
func (oc *OracleEnv) StepErr(a rl.Action) (rl.State, float64, bool, error) {
	return oc.core.stepErr(a)
}

// MicroEnv — среда с реальными повторными микро-прогонами (Docker). probe
// инжектируется из оркестратора; runs — число повторных прогонов на конфиг.
type MicroEnv struct {
	core core
}

// NewMicroEnv собирает MicroEnv с переданной функцией пробы реального теста.
func NewMicroEnv(spec config.PreparedSpec, dp transformer.DownscaleParams, runs int, probe ProbeFunc) *MicroEnv {
	_ = runs // число повторов учтено внутри probe (сетка/повторы)
	me := MicroEnv{}
	me.core.spec0 = spec
	me.core.target = spec.TargetP95LatencyMS
	if me.core.target <= 0 {
		me.core.target = 100
	}
	me.core.hz = spec.HorizonMonths
	if me.core.hz <= 0 {
		me.core.hz = 24
	}
	me.core.dp0 = dp
	me.core.probe = probe
	return &me
}

func (me *MicroEnv) Reset() rl.State { return me.core.Reset() }
func (me *MicroEnv) Step(a rl.Action) (rl.State, float64, bool) {
	return me.core.Step(a)
}
func (me *MicroEnv) ResetErr() (rl.State, error)      { return me.core.resetErr() }
func (me *MicroEnv) StepErr(a rl.Action) (rl.State, float64, bool, error) {
	return me.core.stepErr(a)
}

// HorizonP95 возвращает последовательность модельного P95 по месяцам 1..H по
// цифровому двойнику (без Docker). Используется для эмпирической оценки
// неопределённости прогноза P95 по горизонту.
func HorizonP95(spec config.PreparedSpec, base model.ResourceVector, micro model.TestMetrics, dp transformer.DownscaleParams, hz int) []float64 {
	target := spec.TargetP95LatencyMS
	if target <= 0 {
		target = 100
	}
	if hz <= 0 {
		hz = spec.HorizonMonths
	}
	if hz <= 0 {
		hz = 24
	}
	out := make([]float64, 0, hz)
	for m := 1; m <= hz; m++ {
		sm := specAtHelper(spec, m)
		proj := experiment.Oracle(micro, base, sm, dp)
		out = append(out, proj.ProdP95LatencyMs)
	}
	return out
}

// specAtHelper — пакетная версия specAt (рост QPS и данных к месяцу m).
func specAtHelper(spec config.PreparedSpec, m int) config.PreparedSpec {
	s := spec
	gq := s.QPSGrowthPercentPerYear
	load := planner.ForecastGrowth(s.PeakQPS, gq, float64(m))
	s.PeakQPS = load
	s.WriteQPS = load * s.WriteRatio
	s.ReadQPS = load * s.ReadRatio
	if s.PeakQPS > 0 {
		s.WALRateMBs = spec.WALRateMBs * (load / spec.PeakQPS)
	}
	gd := s.DataGrowthPercentPerYear
	s.TotalDataSizeGB = planner.ForecastGrowth(spec.TotalDataSizeGB, gd, float64(m))
	s.WorkingSetGB = math.Min(
		planner.ForecastGrowth(spec.WorkingSetGB, gd, float64(m)),
		s.TotalDataSizeGB,
	)
	return s
}

// Mean — среднее арифметическое.
func Mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// Std — стандартное отклонение выборки (n-1). Пустой ввод -> 0.
func Std(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	m := Mean(v)
	s := 0.0
	for _, x := range v {
		d := x - m
		s += d * d
	}
	return math.Sqrt(s / float64(len(v)-1))
}

// SE — стандартная ошибка среднего: Std/sqrt(n).
func SE(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	return Std(v) / math.Sqrt(float64(len(v)))
}

// EmpiricalCV возвращает коэффициент вариации Std/Mean для набора (0 при
// недопустимом вводе). Используется как измеренная неопределённость P95.
func EmpiricalCV(v []float64) float64 {
	m := Mean(v)
	if m <= 0 {
		return 0
	}
	return Std(v) / m
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}
