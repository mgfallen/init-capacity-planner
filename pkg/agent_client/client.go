// Package agent_client реализует порт внешней policy-политики.
package agent_client

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	capacitypb "github.com/mgfallen/init-capacity-planner/api/gen"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// State — признаки состояния; схема v1 общая с ml_service.
type State struct {
	Slack     float64
	Headroom  float64
	GrowthIdx float64
	CPUUtil   float64
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Info — метаданные выбранной модели.
type Info struct {
	Name             string
	Version          string
	StateSchema      string
	ActionRatios     []float64
	HeadroomFraction float64
	Ready            bool
	Samples          int64
	Description      string
	Metadata         map[string]string
}

// Decision — решение политики. Go сам превращает ratio в ресурсный вектор.
type Decision struct {
	Ratio        float64
	Reward       float64
	PolicyName   string
	ModelVersion string
	Diagnostics  []string
	Valid        bool
}

// Policy — контракт policy-сервиса.
type Policy interface {
	Info(ctx context.Context) (Info, error)
	Decide(ctx context.Context, state State, base model.ResourceVector,
		metrics model.TestMetrics, targetP95, upscaledP95 float64) (Decision, error)
	Observe(ctx context.Context, observation Observation) (int64, error)
	Close() error
}

// Observation — переход для онлайн-обучения.
type Observation struct {
	State     State
	Action    int32
	Reward    float64
	NextState State
	Done      bool
	Month     int32
	Policy    string
	Profile   string
}

// LocalPolicy — детерминированный fallback без внешнего сервиса.
type LocalPolicy struct{}

func (LocalPolicy) Info(context.Context) (Info, error) {
	return Info{
		Name:         "local",
		Version:      "base-vector-pass-through",
		StateSchema:  "v1",
		ActionRatios: []float64{0, 0.55, 0.70, 0.85, 1.00},
		Ready:        true,
		Description:  "base-vector pass-through; no external model",
	}, nil
}

func (LocalPolicy) Decide(_ context.Context, _ State, base model.ResourceVector,
	metrics model.TestMetrics, targetP95, _ float64) (Decision, error) {
	return Decision{
		Ratio:        0,
		Reward:       ComputeReward(base, base, metrics, targetP95),
		PolicyName:   "local",
		ModelVersion: "base-vector-pass-through",
		Diagnostics:  []string{"external policy disabled"},
		Valid:        true,
	}, nil
}

func (LocalPolicy) Observe(context.Context, Observation) (int64, error) { return 0, nil }
func (LocalPolicy) Close() error                                        { return nil }

// GRPCClient — клиент CapacityPolicy; policyName выбирает модель.
type GRPCClient struct {
	conn       *grpc.ClientConn
	stub       capacitypb.CapacityPolicyClient
	policyName string
}

// NewGRPCNamed создаёт соединение с выбранной моделью.
func NewGRPCNamed(addr, policyName string) (*GRPCClient, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		return nil, fmt.Errorf("dial policy service %q: %w", addr, err)
	}
	return &GRPCClient{
		conn: conn, stub: capacitypb.NewCapacityPolicyClient(conn),
		policyName: policyName,
	}, nil
}

var (
	remoteMu sync.Mutex
	remotes  = map[string]*GRPCClient{}
)

// SharedNamed возвращает переиспользуемый клиент по адресу и имени модели.
func SharedNamed(addr, policyName string) (Policy, error) {
	key := addr + "\x00" + policyName
	remoteMu.Lock()
	defer remoteMu.Unlock()
	if c, ok := remotes[key]; ok {
		return c, nil
	}
	c, err := NewGRPCNamed(addr, policyName)
	if err != nil {
		return nil, err
	}
	remotes[key] = c
	return c, nil
}

func (c *GRPCClient) Info(ctx context.Context) (Info, error) {
	resp, err := c.stub.Info(ctx, &capacitypb.PolicyInfoRequest{PolicyName: c.policyName})
	if err != nil {
		return Info{}, fmt.Errorf("policy Info: %w", err)
	}
	return Info{
		Name:             resp.GetName(),
		Version:          resp.GetVersion(),
		StateSchema:      resp.GetStateSchema(),
		ActionRatios:     append([]float64(nil), resp.GetActionRatios()...),
		HeadroomFraction: resp.GetHeadroomFraction(),
		Ready:            resp.GetReady(),
		Samples:          resp.GetSamples(),
		Description:      resp.GetDescription(),
		Metadata:         cloneMap(resp.GetMetadata()),
	}, nil
}

func (c *GRPCClient) Decide(ctx context.Context, state State, base model.ResourceVector,
	metrics model.TestMetrics, targetP95, upscaledP95 float64) (Decision, error) {
	resp, err := c.stub.Decide(ctx, &capacitypb.PolicyRequest{
		PolicyName:           c.policyName,
		Base:                 toProtoVector(base),
		Metrics:              toProtoMetrics(metrics),
		TargetP95LatencyMs:   targetP95,
		UpscaledP95LatencyMs: upscaledP95,
		State:                toProtoState(state),
	})
	if err != nil {
		return Decision{}, fmt.Errorf("policy Decide: %w", err)
	}
	ratio := resp.GetRatio()
	if math.IsNaN(ratio) || ratio < 0 || ratio > 1 {
		return Decision{}, fmt.Errorf("policy returned invalid ratio %v", ratio)
	}
	return Decision{
		Ratio:        ratio,
		Reward:       resp.GetReward(),
		PolicyName:   resp.GetPolicyName(),
		ModelVersion: resp.GetModelVersion(),
		Diagnostics:  append([]string(nil), resp.GetDiagnostics()...),
		Valid:        resp.GetValid(),
	}, nil
}

func (c *GRPCClient) Observe(ctx context.Context, o Observation) (int64, error) {
	name := o.Policy
	if name == "" {
		name = c.policyName
	}
	resp, err := c.stub.Observe(ctx, &capacitypb.Observation{
		State:      toProtoState(o.State),
		Action:     o.Action,
		Reward:     o.Reward,
		NextState:  toProtoState(o.NextState),
		Done:       o.Done,
		Month:      o.Month,
		PolicyName: name,
		Profile:    o.Profile,
	})
	if err != nil {
		return 0, fmt.Errorf("policy Observe: %w", err)
	}
	return resp.GetSamples(), nil
}

func (c *GRPCClient) Close() error { return c.conn.Close() }

func cloneMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func toProtoState(s State) *capacitypb.PolicyState {
	return &capacitypb.PolicyState{
		Slack:     clamp01(s.Slack),
		Headroom:  clamp01(s.Headroom),
		GrowthIdx: clamp01(s.GrowthIdx),
		CpuUtil:   clamp01(s.CPUUtil),
	}
}

func toProtoVector(v model.ResourceVector) *capacitypb.ResourceVector {
	return &capacitypb.ResourceVector{
		Vcpu: v.VCPU, RamMb: v.RAMMB, DiskGb: v.DiskGB, DiskIops: v.DiskIOPS,
		DiskThroughputMbps: v.DiskThroughputMBs, WalRateMbs: v.WALRateMBs,
	}
}

func toProtoMetrics(m model.TestMetrics) *capacitypb.TestMetrics {
	return &capacitypb.TestMetrics{
		P95LatencyMs: m.P95LatencyMs, CpuUtilPercent: m.CPUUtilPercent,
		RamUsagePercent: m.RAMUsagePercent, CacheHitRatio: m.CacheHitRatio,
		Qps: m.QPS, TxThroughput: m.TxThroughput,
		MeanLatencyMs: m.MeanLatencyMs, ErrorsPct: m.ErrorsPct,
	}
}
