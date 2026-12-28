package capacity

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func exampleSpec(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../examples/capacity-spec.yaml")
	if err != nil {
		t.Fatalf("read example spec: %v", err)
	}
	return b
}

func TestPlanYAMLValid(t *testing.T) {
	spec := exampleSpec(t)
	report, elapsed, err := PlanYAML(spec, Options{})
	if err != nil {
		t.Fatalf("PlanYAML: %v", err)
	}
	if elapsed <= 0 {
		t.Fatalf("elapsed = %v, want > 0", elapsed)
	}
	if report.APIVersion != "capacity.ozon.ru/v1" || report.Kind != "CapacitySpec" {
		t.Fatalf("unexpected header: %q/%q", report.APIVersion, report.Kind)
	}
	if report.InputHash == "" {
		t.Fatal("input_hash is empty")
	}
	if report.FinalVector.VCPU <= 0 || report.FinalVector.RAMMB <= 0 || report.FinalVector.DiskGB <= 0 {
		t.Fatalf("final vector is not populated: %+v", report.FinalVector)
	}
	if report.ModelParams.UtilTarget <= 0 {
		t.Fatalf("model params are not populated: %+v", report.ModelParams)
	}
	if report.Sharding["shard_count"] != 8 {
		t.Fatalf("shard_count = %v, want 8", report.Sharding["shard_count"])
	}
}

func TestPlanJSONIsStable(t *testing.T) {
	spec := exampleSpec(t)
	first, _, err := PlanJSON(spec, Options{})
	if err != nil {
		t.Fatalf("PlanJSON: %v", err)
	}
	second, _, err := PlanJSON(spec, Options{})
	if err != nil {
		t.Fatalf("PlanJSON: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("two identical calls produced different JSON")
	}
}

func TestPlanYAMLInvalidSpec(t *testing.T) {
	_, _, err := PlanYAML([]byte("apiVersion: capacity.ozon.ru/v1\nkind: Wrong\n"), Options{})
	if err == nil {
		t.Fatal("expected an error")
	}
	var ce *Error
	if !errors.As(err, &ce) || ce.Kind != KindInvalidSpec {
		t.Fatalf("error = %v, want KindInvalidSpec", err)
	}
}

func TestPlanYAMLFullModeDryRun(t *testing.T) {
	r, _, err := PlanYAML(exampleSpec(t), Options{Mode: ModeFull, DryRun: true})
	if err != nil {
		t.Fatalf("PlanYAML full+dry-run: %v", err)
	}
	if r.FinalVector.VCPU <= 0 {
		t.Fatalf("final vector is empty: %+v", r.FinalVector)
	}
	if r.MicroMetrics.QPS <= 0 {
		t.Fatalf("synthetic micro metrics are empty: %+v", r.MicroMetrics)
	}
}

func TestPlanYAMLFullModeEpisodesUnsupported(t *testing.T) {
	_, _, err := PlanYAML(exampleSpec(t), Options{Mode: ModeFull, DryRun: true, Episodes: 1})
	if err == nil {
		t.Fatal("expected an error")
	}
	var ce *Error
	if !errors.As(err, &ce) || ce.Kind != KindUnsupported {
		t.Fatalf("error = %v, want KindUnsupported", err)
	}
}

// TestPlanFullModeRealMicroTest требует Docker и запускается только по явному
// флагу: CAPACITY_DOCKER_TEST=1 go test ./pkg/capacity -run FullModeReal.
func TestPlanFullModeRealMicroTest(t *testing.T) {
	if os.Getenv("CAPACITY_DOCKER_TEST") == "" {
		t.Skip("set CAPACITY_DOCKER_TEST=1 to run the real Docker micro-test")
	}
	r, elapsed, err := PlanYAML(exampleSpec(t), Options{
		Mode: ModeFull, DryRun: false, Runs: 3, MicroCPU: 2, Timeout: 20 * time.Minute,
	})
	if err != nil {
		t.Fatalf("full plan: %v", err)
	}
	if len(r.MicroSamples) != 3 {
		t.Fatalf("micro samples = %d, want 3", len(r.MicroSamples))
	}
	if r.MicroMetrics.QPS <= 0 {
		t.Fatalf("real micro metrics are empty: %+v", r.MicroMetrics)
	}
	if r.MicroMetrics.P95LatencyMs <= 0 {
		t.Fatalf("p95 is empty: %+v", r.MicroMetrics)
	}
	if r.MicroMetrics.P95Estimated || r.MicroMetrics.P95Samples == 0 {
		t.Fatalf("p95 is not measured from pgbench log: %+v", r.MicroMetrics)
	}
	if r.MicroMetrics.CacheHitRatio < 0 || r.MicroMetrics.CacheHitRatio > 1 {
		t.Fatalf("cache hit ratio out of range: %+v", r.MicroMetrics)
	}
	t.Logf("full plan: elapsed=%s samples=%d qps=%.0f p95=%.2fms cache_hit=%.3f cpu=%.1f%%",
		elapsed, len(r.MicroSamples), r.MicroMetrics.QPS, r.MicroMetrics.P95LatencyMs,
		r.MicroMetrics.CacheHitRatio, r.MicroMetrics.CPUUtilPercent)
}

// TestPlanConcurrentModelParams проверяет, что явные ModelParams не дают
// конкурентным запросам с разными model_params влиять друг на друга.
func TestPlanConcurrentModelParams(t *testing.T) {
	base := string(exampleSpec(t))
	specs := [][]byte{
		[]byte(strings.Replace(base, "util_target: 0.65", "util_target: 0.30", 1)),
		[]byte(strings.Replace(base, "util_target: 0.65", "util_target: 0.90", 1)),
	}
	want := make([]int64, len(specs))
	for i, spec := range specs {
		r, _, err := PlanYAML(spec, Options{})
		if err != nil {
			t.Fatalf("spec %d: %v", i, err)
		}
		want[i] = r.BaseVector.VCPU
	}
	if want[0] == want[1] {
		t.Fatalf("test setup: util_target does not affect vcpu (%d == %d)", want[0], want[1])
	}

	const workers, iterations = 8, 50
	var wg sync.WaitGroup
	errs := make(chan error, workers*iterations)
	for w := 0; w < workers; w++ {
		for it := 0; it < iterations; it++ {
			wg.Add(1)
			go func(spec []byte, idx int) {
				defer wg.Done()
				r, _, err := PlanYAML(spec, Options{})
				if err != nil {
					errs <- err
					return
				}
				if r.BaseVector.VCPU != want[idx] {
					errs <- errors.New("cross-request model params leak: vcpu mismatch")
				}
			}(specs[(w+it)%len(specs)], (w+it)%len(specs))
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// TestPlanMatchesCLI фиксирует совместимость схемы и значений отчёта фасада с
// dry-run-выводом CLI (testdata/cli-dry-run.json).
func TestPlanMatchesCLI(t *testing.T) {
	golden, err := os.ReadFile("testdata/cli-dry-run.json")
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	var want Report
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatalf("unmarshal golden: %v", err)
	}
	got, _, err := PlanYAML(exampleSpec(t), Options{})
	if err != nil {
		t.Fatalf("PlanYAML: %v", err)
	}
	// Сравниваем нормализованные JSON-деревья: порядок ключей и конкретные
	// Go-типы (int vs float64) не должны влиять на результат.
	g, w := normalizeJSON(t, got), normalizeJSON(t, want)
	if !reflect.DeepEqual(g, w) {
		gb, _ := json.MarshalIndent(g, "", "  ")
		wb, _ := json.MarshalIndent(w, "", "  ")
		t.Fatalf("facade report differs from CLI golden:\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}
}

func normalizeJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return roundFloats(out)
}

// roundFloats сглаживает последние биты float64: часть отчёта считается
// через математику с плавающей точкой и может отличаться между arm64 и amd64.
// Для сверки схемы и значений точности 1e-9 достаточно.
func roundFloats(v any) any {
	switch v := v.(type) {
	case float64:
		return math.Round(v*1e9) / 1e9
	case []any:
		for i := range v {
			v[i] = roundFloats(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = roundFloats(v[k])
		}
	}
	return v
}

func BenchmarkPlanYAML(b *testing.B) {
	spec, err := os.ReadFile("../../examples/capacity-spec.yaml")
	if err != nil {
		b.Fatalf("read example spec: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := PlanYAML(spec, Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPlanYAMLWithSchema(t *testing.T) {
	t.Parallel()

	spec, err := os.ReadFile("../../examples/schema-spec.yaml")
	if err != nil {
		t.Fatalf("read schema spec: %v", err)
	}
	r, _, err := PlanYAML(spec, Options{})
	if err != nil {
		t.Fatalf("PlanYAML: %v", err)
	}
	if r.SchemaSource != "declared" || r.SchemaHash == "" || r.SchemaTables != 1 || r.SchemaIndexes != 2 {
		t.Fatalf("schema report = source:%q hash:%q tables:%d indexes:%d",
			r.SchemaSource, r.SchemaHash, r.SchemaTables, r.SchemaIndexes)
	}
}
