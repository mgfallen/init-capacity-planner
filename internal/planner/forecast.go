// Package planner отвечает за два аспекта Initial Capacity Planning:
// 1) горизонт планирования и учёт роста (Q5): на какой срок закладываются
//    ресурсы и ожидается ли рост нагрузки/данных;
// 2) доверительный интервал прогноза (Q4): с какой уверенностью мы предсказываем
//    потребность в ресурсах (стиль uncertainty-aware, как в MagicScaler [22]).
package planner

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// ForecastGrowth экстраполирует величину на горизонт с учётом годового темпа
// роста (сложный процент).
func ForecastGrowth(value, yearlyPercent, months float64) float64 {
	if value <= 0 {
		return 0
	}
	return value * math.Pow(1+yearlyPercent/100.0, months/12.0)
}

// NominalQuantile возвращает квантиль стандартного нормального распределения
// (алгоритм Acklam) для доверительного уровня p в (0,1).
func NominalQuantile(p float64) float64 {
	if p <= 0 {
		return math.Inf(-1)
	}
	if p >= 1 {
		return math.Inf(1)
	}
	a := []float64{-3.969683028665376e+01, 2.209460984245205e+02, -2.759285104469687e+02,
		1.383577518672690e+02, -3.066479806614716e+01, 2.506628277459239e+00}
	b := []float64{-5.447609879822406e+01, 1.615858368580409e+02, -1.556989798598866e+02,
		6.680131188771972e+01, -1.328068155288572e+01}
	c := []float64{-7.784894002430293e-03, -3.223964580411365e-01, -2.400758277161838e+00,
		-2.549732539343734e+00, 4.374664141464968e+00, 2.938163982698783e+00}
	d := []float64{7.784695709041462e-03, 3.224671290700398e-01, 2.445134137142996e+00, 3.754408661907416e+00}
	const plow, phigh = 0.02425, 1-0.02425

	var x float64
	switch {
	case p < plow:
		q := math.Sqrt(-2 * math.Log(p))
		x = poly(c, q, 5) / (poly(d, q, 3)*q + 1)
	case p <= phigh:
		q := p - 0.5
		r := q * q
		x = poly(a, r, 5) * q / (poly(b, r, 4)*r + 1)
	default:
		q := math.Sqrt(-2 * math.Log(1-p))
		x = -poly(c, q, 5) / (poly(d, q, 3)*q + 1)
	}
	// одно уточнение Ньютона для повышения точности
	e := 0.5*math.Erfc(-x/math.Sqrt2) - p
	u := e * math.Sqrt2 * math.Sqrt(math.Pi) * math.Exp(x*x/2)
	return x - u/(1+x*u/2)
}

// poly — вычисление многочлена coef[0]*z^degree + coef[1]*z^(degree-1) + ... +
// coef[degree] по схеме Горнера (coef[0] — старший коэффициент, как в формулах
// Акклама).
func poly(coef []float64, z float64, degree int) float64 {
	v := coef[0]
	for i := 1; i <= degree; i++ {
		v = v*z + coef[i]
	}
	return v
}

// ConfidenceInterval возвращает двусторонний доверительный интервал оценки
// (Q4): [estimate*(1 - z*cv), estimate*(1 + z*cv)], где z — квантиль нормального
// распределения для уровня доверия cl, cv — коэффициент вариации параметров.
func ConfidenceInterval(estimate, cv, cl float64) (lo, hi float64) {
	if estimate <= 0 {
		return 0, 0
	}
	z := NominalQuantile((1 + cl) / 2)
	margin := z * cv
	lo = math.Max(0, estimate*(1-margin))
	hi = estimate * (1 + margin)
	return lo, hi
}

// Project выполняет проецирование спецификации на горизонт планирования (Q5):
// пиковая QPS и объём данных/рабочий набор растут согласно заданным темпам.
// Возвращает PreparedSpec, по которому затем считается потребность на конец
// горизонта.
func Project(ps config.PreparedSpec) config.PreparedSpec {
	months := float64(ps.HorizonMonths)
	out := ps

	out.PeakQPS = ForecastGrowth(ps.PeakQPS, ps.QPSGrowthPercentPerYear, months)
	out.WriteQPS = out.PeakQPS * ps.WriteRatio
	out.ReadQPS = out.PeakQPS * ps.ReadRatio

	// Данные и рабочий набор растут по темпу роста данных.
	out.TotalDataSizeGB = ForecastGrowth(ps.TotalDataSizeGB, ps.DataGrowthPercentPerYear, months)
	out.WorkingSetGB = math.Min(
		ForecastGrowth(ps.WorkingSetGB, ps.DataGrowthPercentPerYear, months),
		out.TotalDataSizeGB,
	)
	// WAL масштабируется пропорционально росту записи.
	if ps.PeakQPS > 0 {
		out.WALRateMBs = ps.WALRateMBs * (out.PeakQPS / ps.PeakQPS)
	}
	return out
}

// IntervalVector вычисляет доверительные интервалы для каждого компонента
// ресурсного вектора на заданном доверительном уровне и коэффициенте вариации.
type Interval struct {
	Lo, Hi float64
}

// ConfidenceVector возвращает понижнюю/верхнюю границы для всех компонентов.
func ConfidenceVector(v model.ResourceVector, cv, cl float64) (lo, hi model.ResourceVector) {
	lo.VCPU, hi.VCPU = ciI64(v.VCPU, cv, cl)
	lo.RAMMB, hi.RAMMB = ciI64(v.RAMMB, cv, cl)
	lo.DiskGB, hi.DiskGB = ciI64(v.DiskGB, cv, cl)
	lo.DiskIOPS, hi.DiskIOPS = ciI64(v.DiskIOPS, cv, cl)
	lo.DiskThroughputMBs, hi.DiskThroughputMBs = ciF(v.DiskThroughputMBs, cv, cl)
	lo.WALRateMBs, hi.WALRateMBs = ciF(v.WALRateMBs, cv, cl)
	return lo, hi
}

func ciI64(x int64, cv, cl float64) (int64, int64) {
	l, h := ConfidenceInterval(float64(x), cv, cl)
	return int64(math.Round(l)), int64(math.Round(h))
}

func ciF(x, cv, cl float64) (float64, float64) {
	return ConfidenceInterval(x, cv, cl)
}
