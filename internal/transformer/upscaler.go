package transformer

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// UpscaledReport — результат обратного проецирования микро-теста на
// промышленные объёмы (Блок 6).
type UpscaledReport struct {
	// ProdP95LatencyMs — спроецированная промышленная задержка P95.
	ProdP95LatencyMs float64 `json:"prod_p95_latency_ms"`
	// ProdCacheHitRatio — ожидаемый Cache Hit Ratio на проде (0..1).
	ProdCacheHitRatio float64 `json:"prod_cache_hit_ratio"`
	// MicroCacheHitRatio — Cache Hit Ratio, наблюденный в микро-тесте.
	MicroCacheHitRatio float64 `json:"micro_cache_hit_ratio"`
	// ReadMissRateDelta — прирост доли промахов кэша при переходе к проду.
	ReadMissRateDelta float64 `json:"read_miss_rate_delta"`
	// ScaleFactor — коэффициент сжатия, использованный в микро-тесте.
	ScaleFactor float64 `json:"scale_factor"`
	// ProdSlaMet — соблюдается ли целевая задержка P95 на проде.
	ProdSlaMet bool `json:"prod_sla_met"`
	// ProdSlaSlackMS — запас до целевой задержки (отрицательный = нарушение SLA).
	ProdSlaSlackMS float64 `json:"prod_sla_slack_ms"`
}

// Upscale проецирует метрики микро-теста на целевые промышленные объёмы
// (Блок 6), компенсируя нелинейную деградацию Cache Hit Ratio. Модель кэша —
// насыщающаяся кривая вида hit(r)=r/(r+k), где r — отношение буфер/рабочий
// набор. По мере роста рабочего набора доля попаданий падает, увеличивая
// число промахов и, как следствие, задержку транзакций.
//
// Upscale использует активные (глобальные) коэффициенты модели; для
// конкурентного серверного пути используйте UpscaleWith.
func Upscale(base model.ResourceVector, ps config.PreparedSpec, micro model.TestMetrics, dp DownscaleParams) UpscaledReport {
	return UpscaleWith(base, ps, micro, dp, config.GetModelParams())
}

// UpscaleWith — вариант Upscale с явно переданными коэффициентами модели.
// Не читает и не изменяет глобальное состояние, поэтому безопасен для
// параллельных вызовов с разными model_params.
func UpscaleWith(base model.ResourceVector, ps config.PreparedSpec, micro model.TestMetrics, dp DownscaleParams, p config.ModelParams) UpscaledReport {
	// Cache Hit Ratio микро-теста: приоритет у наблюдаемой метрики; при её
	// отсутствии — модельная оценка по сжатым объёмам.
	microHit := micro.CacheHitRatio
	if microHit <= 0 {
		microHit = cacheHitRatio(float64(dp.MicroBufferMB)/1024.0, dp.MicroDataGB, p.CacheK)
	}

	// Промышленный Cache Hit Ratio по пропорции буфер/рабочий набор.
	prodRAMGB := float64(base.RAMMB) / 1024.0
	prodWSGB := ps.WorkingSetGB
	if prodWSGB <= 0 {
		prodWSGB = ps.TotalDataSizeGB
	}
	prodHit := cacheHitRatio(prodRAMGB, prodWSGB, p.CacheK)

	// Прирост доли чтений, уходящих на диск при переходе к проду.
	dMiss := math.Max(0, microHit-prodHit)

	// К спроецированной задержке добавляем штраф за дополнительные промахи.
	prodP95 := micro.P95LatencyMs + dMiss*p.MissPenaltyMS
	slack := ps.TargetP95LatencyMS - prodP95

	return UpscaledReport{
		ProdP95LatencyMs:   prodP95,
		ProdCacheHitRatio:  prodHit,
		MicroCacheHitRatio: microHit,
		ReadMissRateDelta:  dMiss,
		ScaleFactor:        dp.ScaleFactor,
		ProdSlaMet:         slack >= 0,
		ProdSlaSlackMS:     slack,
	}
}

// cacheHitRatio — насыщающаяся модель попаданий в кэш от отношения
// буфер/рабочий набор: hit = r/(r+k), где k — буфер/данные при hit=0.5.
func cacheHitRatio(bufferGB, workingSetGB, k float64) float64 {
	if bufferGB <= 0 || workingSetGB <= 0 {
		return 1.0
	}
	r := bufferGB / workingSetGB
	return r / (r + k)
}
