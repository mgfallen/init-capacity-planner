package capacity

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
	"github.com/mgfallen/init-capacity-planner/pkg/agent_client"
	"go.uber.org/mock/gomock"
)

func TestHeadroomVector(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 100, RAMMB: 10000, DiskGB: 500, DiskIOPS: 1000}
	tests := []struct {
		name  string
		ratio float64
		head  float64
		want  model.ResourceVector
	}{
		{
			name: "applies headroom", ratio: 1, head: 0.2,
			want: model.ResourceVector{VCPU: 120, RAMMB: 12000, DiskGB: 500, DiskIOPS: 1200},
		},
		{
			name: "negative falls back to base", ratio: -1, head: -1,
			want: base,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := HeadroomVector(base, tt.ratio, tt.head); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestActionIndex(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		ratios []float64
		ratio  float64
		want   int32
	}{
		{name: "exact", ratios: []float64{1, 0.5}, ratio: 0.5, want: 1},
		{name: "nearest", ratios: []float64{1, 0.5}, ratio: 0.6, want: 1},
		{name: "empty", ratio: 0.5, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ActionIndex(tt.ratios, tt.ratio); got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRatioVector(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 100, RAMMB: 10000, DiskGB: 500, DiskIOPS: 1000}
	rec := model.ResourceVector{VCPU: 116, RAMMB: 11600, DiskGB: 520, DiskIOPS: 1160}
	tests := []struct {
		name  string
		ratio float64
		want  model.ResourceVector
	}{
		{name: "base", ratio: 0, want: base},
		{name: "recommended", ratio: 1, want: rec},
		{
			name: "middle", ratio: 0.5,
			want: model.ResourceVector{VCPU: 108, RAMMB: 10800, DiskGB: 510, DiskIOPS: 1080},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := RatioVector(base, rec, tt.ratio); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestValidatePlan(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 100, RAMMB: 1000, DiskGB: 100, DiskIOPS: 1000}
	rec := model.ResourceVector{VCPU: 116, RAMMB: 1160, DiskGB: 100, DiskIOPS: 1160}
	tests := []struct {
		name    string
		final   model.ResourceVector
		up      transformer.UpscaledReport
		metrics model.TestMetrics
		want    string
	}{
		{name: "balanced", final: rec, up: transformer.UpscaledReport{ProdSlaMet: true}, want: "balanced"},
		{
			name:  "overprovisioned",
			final: model.ResourceVector{VCPU: 150, RAMMB: 1000, DiskGB: 100, DiskIOPS: 1000},
			up:    transformer.UpscaledReport{ProdSlaMet: true},
			want:  "overprovisioned",
		},
		{
			name:  "underprovisioned",
			final: model.ResourceVector{VCPU: 90, RAMMB: 1000, DiskGB: 100, DiskIOPS: 1000},
			up:    transformer.UpscaledReport{ProdSlaMet: true},
			want:  "underprovisioned",
		},
		{
			name:  "sla violated",
			final: rec,
			up:    transformer.UpscaledReport{ProdSlaMet: false},
			want:  "underprovisioned",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ValidatePlan(tt.final, base, rec, tt.up, tt.metrics).Verdict; got != tt.want {
				t.Fatalf("verdict = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDecidePolicy(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 10, RAMMB: 1000, DiskGB: 100, DiskIOPS: 100}
	rec := model.ResourceVector{VCPU: 20, RAMMB: 2000, DiskGB: 200, DiskIOPS: 200}
	state := agent_client.State{Slack: 0.5, Headroom: 0.2, GrowthIdx: 1, CPUUtil: 0.5}
	info := agent_client.Info{
		Name: "fake", Version: "1", StateSchema: "v1",
		HeadroomFraction: 0.2, Ready: true, ActionRatios: []float64{1.0, 0.5},
	}
	tests := []struct {
		name        string
		setup       func(s *Setup) Options
		wantVCPU    int64
		wantSamples int64
	}{
		{
			name: "ratio one observes",
			setup: func(s *Setup) Options {
				s.EXPECT().Decide(gomock.Any(), gomock.Any(), base, model.TestMetrics{}, 100.0, 50.0).
					Return(agent_client.Decision{Ratio: 1, PolicyName: "fake", ModelVersion: "1", Valid: true}, nil)
				s.EXPECT().Observe(gomock.Any(), gomock.Any()).Return(int64(1), nil)
				return Options{PolicyTimeout: time.Second}
			},
			wantVCPU: 20, wantSamples: 1,
		},
		{
			name: "ratio half without observe",
			setup: func(s *Setup) Options {
				s.EXPECT().Decide(gomock.Any(), gomock.Any(), base, model.TestMetrics{}, 100.0, 50.0).
					Return(agent_client.Decision{Ratio: 0.5, PolicyName: "fake", ModelVersion: "1", Valid: true}, nil)
				return Options{PolicyTimeout: time.Second, DisableObserve: true}
			},
			wantVCPU: 15,
		},
		{
			name: "decide error skips observe",
			setup: func(s *Setup) Options {
				s.EXPECT().Decide(gomock.Any(), gomock.Any(), base, model.TestMetrics{}, 100.0, 50.0).
					Return(agent_client.Decision{}, errors.New("policy down"))
				return Options{PolicyTimeout: time.Second}
			},
			wantVCPU: 10,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := MustSetup(t)
			opts := tt.setup(s)
			plan, report := decidePolicy(context.Background(), opts, "remote", s.MockPolicy,
				info, state, base, base, rec, model.TestMetrics{}, 100, 50, 0.2, "profile")

			if plan.Vector.VCPU != tt.wantVCPU {
				t.Fatalf("vcpu = %d, want %d", plan.Vector.VCPU, tt.wantVCPU)
			}
			if report.Samples != tt.wantSamples {
				t.Fatalf("samples = %d, want %d", report.Samples, tt.wantSamples)
			}
		})
	}
}

func TestFeatures(t *testing.T) {
	t.Parallel()

	base := model.ResourceVector{VCPU: 100, RAMMB: 1000, DiskIOPS: 1000}
	rec := model.ResourceVector{VCPU: 120, RAMMB: 1200, DiskIOPS: 1200}
	tests := []struct {
		name      string
		metrics   model.TestMetrics
		headroom  float64
		util      float64
		wantSlack float64
		wantCPU   float64
		wantHead  float64
	}{
		{
			name: "observed cpu", metrics: model.TestMetrics{P95LatencyMs: 120},
			headroom: 0.2, util: 0.65, wantSlack: 0.5, wantCPU: 0.65, wantHead: 0.2,
		},
		{
			name: "derived headroom", metrics: model.TestMetrics{},
			util: 0.65, wantSlack: 0.5, wantCPU: 0.65, wantHead: 0.2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			state := Features(base, rec, tt.metrics, 100, 50, tt.headroom, tt.util)
			if state.Slack != tt.wantSlack || state.CPUUtil != tt.wantCPU ||
				state.GrowthIdx != 1 || math.Abs(state.Headroom-tt.wantHead) > 1e-9 {
				t.Fatalf("unexpected features: %+v", state)
			}
		})
	}
}

func TestPolicyReport_MarkColdStart(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		info      agent_client.Info
		samples   int64
		wantCold  bool
		wantHist  int64
		wantSynth int64
	}{
		{
			name:      "heuristic_is_cold",
			info:      agent_client.Info{Metadata: map[string]string{"cold_start": "heuristic"}},
			samples:   3,
			wantCold:  true,
			wantSynth: 3,
		},
		{
			name:      "trained_is_not_cold",
			info:      agent_client.Info{Metadata: map[string]string{"cold_start": "disabled"}},
			samples:   3,
			wantCold:  false,
			wantSynth: 3,
		},
		{name: "missing_metadata_is_cold", samples: 0, wantCold: true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			report := PolicyReport{Samples: tc.samples}
			report.MarkColdStart(tc.info)
			if report.ColdStart != tc.wantCold {
				t.Fatalf("cold_start = %v, want %v", report.ColdStart, tc.wantCold)
			}
			if report.HistorySamples != tc.wantHist || report.SyntheticSamples != tc.wantSynth {
				t.Fatalf("samples = history:%d synthetic:%d, want history:%d synthetic:%d",
					report.HistorySamples, report.SyntheticSamples, tc.wantHist, tc.wantSynth)
			}
		})
	}
}
