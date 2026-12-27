package testbench

import (
	"math"
	"testing"
)

// TestMaxConnections — лимит подключений postgres должен учитывать число
// pgbench-клиентов (защита от "too many clients already").
func TestMaxConnections(t *testing.T) {
	cases := []struct {
		override, clients, want int
	}{
		{0, 8, 150},     // дефолт малых клиентов с полом-минимумом
		{0, 300, 364},   // клиенты из микро-масштаба (spec 2000 conns / 8 шардов)
		{0, 5000, 1000}, // потолок: не раздувать postgres сверх меры
		{500, 300, 500}, // явный override побеждает
	}
	for _, c := range cases {
		if got := maxConnections(c.override, c.clients); got != c.want {
			t.Errorf("maxConnections(%d, %d) = %d, want %d", c.override, c.clients, got, c.want)
		}
	}
}

// TestParsePgbenchTable — табличный параллельный тест разбора вывода pgbench.
func TestParsePgbenchTable(t *testing.T) {
	cases := []struct {
		name       string
		out        string
		wantAvgMS  float64
		wantTPS    float64
		wantP95GTE float64 // ожидаем, что P95 = avg * 1.65 >= этого значения
	}{
		{
			name: "full_output_typical",
			out: `scaling factor: 10
transaction type: <builtin: TPC-B (sort of)>
number of clients: 32
duration: 30 s
number of transactions actually processed: 523054
latency average = 1.829 ms
latency stddev = 3.419 ms
initial connection time = 4.563 ms
tps = 17434.102537 (including connections establishing)
tps = 17437.727831 (excluding connections establishing)`,
			wantAvgMS:  1.829,
			wantTPS:    17437.727831, // основная метрика — «excluding connections establishing» (последняя строка)
			wantP95GTE: 1.829 * 1.65,
		},
		{
			name:       "latency_only",
			out:        "latency average = 5.000 ms\ntps = 1000.000000",
			wantAvgMS:  5.0,
			wantTPS:    1000.0,
			wantP95GTE: 5.0 * 1.65,
		},
		{
			name:       "empty_output_defaults_to_zero",
			out:        "",
			wantAvgMS:  0,
			wantTPS:    0,
			wantP95GTE: 0,
		},
		{
			name:       "non_numeric_is_zero",
			out:        "latency average = N/A ms\ntps = ???",
			wantAvgMS:  0,
			wantTPS:    0,
			wantP95GTE: 0,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parsePgbenchOutput(tc.out)
			if math.Abs(got.AvgLatencyMS-tc.wantAvgMS) > 1e-6 {
				t.Errorf("AvgLatencyMS = %v, want %v", got.AvgLatencyMS, tc.wantAvgMS)
			}
			if math.Abs(got.TPS-tc.wantTPS) > 1e-6 {
				t.Errorf("TPS = %v, want %v", got.TPS, tc.wantTPS)
			}
			const eps = 1e-6
			if got.P95LatencyMS < tc.wantP95GTE-eps {
				t.Errorf("P95LatencyMS = %v, want >= %v", got.P95LatencyMS, tc.wantP95GTE)
			}
		})
	}
}

// TestBuildPgbenchCmds — табличный тест формирования команд pgbench.
func TestBuildPgbenchCmds(t *testing.T) {
	cases := []struct {
		name string
		get  func() []string
		want string // эталон в отформатированном виде
	}{
		{name: "init_scale", get: func() []string { return buildInitCmd(10) }, want: "pgbench -i -s 10 -h 127.0.0.1"},
		{name: "init_default_scale", get: func() []string { return buildInitCmd(0) }, want: "pgbench -i -h 127.0.0.1"},
		{name: "run_defaults", get: func() []string { return buildRunCmd(32, 4, 30) }, want: "pgbench -c 32 -j 4 -T 30 -n -h 127.0.0.1"},
		{name: "run_with_rate", get: func() []string { return buildRunCmdWithRate(32, 4, 30, 1602) }, want: "pgbench -c 32 -j 4 -T 30 -n -R 1602 -h 127.0.0.1"},
		{name: "init_with_user", get: func() []string { return buildInitCmd(10, "cap") }, want: "pgbench -i -s 10 -h 127.0.0.1 -U cap"},
		{name: "run_with_user", get: func() []string { return buildRunCmd(32, 4, 30, "cap") }, want: "pgbench -c 32 -j 4 -T 30 -n -h 127.0.0.1 -U cap"},
		{name: "run_with_rate_and_user", get: func() []string { return buildRunCmdWithRate(32, 4, 30, 1602, "cap") }, want: "pgbench -c 32 -j 4 -T 30 -n -R 1602 -h 127.0.0.1 -U cap"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := stringsJoin(tc.get())
			if got != tc.want {
				t.Fatalf("cmd = %q, want %q", got, tc.want)
			}
		})
	}
}

func stringsJoin(parts []string) string {
	s := ""
	for i, p := range parts {
		if i > 0 {
			s += " "
		}
		s += p
	}
	return s
}

func TestParsePgbenchFailedTransactions(t *testing.T) {
	out := `number of transactions actually processed: 204751
number of failed transactions: 2 (0.001%)
latency average = 43.956 ms
tps = 6825.049276 (without initial connection time)
`
	got := parsePgbenchOutputWithTail(out, 1.65)
	if got.ErrorsRatio != 0.001 {
		t.Fatalf("ErrorsRatio = %v, want 0.001", got.ErrorsRatio)
	}
}
