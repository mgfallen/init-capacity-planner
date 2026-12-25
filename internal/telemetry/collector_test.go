package telemetry

import "testing"

func TestCPUPercent(t *testing.T) {
	tests := []struct {
		name     string
		deltaNS  float64
		nanoCPUs int64
		duration int
		want     float64
	}{
		{name: "one of two cores", deltaNS: 30e9, nanoCPUs: 2e9, duration: 30, want: 50},
		{name: "two cores saturated", deltaNS: 60e9, nanoCPUs: 2e9, duration: 30, want: 100},
		{name: "no delta", deltaNS: 0, nanoCPUs: 2e9, duration: 30, want: 0},
		{name: "no limit", deltaNS: 30e9, nanoCPUs: 0, duration: 30, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cpuPercent(tt.deltaNS, tt.nanoCPUs, tt.duration); got != tt.want {
				t.Fatalf("cpuPercent() = %v, want %v", got, tt.want)
			}
		})
	}
}
