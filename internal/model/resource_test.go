package model

import "testing"

// TestSafeFloorTable — табличный параллельный тест Safety Override (Блок 7):
// итоговый вектор не может опускаться ниже базовой нижней границы ни по
// одному компоненту.
func TestSafeFloorTable(t *testing.T) {
	cases := []struct {
		name  string
		final ResourceVector
		base  ResourceVector
		want  ResourceVector
	}{
		{
			name:  "agent_greedy_all_components",
			final: ResourceVector{VCPU: 1, RAMMB: 128, DiskGB: 5, DiskIOPS: 50, DiskThroughputMBs: 1},
			base:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, DiskThroughputMBs: 100},
			want:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, DiskThroughputMBs: 100},
		},
		{
			name:  "agent_above_base_passes_through",
			final: ResourceVector{VCPU: 12, RAMMB: 4096, DiskGB: 120, DiskIOPS: 900, DiskThroughputMBs: 200},
			base:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, DiskThroughputMBs: 100},
			want:  ResourceVector{VCPU: 12, RAMMB: 4096, DiskGB: 120, DiskIOPS: 900, DiskThroughputMBs: 200},
		},
		{
			name:  "partial_cpu_below",
			final: ResourceVector{VCPU: 8, RAMMB: 4096, DiskGB: 120, DiskIOPS: 800, DiskThroughputMBs: 100},
			base:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, DiskThroughputMBs: 100},
			want:  ResourceVector{VCPU: 10, RAMMB: 4096, DiskGB: 120, DiskIOPS: 800, DiskThroughputMBs: 100},
		},
		{
			name:  "wal_zero_base_keeps_zero",
			final: ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, WALRateMBs: 0},
			base:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, WALRateMBs: 0},
			want:  ResourceVector{VCPU: 10, RAMMB: 2048, DiskGB: 100, DiskIOPS: 800, WALRateMBs: 0},
		},
	}

	for _, tc := range cases {
		tc := tc // фиксация для параллельных подтестов
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SafeFloor(tc.final, tc.base); got != tc.want {
				t.Fatalf("SafeFloor(%+v, %+v) = %+v, want %+v", tc.final, tc.base, got, tc.want)
			}
		})
	}
}
