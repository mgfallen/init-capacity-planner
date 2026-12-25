// Package perfmodel — эмпирическая модель производительности ноды, построенная
// по истории микропрогонов (контур 2 алгоритма v2).
//
// Из замеров {profile, cores, load, tps, p95} строится монотонная зависимость
// P95(tps) для каждого числа ядер, а инверсия CoresFor отвечает на вопрос
// «сколько ядер нужно под заданное число запросов при SLA».
package perfmodel

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"strconv"
)

// Record — одна строка истории стенда (один микропрогон).
type Record struct {
	Profile   string  `json:"profile"`
	Cores     int64   `json:"cores"`
	LoadRatio float64 `json:"load_ratio"`
	TPS       float64 `json:"tps"`
	P95MS     float64 `json:"p95_ms"`
	CPUUtil   float64 `json:"cpu_util"` // 0..100
	RAMUtil   float64 `json:"ram_util"` // 0..100
	CacheHit  float64 `json:"cache_hit"`
}

// Dataset — накопленная история стенда (append-дружелюбна).
type Dataset struct {
	Records []Record `json:"records"`
}

// Add добавляет запись и сортирует по (profile, cores, tps).
func (d *Dataset) Add(r Record) {
	d.Records = append(d.Records, r)
	sort.Slice(d.Records, func(i, j int) bool {
		a, b := d.Records[i], d.Records[j]
		if a.Profile != b.Profile {
			return a.Profile < b.Profile
		}
		if a.Cores != b.Cores {
			return a.Cores < b.Cores
		}
		return a.TPS < b.TPS
	})
}

// Save пишет датасет в JSON.
func (d *Dataset) Save(path string) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// Load читает датасет из JSON.
func Load(path string) (*Dataset, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d Dataset
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// point — точка кривой P95(tps) для одного (profile, cores).
type point struct {
	tps float64
	p95 float64
}

// ProfileModel — интерполированная кривая P95(tps) для одного числа ядер.
type ProfileModel struct {
	Profile string
	Cores   int64
	pts     []point // отсортировано по tps (false: нагрузочный порядок наоборот?)
}

// ModelsByProfile группирует записи датасета в кривые Per (profile, cores).
func ModelsByProfile(ds *Dataset) map[string][]ProfileModel {
	out := map[string][]ProfileModel{}
	seen := map[string]bool{}
	for _, r := range ds.Records {
		if r.TPS <= 0 || r.P95MS <= 0 {
			continue
		}
		key := r.Profile + ":" + strconv.FormatInt(r.Cores, 10)
		if !seen[key] {
			seen[key] = true
			out[r.Profile] = append(out[r.Profile], ProfileModel{Profile: r.Profile, Cores: r.Cores})
		}
		idx := len(out[r.Profile]) - 1
		pm := &out[r.Profile][idx]
		pm.pts = append(pm.pts, point{tps: r.TPS, p95: r.P95MS})
	}
	for _, models := range out {
		sort.Slice(models, func(i, j int) bool { return models[i].Cores < models[j].Cores })
		for i := range models {
			sort.Slice(models[i].pts, func(a, b int) bool { return models[i].pts[a].tps < models[i].pts[b].tps })
			// Изотонизация P95 по tps: реальные наблюдения немонотонны (шум,
			// «провал за седлом»), а физически P95 не обязан убывать по tps.
			// PAVA в log-шкале усредняет инверсии к плато — интерполяция и
			// инверсия CoresFor становятся консервативными и монотонными.
			logs := make([]float64, len(models[i].pts))
			for k, p := range models[i].pts {
				logs[k] = math.Log(p.p95)
			}
			logs = isotonicY(logs)
			for k := range models[i].pts {
				models[i].pts[k].p95 = math.Exp(logs[k])
			}
		}
	}
	return out
}

// isotonicY — изотоническая регрессия (PAVA): монотонно неубывающий выход,
// минимизирующий взвешенный MSE относительно входа.
func isotonicY(y []float64) []float64 {
	n := len(y)
	if n == 0 {
		return nil
	}
	vals := make([]float64, 0, n)
	wt := make([]float64, 0, n) // размер блока
	push := func(v float64) {
		vals = append(vals, v)
		wt = append(wt, 1)
		for len(vals) > 1 && vals[len(vals)-1] < vals[len(vals)-2] {
			// Объединяем два последних нарушающих блока во взвешенное среднее.
			w := wt[len(vals)-2] + wt[len(vals)-1]
			avg := (vals[len(vals)-2]*wt[len(vals)-2] + vals[len(vals)-1]*wt[len(vals)-1]) / w
			vals[len(vals)-2] = avg
			wt[len(vals)-2] = w
			vals = vals[:len(vals)-1]
			wt = wt[:len(wt)-1]
		}
	}
	for _, v := range y {
		push(v)
	}
	out := make([]float64, n)
	idx := 0
	for b := range vals {
		for c := 0; c < int(wt[b]); c++ {
			out[idx] = vals[b]
			idx++
		}
	}
	return out
}

// P95At возвращает оценку P95 (мс) для заданного числа запросов в секунду.
// ok=false означает, что tps превосходит достижимый максимум кривой (сатурация):
// это число ядер физически не тянет такую нагрузку.
func (pm *ProfileModel) P95At(tps float64) (float64, bool) {
	n := len(pm.pts)
	if n == 0 {
		return 0, false
	}
	if tps <= 0 {
		return 0, true
	}
	if tps <= pm.pts[0].tps {
		// Линейная аппроксимация через начало координат до первой точки.
		return pm.pts[0].p95 * (tps / pm.pts[0].tps), true
	}
	// Кусочно-линейная интерполяция в log-log между соседними точками.
	for i := 1; i < n; i++ {
		p0, p1 := pm.pts[i-1], pm.pts[i]
		if tps <= p1.tps {
			return lerpLog(p0, p1, tps), true
		}
	}
	return 0, false // за пределом — сатурация
}

// lerpLog — линейная интерполяция в логарифмических шкалах.
func lerpLog(a, b point, tps float64) float64 {
	la, lb := math.Log(a.tps), math.Log(b.tps)
	lt := math.Log(tps)
	w := (lt - la) / (lb - la)
	return math.Exp(math.Log(a.p95)*(1-w) + math.Log(b.p95)*w)
}

// Need — результат инверсии «сколько ядер под QPS при SLA».
type Need struct {
	Profile string
	QPS     float64
	SLA     float64
	Cores   int64   // минимальное число ядер; 0 — недостижимо ни на одном cores
	P95MS   float64 // оценка P95 на выбранных ядрах; NaN при недостижимости
}

// CoresFor находит минимальное число ядер (из истории), у которого
// P95(qps) <= sla. Возвращает Need{Cores:0} если цель недостижима.
func CoresFor(ds *Dataset, profile string, qps, sla float64) Need {
	need := Need{Profile: profile, QPS: qps, SLA: sla, P95MS: math.NaN()}
	models := ModelsByProfile(ds)
	for _, pm := range models[profile] {
		p95, ok := pm.P95At(qps)
		if ok && p95 <= sla {
			need.Cores = pm.Cores
			need.P95MS = p95
			return need
		}
	}
	return need
}
