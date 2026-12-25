package transformer

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestDownscaleRespectsRAMTarget(t *testing.T) {
	ps := config.PreparedSpec{
		PeakQPS: 10000, WriteQPS: 2000, ReadQPS: 8000, WorkingSetGB: 50,
		ActiveConnections: 200,
	}
	base := model.ResourceVector{VCPU: 64, RAMMB: 65536, DiskIOPS: 10000}
	dp := Downscale(ps, base, 4096)

	if dp.ScaleFactor <= 0 || dp.ScaleFactor > 1 {
		t.Fatalf("scale factor must be in (0,1], got %v", dp.ScaleFactor)
	}
	// Микро-данные должны умещаться в целевой объём RAM.
	if dp.MicroDataGB > 4096*0.55/1024+1e-6 {
		t.Fatalf("micro data exceeds RAM budget: %v GB", dp.MicroDataGB)
	}
	if dp.MicroQPS <= 0 || dp.MicroConnections <= 0 {
		t.Fatalf("micro params must be positive: %+v", dp)
	}
}

func TestUpscaleCacheHitDegradesWithGrowth(t *testing.T) {
	ps := config.PreparedSpec{
		WorkingSetGB: 500, TargetP95LatencyMS: 100,
	}
	base := model.ResourceVector{RAMMB: 32768} // 32 ГБ на 500 ГБ рабочих данных
	dp := DownscaleParams{ScaleFactor: 0.1, MicroDataGB: 20, MicroBufferMB: 4096}
	micro := model.TestMetrics{P95LatencyMs: 20, CacheHitRatio: 0.95, ErrorsPct: 0}

	up := Upscale(base, ps, micro, dp)

	// При росте рабочего набора доля попаданий в кэш должна деградировать.
	if up.ProdCacheHitRatio >= up.MicroCacheHitRatio {
		t.Fatalf("expected production cache hit to degrade: micro=%v prod=%v",
			up.MicroCacheHitRatio, up.ProdCacheHitRatio)
	}
	if up.ReadMissRateDelta <= 0 {
		t.Fatalf("expected positive miss-rate delta, got %v", up.ReadMissRateDelta)
	}
	// Промахи добавляют задержку: P95 на проде должен быть выше, чем в микро-тесте.
	if up.ProdP95LatencyMs <= micro.P95LatencyMs {
		t.Fatalf("expected prod P95 > micro P95: %v vs %v", up.ProdP95LatencyMs, micro.P95LatencyMs)
	}
}

func TestUpscaleSlaFlag(t *testing.T) {
	dp := DownscaleParams{MicroDataGB: 10, MicroBufferMB: 2048}
	base := model.ResourceVector{RAMMB: 8192}
	ps := config.PreparedSpec{WorkingSetGB: 200, TargetP95LatencyMS: 50}

	met := Upscale(base, ps, model.TestMetrics{P95LatencyMs: 5, CacheHitRatio: 0.9}, dp)
	if !met.ProdSlaMet {
		t.Fatalf("expected SLA to be met: %+v", met)
	}

	over := Upscale(base, config.PreparedSpec{WorkingSetGB: 200, TargetP95LatencyMS: 8}, model.TestMetrics{P95LatencyMs: 5, CacheHitRatio: 0.9}, dp)
	if over.ProdSlaMet {
		t.Fatalf("expected SLA to be violated for low budget: %+v", over)
	}
}
