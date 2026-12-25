package perfmodel

import (
	"math"
	"path/filepath"
	"testing"
)

// syntheticHistory создаёт правдоподобный датасет:
// p95 падает с числом ядер и растёт с нагрузкой (квадратично по load).
func syntheticHistory() *Dataset {
	ds := &Dataset{}
	for _, cores := range []int64{2, 4, 8} {
		for _, load := range []float64{0.5, 1.0, 1.5} {
			tps := float64(cores) * 5000.0 * load
			p95 := (80.0 / float64(cores)) * math.Pow(load, 1.5)
			ds.Add(Record{Profile: "p", Cores: cores, LoadRatio: load, TPS: tps, P95MS: p95})
		}
	}
	return ds
}

func TestDatasetRoundtrip(t *testing.T) {
	ds := syntheticHistory()
	path := filepath.Join(t.TempDir(), "hist.json")
	if err := ds.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(got.Records) != len(ds.Records) {
		t.Fatalf("len = %d, want %d", len(got.Records), len(ds.Records))
	}
	for i := range got.Records {
		a, b := got.Records[i], ds.Records[i]
		if a.Profile != b.Profile || a.Cores != b.Cores || a.TPS != b.TPS || a.P95MS != b.P95MS {
			t.Fatalf("record %d mismatch: %+v vs %+v", i, a, b)
		}
	}
}

func TestP95InterpolationPassesThroughPoints(t *testing.T) {
	ds := syntheticHistory()
	models := ModelsByProfile(ds)
	var pm ProfileModel
	for _, m := range models["p"] {
		if m.Cores == 4 {
			pm = m
		}
	}
	if len(pm.pts) < 3 {
		t.Fatalf("need >=3 points for cores=4, got %d", len(pm.pts))
	}
	for _, p := range pm.pts {
		got, ok := pm.P95At(p.tps)
		if !ok {
			t.Fatalf("P95At(%v) not reachable", p.tps)
		}
		if math.Abs(got-p.p95) > 1e-9 {
			t.Fatalf("P95At(%v) = %v, want %v", p.tps, got, p.p95)
		}
	}
}

func TestP95MonotonicInTPS(t *testing.T) {
	ds := syntheticHistory()
	models := ModelsByProfile(ds)
	var pm ProfileModel
	for _, m := range models["p"] {
		if m.Cores == 4 {
			pm = m
		}
	}
	prev := math.Inf(-1)
	for _, tps := range []float64{1000, 5000, 10000, 15000, 20000, 25000} {
		p95, ok := pm.P95At(tps)
		if !ok {
			break
		}
		if p95 < prev {
			t.Fatalf("P95 not monotone at tps=%v: %v < %v", tps, p95, prev)
		}
		prev = p95
	}
}

// TestIsotonicSmoothesDrop — наблюдения немонотонны (шум/«провал за седлом»),
// изотонизация должна дать монотонно неубывающую оценку P95 по tps.
func TestIsotonicSmoothesDrop(t *testing.T) {
	ds := &Dataset{}
	for _, r := range []Record{
		{Profile: "p", Cores: 4, TPS: 1000, P95MS: 5},
		{Profile: "p", Cores: 4, TPS: 2000, P95MS: 3}, // провал ниже левой точки
		{Profile: "p", Cores: 4, TPS: 3000, P95MS: 6},
	} {
		ds.Add(r)
	}
	pm := ModelsByProfile(ds)["p"][0]
	prev := math.Inf(-1)
	for _, tps := range []float64{500, 1000, 1500, 2000, 2500, 3000} {
		p95, ok := pm.P95At(tps)
		if !ok {
			t.Fatalf("P95At(%v) not reachable", tps)
		}
		if p95 < prev {
			t.Fatalf("P95 not monotone at tps=%v: %v < %v", tps, p95, prev)
		}
		prev = p95
	}
	// На уровне точки-провала оценка должна остаться консервативной (>= 3).
	if got, _ := pm.P95At(2000); got < 3 {
		t.Fatalf("на провале оценка занижена: P95At(2000)=%v, want >= 3", got)
	}
}

func TestCoresForMonotonicInQPS(t *testing.T) {
	ds := syntheticHistory()
	prev := int64(0)
	for _, qps := range []float64{3000, 6000, 10000, 14000, 22000} {
		need := CoresFor(ds, "p", qps, 30)
		if need.Cores < prev {
			t.Fatalf("qps=%v gave fewer cores (%d) than smaller qps (%d)", qps, need.Cores, prev)
		}
		prev = need.Cores
	}
}

func TestCoresForStricterSLANeedsMoreOrEqual(t *testing.T) {
	ds := syntheticHistory()
	lax := CoresFor(ds, "p", 10000, 60)
	tight := CoresFor(ds, "p", 10000, 5)
	if tight.Cores < lax.Cores {
		t.Fatalf("stricter SLA gave fewer cores: lax=%d tight=%d", lax.Cores, tight.Cores)
	}
}

func TestCoresForUnreachable(t *testing.T) {
	ds := syntheticHistory()
	// max cores=8, ans tps@load1.5 = 8*5000*1.5 = 60000; qps=80000 недостижим.
	need := CoresFor(ds, "p", 80000, 100)
	if need.Cores != 0 || need.P95MS >= 0 {
		t.Fatalf("unreachable qps must give Cores=0, got %+v", need)
	}
}

func TestCoresForContainsProfile(t *testing.T) {
	ds := syntheticHistory()
	ds.Add(Record{Profile: "q", Cores: 2, LoadRatio: 1, TPS: 10000, P95MS: 10})
	if need := CoresFor(ds, "missing", 10000, 100); need.Cores != 0 {
		t.Fatalf("unknown profile must give 0 cores, got %+v", need)
	}
}
