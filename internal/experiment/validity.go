// Метрики валидности проекции (на чистом Go, без внешних зависимостей).
//
// Отвечают на два вопроса:
//  1. «Не рекомендуем ли дичь»  — калибровка против двойника (MAPE) + SLA-точность
//     + инварианты монотонности (рост нагрузки не снижает P95, рост кэша не
//     повышает P95, P95>=mean, ресурсы не ниже базы).
//  2. «Сохраняем ли порядок оценки» — ранговые корреляции (Kendall tau-b,
//     Spearman rho) между порядком варианта и порядком двойника по двум осям:
//     безопасность (P95) и ресурсы (рекомендуемый кластерный vCPU).
package experiment

import (
	"math"
	"sort"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/eval"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// Case — одна конфигурация (профиль) для эксперимента, все величины уровня ноды.
type Case struct {
	Name        string
	Profile     string // имя файла профиля
	Spec        config.PreparedSpec
	Dp          transformer.DownscaleParams
	Micro       model.TestMetrics
	BaseNode    model.ResourceVector
	ClusterSpec config.PreparedSpec // для агрегации ресурсов до кластера
}

// Projector — вызываемая проекция одного варианта.
type Projector func(c Case) transformer.Projection

// --------------------------------------------------------------------------- //
// Ранговые корреляции
// --------------------------------------------------------------------------- //

// KendallTauB — ранговый коэффициент корреляции Кендалла tau-b
// (учитывает совпадения рангов в x и y).
func KendallTauB(x, y []float64) float64 {
	n := len(x)
	if n != len(y) || n < 2 {
		return math.NaN()
	}
	var conc, disc, tx, ty float64
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			sx := signf(x[j] - x[i])
			sy := signf(y[j] - y[i])
			if sx == 0 {
				tx++
			}
			if sy == 0 {
				ty++
			}
			prod := sx * sy
			if prod > 0 {
				conc++
			} else if prod < 0 {
				disc++
			}
		}
	}
	denom := math.Sqrt((conc + disc + tx) * (conc + disc + ty))
	if denom == 0 {
		return math.NaN()
	}
	return (conc - disc) / denom
}

// SpearmanRho — коэффициент ранговой корреляции Спирмена (average ranks + Pearson).
func SpearmanRho(x, y []float64) float64 {
	n := len(x)
	if n != len(y) || n < 2 {
		return math.NaN()
	}
	return pearson(ranks(x), ranks(y))
}

func signf(v float64) float64 {
	if v > 0 {
		return 1
	}
	if v < 0 {
		return -1
	}
	return 0
}

func pearson(x, y []float64) float64 {
	n := len(x)
	mx, my := mean(x), mean(y)
	var num, dx2, dy2 float64
	for i := 0; i < n; i++ {
		dx := x[i] - mx
		dy := y[i] - my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	den := math.Sqrt(dx2 * dy2)
	if den == 0 {
		return math.NaN()
	}
	return num / den
}

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := 0.0
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

// ranks возвращает средние ранги (ties получают среднее арифметическое рангов).
func ranks(v []float64) []float64 {
	n := len(v)
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	aux := make([]float64, n)
	copy(aux, v)
	sort.Slice(idx, func(a, b int) bool { return aux[idx[a]] < aux[idx[b]] })
	r := make([]float64, n)
	i := 0
	for i < n {
		j := i
		for j+1 < n && aux[idx[j+1]] == aux[idx[i]] {
			j++
		}
		avg := float64(i+j)/2 + 1 // 1-based средний ранг
		for k := i; k <= j; k++ {
			r[idx[k]] = avg
		}
		i = j + 1
	}
	return r
}

// --------------------------------------------------------------------------- //
// SLA-классификация
// --------------------------------------------------------------------------- //

// Confusion — бинарная матрица совпадений прогноза SLA с истиной (двойником).
type Confusion struct {
	TP, FP, TN, FN int
}

func (c Confusion) Accuracy() float64 {
	n := c.TP + c.FP + c.TN + c.FN
	if n == 0 {
		return math.NaN()
	}
	return float64(c.TP+c.TN) / float64(n)
}

func (c Confusion) F1() float64 {
	if c.TP == 0 {
		return 0
	}
	p := float64(c.TP) / float64(c.TP+c.FP)
	rec := float64(c.TP) / float64(c.TP+c.FN)
	if p+rec == 0 {
		return 0
	}
	return 2 * p * rec / (p + rec)
}

func slaConfusion(predMet, truthMet []bool) Confusion {
	var c Confusion
	for i := range predMet {
		switch {
		case predMet[i] && truthMet[i]:
			c.TP++
		case predMet[i] && !truthMet[i]:
			c.FP++
		case !predMet[i] && !truthMet[i]:
			c.TN++
		case !predMet[i] && truthMet[i]:
			c.FN++
		}
	}
	return c
}

// --------------------------------------------------------------------------- //
// Привязка ресурсов к запасу SLA (аналог сжатия RL-агентом)
// --------------------------------------------------------------------------- //

const (
	headroomFrac = 0.30 // «избыточность» над базой, доступная сжатию
	maxCompress  = 0.70 // макс. доля избыточности, снимаемая при большом slack
)

// RecommendedResourcesBySlack сжимает избыточность (headroom над базой) тем
// сильнее, чем больше запас до SLA. Ниже базы не опускается (Safety Floor).
func RecommendedResourcesBySlack(base model.ResourceVector, slackMS, targetMS float64) model.ResourceVector {
	ratio := 0.0
	if targetMS > 0 {
		r := slackMS / targetMS
		switch {
		case r > 1:
			ratio = 1
		case r < 0:
			ratio = 0
		default:
			ratio = r
		}
	}
	keep := 1.0 - maxCompress*ratio // 0.3..1.0
	scale := 1 + headroomFrac*keep
	return scaleVector(base, scale)
}

func scaleVector(v model.ResourceVector, s float64) model.ResourceVector {
	return model.ResourceVector{
		VCPU:            int64(math.Round(float64(v.VCPU) * s)),
		RAMMB:           int64(math.Round(float64(v.RAMMB) * s)),
		DiskGB:          int64(math.Round(float64(v.DiskGB) * s)),
		DiskIOPS:        int64(math.Round(float64(v.DiskIOPS) * s)),
		DiskThroughputMBs: v.DiskThroughputMBs * s,
		WALRateMBs:      v.WALRateMBs * s,
	}
}

// ResourceKey — скалярный ключ ранжирования по ресурсам: рекомендуемый
// кластерный vCPU после сжатия по slack + защита «не ниже базы».
func ResourceKey(c Case, p transformer.Projection) float64 {
	final := RecommendedResourcesBySlack(c.BaseNode, p.SlackMS, p.TargetP95MS)
	cluster := config.ClusterResources(final, c.ClusterSpec)
	return float64(cluster.VCPU)
}

// --------------------------------------------------------------------------- //
// Scorecard по одной оси
// --------------------------------------------------------------------------- //

// AxisResult — метрики по одной оси (безопасность или ресурсы).
type AxisResult struct {
	Label       string
	KendallTauB float64
	SpearmanRho float64
}

// RankAxis строит тау/ро между порядком варианта и истины по оси.
func RankAxis(label string, cases []Case, proj Projector, truth []transformer.Projection, key func(Case, transformer.Projection) float64) AxisResult {
	n := len(cases)
	v := make([]float64, n)
	t := make([]float64, n)
	for i := range cases {
		v[i] = key(cases[i], proj(cases[i]))
		t[i] = key(cases[i], truth[i])
	}
	return AxisResult{
		Label:       label,
		KendallTauB: KendallTauB(v, t),
		SpearmanRho: SpearmanRho(v, t),
	}
}

// --------------------------------------------------------------------------- //
// Калибровка: MAPE
// --------------------------------------------------------------------------- //

// CalibrationMAPE — средняя %-я ошибка P95 варианта относительно двойника.
func CalibrationMAPE(variant, truth []transformer.Projection) float64 {
	v := make([]float64, len(variant))
	t := make([]float64, len(variant))
	for i := range variant {
		v[i] = variant[i].ProdP95LatencyMs
		t[i] = truth[i].ProdP95LatencyMs
	}
	return eval.MAPE(t, v)
}

// --------------------------------------------------------------------------- //
// Scorecard
// --------------------------------------------------------------------------- //

// VariantScore — сводные метрики валидности по одному варианту.
type VariantScore struct {
	Name string
	// Порядок по безопасности (P95) и по ресурсам (vCPU).
	KendallP95   float64
	SpearmanP95  float64
	KendallRes   float64
	SpearmanRes  float64
	// Калибровка и SLA.
	MAPEPct       float64
	SLAAccuracy   float64
	SLAF1         float64
	// Инварианты монотонности.
	LoadUp, CacheUp, NegP95 int
	Composite     float64 // агрегатный балл для выбора «наименее дичного» варианта
}

// Scorecard — набор метрик валидности вариантов относительно двойника.
type Scorecard struct {
	N        int
	Variants []VariantScore
}

// Best возвращает имя варианта с максимальным Composite (и NaN-clean).
func (s Scorecard) BestName() string {
	best := ""
	bv := math.Inf(-1)
	for _, v := range s.Variants {
		if v.Composite > bv {
			bv = v.Composite
			best = v.Name
		}
	}
	return best
}

// BuildScorecard считает scorecard: cases — профили, variants — имя->проектор,
// truth — оракул для каждого Case.
func BuildScorecard(cases []Case, variants map[string]Projector, truth []transformer.Projection) Scorecard {
	names := make([]string, 0, len(variants))
	for n := range variants {
		names = append(names, n)
	}
	sort.Strings(names)

	n := len(cases)
	sc := Scorecard{N: n}
	for _, name := range names {
		proj := variants[name]
		p95axis := RankAxis("p95", cases, proj, truth, func(c Case, p transformer.Projection) float64 { return p.ProdP95LatencyMs })
		resaxis := RankAxis("res", cases, proj, truth, ResourceKey)

		variantsF := make([]transformer.Projection, n)
		met := make([]bool, n)
		truthMet := make([]bool, n)
		for i := range cases {
			variantsF[i] = proj(cases[i])
			met[i] = variantsF[i].ProdSlaMet
			truthMet[i] = truth[i].ProdSlaMet
		}
		conf := slaConfusion(met, truthMet)
		mp := CalibrationMAPE(variantsF, truth)
		viol := MonotonicityViolations(cases, proj)

		comp := (p95axis.KendallTauB + p95axis.SpearmanRho + resaxis.KendallTauB + resaxis.SpearmanRho) / 4
		if n > 0 {
			comp -= 0.5 * float64(viol.LoadUp+viol.CacheUp) / float64(n)
		}

		sc.Variants = append(sc.Variants, VariantScore{
			Name:          name,
			KendallP95:    p95axis.KendallTauB,
			SpearmanP95:   p95axis.SpearmanRho,
			KendallRes:    resaxis.KendallTauB,
			SpearmanRes:   resaxis.SpearmanRho,
			MAPEPct:       mp,
			SLAAccuracy:   conf.Accuracy(),
			SLAF1:         conf.F1(),
			LoadUp:        viol.LoadUp,
			CacheUp:       viol.CacheUp,
			NegP95:        viol.NegP95,
			Composite:     comp,
		})
	}
	return sc
}

// --------------------------------------------------------------------------- //
// Монотонностные инварианты («не дичь», без оракула)
// --------------------------------------------------------------------------- //

// Violations — счётчики нарушений инвариантов по варианту.
type Violations struct {
	LoadUp  int // рост нагрузки снизил P95
	CacheUp int // рост кэш-бюджета повысил P95
	NegP95  int // P95 < 0 (инвариант P95>=mean держится внутри Project: f95>=1)
}

// MonotonicityViolations проверяет инварианты на вариациях входов каждого Case.
func MonotonicityViolations(cases []Case, proj Projector) Violations {
	var v Violations
	for _, c := range cases {
		// (1) рост нагрузки: прод-нагрузка и QPS микро-теста ×1.5.
		up := c
		up.Spec.PeakQPS *= 1.5
		up.Dp.MicroQPS = int64(math.Ceil(float64(up.Dp.MicroQPS) * 1.5))
		p0 := proj(c)
		p1 := proj(up)
		if p1.ProdP95LatencyMs < p0.ProdP95LatencyMs-1e-9 {
			v.LoadUp++
		}
		// (2) рост кэш-бюджета: микро-буфер и прод-RAM ×1.5.
		cache := c
		cache.Dp.MicroBufferMB = int64(math.Ceil(float64(cache.Dp.MicroBufferMB) * 1.5))
		cache.BaseNode.RAMMB = int64(math.Ceil(float64(cache.BaseNode.RAMMB) * 1.5))
		cache.Micro.CacheHitRatio = math.Min(1.0, cache.Micro.CacheHitRatio+0.05)
		p2 := proj(cache)
		if p2.ProdP95LatencyMs > p0.ProdP95LatencyMs+1e-9 {
			v.CacheUp++
		}
		// (3) P95 >= 0; инвариант P95>=mean держится внутри Project (f95>=1).
		if p0.ProdP95LatencyMs < 0 {
			v.NegP95++
		}
	}
	return v
}
