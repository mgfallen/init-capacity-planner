package config

import (
	"math"
	"testing"
)

// TestParseReadWriteRatioTable — табличный параллельный тест разбора профиля
// «80:20» в точные доли (Блок 2).
func TestParseReadWriteRatioTable(t *testing.T) {
	cases := []struct {
		name      string
		expr      string
		wantRead  float64
		wantWrite float64
		wantErr   bool
	}{
		{"classic_8020", "80:20", 0.8, 0.2, false},
		{"classic_7030", "70:30", 0.7, 0.3, false},
		{"slash_sep", "50/50", 0.5, 0.5, false},
		{"spaces", " 90 : 10 ", 0.9, 0.1, false},
		{"reverse_2080", "20:80", 0.2, 0.8, false},
		{"empty_defaults", "", 0.8, 0.2, false},
		{"garbage", "banana", 0, 0, true},
		{"zero_sum", "0:0", 0, 0, true},
		{"missing_rhs", "100", 0, 0, true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ps := &PreparedSpec{ReadRatio: 0.8, WriteRatio: 0.2}
			err := ps.parseReadWriteRatio(tc.expr)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.expr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseReadWriteRatio(%q): %v", tc.expr, err)
			}
			if math.Abs(ps.ReadRatio-tc.wantRead) > 1e-9 || math.Abs(ps.WriteRatio-tc.wantWrite) > 1e-9 {
				t.Fatalf("expr %q -> read=%v write=%v, want read=%v write=%v",
					tc.expr, ps.ReadRatio, ps.WriteRatio, tc.wantRead, tc.wantWrite)
			}
		})
	}
}

// TestNormalizeInvariantsTable — табличный параллельный тест инвариантов
// нормализации: рабочий набор не больше общего объёма данных, все ключевые
// величины положительны.
func TestNormalizeInvariantsTable(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*RawSpec)
	}{
		{"base_profile", func(*RawSpec) {}},
		{"high_retention", func(rs *RawSpec) { rs.SchemaAndGrowth.RetentionDays = 730 }},
		{"heavy_writes", func(rs *RawSpec) { rs.WorkloadCharacteristics.ReadWriteRatio = "50:50" }},
		{"dense_zipf", func(rs *RawSpec) { rs.WorkloadCharacteristics.ZipfAlpha = 1.6 }},
		{"full_partitions", func(rs *RawSpec) { rs.PartitioningStrategy.ActivePartitionsCount = 52 }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rs := sampleRawSpec()
			tc.mut(&rs)
			ps, err := Normalize(rs)
			if err != nil {
				t.Fatalf("Normalize: %v", err)
			}
			if ps.WorkingSetGB <= 0 || ps.TotalDataSizeGB <= 0 || ps.WALRateMBs < 0 {
				t.Fatalf("non-positive derived metrics: %+v", ps)
			}
			if ps.WorkingSetGB > ps.TotalDataSizeGB {
				t.Fatalf("working set %v exceeds total data %v", ps.WorkingSetGB, ps.TotalDataSizeGB)
			}
			// Доли чтения/записи нормированы.
			if math.Abs(ps.ReadRatio+ps.WriteRatio-1.0) > 1e-9 {
				t.Fatalf("ratios do not sum to 1: %v + %v", ps.ReadRatio, ps.WriteRatio)
			}
		})
	}
}
