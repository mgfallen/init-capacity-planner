package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// validRawSpec — минимально корректная спецификация для проверок Validate.
func validRawSpec() RawSpec {
	rs := sampleRawSpec()
	rs.APIVersion = APIVersionV1
	rs.Kind = KindCapacitySpec
	return rs
}

func TestParseRejectsUnknownFields(t *testing.T) {
	const spec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 100
  peak_qps_typo: 5
`
	_, err := Parse([]byte(spec))
	if err == nil || !strings.Contains(err.Error(), "peak_qps_typo") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
}

func TestParseRejectsUnknownModelParam(t *testing.T) {
	const spec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 100
model_params:
  util_target: 0.7
  util_target_typo: 1
`
	_, err := Parse([]byte(spec))
	if err == nil || !strings.Contains(err.Error(), "util_target_typo") {
		t.Fatalf("expected unknown model_params field error, got %v", err)
	}
}

func TestParseRequiresContractVersion(t *testing.T) {
	cases := []struct {
		name string
		spec string
		want string
	}{
		{
			name: "missing_both",
			spec: "workload_characteristics:\n  peak_qps: 100\n",
			want: "apiVersion",
		},
		{
			name: "missing_kind",
			spec: "apiVersion: capacity.ozon.ru/v1\nworkload_characteristics:\n  peak_qps: 100\n",
			want: "kind",
		},
		{
			name: "unsupported_version",
			spec: "apiVersion: capacity.ozon.ru/v2\nkind: CapacitySpec\nworkload_characteristics:\n  peak_qps: 100\n",
			want: "unsupported apiVersion",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.spec))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestValidateSemantics(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*RawSpec)
		want   string
	}{
		{"bad_ratio", func(rs *RawSpec) { rs.WorkloadCharacteristics.ReadWriteRatio = "banana" }, "read_write_ratio"},
		{"zero_qps", func(rs *RawSpec) { rs.WorkloadCharacteristics.PeakQPS = 0 }, "peak_qps"},
		{"mix_out_of_range", func(rs *RawSpec) {
			rs.WorkloadCharacteristics.QueryComplexityMix = QueryComplexityMix{120, 20, 10}
		}, "in [0, 100]"},
		{"confidence_one", func(rs *RawSpec) { rs.Planning.ConfidenceLevel = 1 }, "confidence_level"},
		{"cv_out_of_range", func(rs *RawSpec) { rs.Planning.UncertaintyCV = 1.5 }, "uncertainty_cv"},
		{"negative_horizon", func(rs *RawSpec) { rs.Planning.HorizonMonths = -1 }, "horizon_months"},
		{"sharding_without_count", func(rs *RawSpec) {
			rs.Sharding.Enabled = true
			rs.Sharding.ShardCount = 0
		}, "shard_count"},
		{"bad_distribution", func(rs *RawSpec) { rs.Sharding.Distribution = "modulo" }, "distribution"},
		{"retention_with_data", func(rs *RawSpec) {
			rs.SchemaAndGrowth.DailyNewRecords = 100
			rs.SchemaAndGrowth.RetentionDays = 0
		}, "retention_days"},
		{"active_over_total", func(rs *RawSpec) {
			rs.PartitioningStrategy.TotalPartitionsCount = 4
			rs.PartitioningStrategy.ActivePartitionsCount = 5
		}, "active_partitions_count"},
		{"bad_model_param", func(rs *RawSpec) {
			rs.ModelParams = &ModelParams{UtilTarget: 1.5}
		}, "util_target"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rs := validRawSpec()
			tc.mutate(&rs)
			err := rs.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestModelParamsOverrides(t *testing.T) {
	const spec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 1000
model_params:
  util_target: 0.7
  cache_k: 2.0
  complexity_weights: [1, 2, 3]
`
	rs, err := Parse([]byte(spec))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	got := rs.EffectiveModelParams()
	want := DefaultModelParams()
	if got.UtilTarget != 0.7 {
		t.Fatalf("util_target: got %v, want 0.7", got.UtilTarget)
	}
	if got.CacheK != 2.0 {
		t.Fatalf("cache_k: got %v, want 2.0", got.CacheK)
	}
	if got.ComplexityWeights != [3]float64{1, 2, 3} {
		t.Fatalf("complexity_weights: got %v", got.ComplexityWeights)
	}
	if got.StorageHeadroom != want.StorageHeadroom {
		t.Fatalf("storage_headroom must keep default %v, got %v", want.StorageHeadroom, got.StorageHeadroom)
	}
}

func TestInputHashIsStableAndSensitive(t *testing.T) {
	const spec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 1000
`
	a, err := Parse([]byte(spec))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	b, err := Parse([]byte(spec))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if a.InputHash() != b.InputHash() {
		t.Fatalf("same input must produce same hash: %s != %s", a.InputHash(), b.InputHash())
	}
	c, err := Parse([]byte(strings.Replace(spec, "1000", "1001", 1)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if a.InputHash() == c.InputHash() {
		t.Fatal("different input must produce different hash")
	}
}

// TestExampleSpecsParse — все поставляемые спецификации должны проходить
// строгий разбор и валидацию: примеры не должны расходиться с контрактом.
func TestExampleSpecsParse(t *testing.T) {
	patterns := []string{
		"../../examples/*.yaml",
		"../../examples/profiles/*.yaml",
	}
	var files []string
	for _, p := range patterns {
		m, err := filepath.Glob(p)
		if err != nil {
			t.Fatalf("glob %q: %v", p, err)
		}
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no example specs found")
	}
	for _, path := range files {
		t.Run(filepath.Base(path), func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			if _, err := Parse(data); err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
		})
	}
}
