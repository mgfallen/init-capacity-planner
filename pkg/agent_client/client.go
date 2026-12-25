// Package agent_client реализует Блок 7 (ML/RL Adapter & Policy Update) —
// gRPC-клиент к Python-микросервису CQL. Содержит интерфейс Adjuster,
// реальный gRPC-клиент, детерминированный fallback (LocalPolicy) и правила
// Safety Override, запрещающие сжимать ресурсы ниже базовой нижней границы.
package agent_client

import (
	"context"
	"fmt"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	capacitypb "github.com/mgfallen/init-capacity-planner/api/gen"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// Adjuster — контракт Блока 7: корректировка базового вектора на основе
// метрик микро-теста и целевой задержки SLA.
type Adjuster interface {
	// Adjust возвращает финальный верифицированный вектор ресурсов (Блок 8).
	Adjust(ctx context.Context, base model.ResourceVector, metrics model.TestMetrics,
		targetP95, upscaledP95 float64) (model.FinalCapacityPlan, error)
	// Close освобождает ресурсы клиента.
	Close() error
}

// dialTimeout — максимальное время установления соединения с ml_service.
const dialTimeout = 5 * time.Second

// GRPCClient — клиент к Python-микросервису CQL по gRPC.
type GRPCClient struct {
	conn *grpc.ClientConn
	stub capacitypb.CapacityAgentClient
}

// NewGRPC создаёт подключение к указанному адресу ml_service.
func NewGRPC(addr string) (*GRPCClient, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	conn, err := grpc.DialContext(ctx, addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		return nil, fmt.Errorf("dial ml_service %q: %w", addr, err)
	}
	return &GRPCClient{conn: conn, stub: capacitypb.NewCapacityAgentClient(conn)}, nil
}

// Adjust вызывает RPC CapacityAgent.Adjust и дополнительно применяет
// Safety Overrides локально (защита в глубину на случай дефекта агента).
func (c *GRPCClient) Adjust(ctx context.Context, base model.ResourceVector,
	metrics model.TestMetrics, targetP95, upscaledP95 float64) (model.FinalCapacityPlan, error) {

	resp, err := c.stub.Adjust(ctx, &capacitypb.AdjustRequest{
		Base:                toProtoVector(base),
		Metrics:             toProtoMetrics(metrics),
		TargetP95LatencyMs:  targetP95,
		UpscaledP95LatencyMs: upscaledP95,
	})
	if err != nil {
		return model.FinalCapacityPlan{}, fmt.Errorf("CapacityAgent.Adjust: %w", err)
	}

	final := fromProtoVector(resp.GetFinal())
	overrides, floored := applySafety(base, final)
	_ = overrides
	final = floored

	return model.FinalCapacityPlan{
		Vector:                floored,
		Reward:                resp.GetReward(),
		AppliedSafetyOverrides: overrides,
		PolicyNote:            resp.GetPolicyNote(),
		Valid:                 resp.GetValid(),
	}, nil
}

// Close закрывает соединение.
func (c *GRPCClient) Close() error { return c.conn.Close() }

// LocalPolicy — детерминированный fallback-агент. Используется, когда
// ml_service недоступен: возвращает базовый вектор (без бы помощи RL),
// применяя Safety Overrides и простую награду. Обеспечивает деградацию
// конвейера без отказа.
type LocalPolicy struct{}

// Adjust реализует политику «консервативного нуля»: не меняет базовый вектор,
// фиксирует факт работы без ML-агента.
func (LocalPolicy) Adjust(_ context.Context, base model.ResourceVector,
	metrics model.TestMetrics, targetP95, _ float64) (model.FinalCapacityPlan, error) {
	overrides := applySafetyOverridesOnly(base, base)
	return model.FinalCapacityPlan{
		Vector:                 base,
		Reward:                 ComputeReward(base, base, metrics, targetP95),
		AppliedSafetyOverrides: overrides,
		PolicyNote:             "local-policy: ml_service unavailable, using analytical base vector",
		Valid:                  true,
	}, nil
}

// Close реализует интерфейс Adjuster.
func (LocalPolicy) Close() error { return nil }

// toProtoVector / fromProtoVector — преобразование доменного и proto-векторов.
func toProtoVector(v model.ResourceVector) *capacitypb.ResourceVector {
	return &capacitypb.ResourceVector{
		Vcpu: v.VCPU, RamMb: v.RAMMB, DiskGb: v.DiskGB, DiskIops: v.DiskIOPS,
		DiskThroughputMbps: v.DiskThroughputMBs, WalRateMbs: v.WALRateMBs,
	}
}

func fromProtoVector(v *capacitypb.ResourceVector) model.ResourceVector {
	if v == nil {
		return model.ResourceVector{}
	}
	return model.ResourceVector{
		VCPU: v.GetVcpu(), RAMMB: v.GetRamMb(), DiskGB: v.GetDiskGb(),
		DiskIOPS: v.GetDiskIops(), DiskThroughputMBs: v.GetDiskThroughputMbps(),
		WALRateMBs: v.GetWalRateMbs(),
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
