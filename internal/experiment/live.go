// Live-валидация downscaler: масштабная инвариантность реальных микробенчей
// (colima). Проверяем, что нормализованные метрики (P95, TPS на ядро) стабильны
// при смене масштаба и что порядок профилей по этим метрикам не переставляется
// между масштабами — иначе рекомендация хрупка («дичь»).
package experiment

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
)

// LiveRow — одна строка замера микро-бенча на каком-то масштабе.
type LiveRow struct {
	Profile string
	Scale   float64 // коэффициент сжатия (0..1); 1 = базовый масштаб
	TPS     float64
	P95MS   float64
	CPU     float64 // утилизация, % (0..100)
	RAM     float64 // утилизация, %
}

// LoadLiveTSV читает TSV: profile scale tps p95 cpu ram (числа через таб).
func LoadLiveTSV(path string) ([]LiveRow, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var rows []LiveRow
	for ln, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 5 {
			return nil, fmt.Errorf("line %d: want profile scale tps p95 cpu ram, got %q", ln+1, line)
		}
		r := LiveRow{Profile: f[0]}
		if r.Scale, err = strconv.ParseFloat(f[1], 64); err != nil {
			return nil, fmt.Errorf("line %d scale: %w", ln+1, err)
		}
		if r.TPS, err = strconv.ParseFloat(f[2], 64); err != nil {
			return nil, fmt.Errorf("line %d tps: %w", ln+1, err)
		}
		if r.P95MS, err = strconv.ParseFloat(f[3], 64); err != nil {
			return nil, fmt.Errorf("line %d p95: %w", ln+1, err)
		}
		if r.CPU, err = strconv.ParseFloat(f[4], 64); err != nil {
			return nil, fmt.Errorf("line %d cpu: %w", ln+1, err)
		}
		if len(f) >= 6 {
			r.RAM, _ = strconv.ParseFloat(f[5], 64)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// ScaleStat — стабильность метрик одного профиля между масштабами.
type ScaleStat struct {
	Profile    string
	Scales     int
	P95CV      float64 // коэффициент вариации P95 по масштабам (0..)
	TPSPerCoreCV float64
}

// ScaleStats для каждого профиля считает CV нормализованных метрик по масштабам.
func ScaleStats(rows []LiveRow) []ScaleStat {
	perProfile := map[string][]LiveRow{}
	for _, r := range rows {
		perProfile[r.Profile] = append(perProfile[r.Profile], r)
	}
	names := make([]string, 0, len(perProfile))
	for n := range perProfile {
		names = append(names, n)
	}
	sort.Strings(names)

	var out []ScaleStat
	for _, n := range names {
		rr := perProfile[n]
		if len(rr) < 2 {
			continue
		}
		var ps, ts []float64
		for _, r := range rr {
			ps = append(ps, r.P95MS)
			tpc := 0.0
			if r.CPU > 0 {
				tpc = r.TPS / (r.CPU / 100.0) // TPS в пересчёте на «загруженное» ядро
			}
			ts = append(ts, tpc)
		}
		out = append(out, ScaleStat{
			Profile:      n,
			Scales:       len(rr),
			P95CV:        cv(ps),
			TPSPerCoreCV: cv(ts),
		})
	}
	return out
}

// CrossScaleRank — Kendall tau-b между порядком профилей по P95 на минимальном
// и максимальном масштабе. Высокое значение = downscale не переставляет порядок
// оценки (ключевой гарант валидности ранжирования).
func CrossScaleRank(rows []LiveRow) (float64, error) {
	byScale := map[float64]map[string]float64{}
	for _, r := range rows {
		if byScale[r.Scale] == nil {
			byScale[r.Scale] = map[string]float64{}
		}
		byScale[r.Scale][r.Profile] = r.P95MS
	}
	if len(byScale) < 2 {
		return 0, fmt.Errorf("need >=2 distinct scales for cross-scale rank")
	}
	scales := make([]float64, 0, len(byScale))
	for s := range byScale {
		scales = append(scales, s)
	}
	sort.Float64s(scales)
	lo, hi := scales[0], scales[len(scales)-1]
	return crossRank(byScale[lo], byScale[hi])
}

func crossRank(a, b map[string]float64) (float64, error) {
	var keys []string
	for k := range a {
		if _, ok := b[k]; ok {
			keys = append(keys, k)
		}
	}
	if len(keys) < 2 {
		return 0, fmt.Errorf("not enough shared profiles across scales")
	}
	sort.Strings(keys)
	var x, y []float64
	for _, k := range keys {
		x = append(x, a[k])
		y = append(y, b[k])
	}
	return KendallTauB(x, y), nil
}

// cv — коэффициент вариации (std/mean), NaN-safe.
func cv(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	m := mean(v)
	if m == 0 {
		return 0
	}
	var s float64
	for _, x := range v {
		s += (x - m) * (x - m)
	}
	return math.Sqrt(s/float64(len(v))) / m
}
