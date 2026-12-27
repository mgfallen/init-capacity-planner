package agent_client

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.uber.org/mock/gomock"

	capacitypb "github.com/mgfallen/init-capacity-planner/api/gen"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestGRPCClient_Info(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		setup    func(s *Setup)
		wantName string
		wantErr  string
	}{
		{
			name: "default model",
			setup: func(s *Setup) {
				s.EXPECT().Info(gomock.Any(), &capacitypb.PolicyInfoRequest{}).
					Return(&capacitypb.PolicyInfo{
						Name: "fake", HeadroomFraction: 0.2, StateSchema: "v1",
						ActionRatios: []float64{1, 0.5}, Ready: true,
					}, nil)
			},
			wantName: "fake",
		},
		{
			name: "named model",
			setup: func(s *Setup) {
				s.client.policyName = "cql"
				s.EXPECT().Info(gomock.Any(), &capacitypb.PolicyInfoRequest{PolicyName: "cql"}).
					Return(&capacitypb.PolicyInfo{
						Name: "cql", HeadroomFraction: 0.2, StateSchema: "v1",
						ActionRatios: []float64{1, 0.5}, Ready: true,
					}, nil)
			},
			wantName: "cql",
		},
		{
			name: "grpc error",
			setup: func(s *Setup) {
				s.EXPECT().Info(gomock.Any(), gomock.Any()).
					Return(nil, errors.New("boom"))
			},
			wantErr: "policy Info",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := MustSetup(t)
			tt.setup(s)

			info, err := s.client.Info(context.Background())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if info.Name != tt.wantName || info.HeadroomFraction != 0.2 {
				t.Fatalf("unexpected info: %+v", info)
			}
		})
	}
}

func TestGRPCClient_Decide(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		setup   func(s *Setup)
		wantErr string
	}{
		{
			name: "ok",
			setup: func(s *Setup) {
				s.EXPECT().Decide(gomock.Any(), gomock.Any()).
					Return(&capacitypb.PolicyResponse{Ratio: 0.5, Valid: true}, nil)
			},
		},
		{
			name: "invalid ratio",
			setup: func(s *Setup) {
				s.EXPECT().Decide(gomock.Any(), gomock.Any()).
					Return(&capacitypb.PolicyResponse{Ratio: 1.5, Valid: true}, nil)
			},
			wantErr: "invalid ratio",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := MustSetup(t)
			tt.setup(s)

			decision, err := s.client.Decide(context.Background(), State{Slack: 0.4},
				model.ResourceVector{VCPU: 10}, model.TestMetrics{}, 100, 80)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Decide: %v", err)
			}
			if decision.Ratio != 0.5 || !decision.Valid {
				t.Fatalf("unexpected decision: %+v", decision)
			}
		})
	}
}

func TestGRPCClient_Observe(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		setup   func(s *Setup)
		wantErr string
	}{
		{
			name: "ok",
			setup: func(s *Setup) {
				s.EXPECT().Observe(gomock.Any(), gomock.Any()).
					Return(&capacitypb.ObserveResponse{Samples: 1}, nil)
			},
		},
		{
			name: "grpc error",
			setup: func(s *Setup) {
				s.EXPECT().Observe(gomock.Any(), gomock.Any()).
					Return(nil, errors.New("boom"))
			},
			wantErr: "policy Observe",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := MustSetup(t)
			tt.setup(s)

			n, err := s.client.Observe(context.Background(), Observation{Action: 1, Reward: 1})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}
			if n != 1 {
				t.Fatalf("samples = %d, want 1", n)
			}
		})
	}
}
