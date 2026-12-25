package testbench

import (
	"math"
	"testing"
)

func TestParsePgbenchLogAndMeasuredP95(t *testing.T) {
	logText := `0 1 10.000 0
0 2 20.000 0
0 3 30.000 0
0 4 40.000 0
0 5 50.000 0
`
	latencies := parsePgbenchLog(logText)
	if len(latencies) != 5 {
		t.Fatalf("latencies = %d, want 5", len(latencies))
	}
	if got := percentile(latencies, 0.95); math.Abs(got-50) > 1e-9 {
		t.Fatalf("p95 = %v, want 50ms", got)
	}

	pg := parsePgbenchOutputWithLog(
		"latency average = 30.000 ms\ntps = 1000.000000\n",
		logText,
		1.65,
	)
	if pg.P95Estimated {
		t.Fatal("p95 marked estimated despite a transaction log")
	}
	if pg.Samples != 5 {
		t.Fatalf("samples = %d, want 5", pg.Samples)
	}
	if math.Abs(pg.P95LatencyMS-50) > 1e-9 {
		t.Fatalf("p95 latency = %v, want 50ms", pg.P95LatencyMS)
	}
}
