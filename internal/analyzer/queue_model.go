// Package analyzer реализует Блок 3 — детерминированное ядро Base Math Vector
// Calculation на основе теории массового обслуживания (M/G/m) и эмпирических
// формул внутренних механизмов PostgreSQL. Модуль вычисляет базовый вектор
// ресурсов — безопасную нижнюю границу (lower bound), исключающую «слепую
// зону» холодного старта и генерацию заведомо дефицитных конфигураций.
package analyzer

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// Параметры аналитической модели (теория очередей + оценочные коэффициенты)
// вынесены в config.ModelParams (model_params.go) для анализа чувствительности.

// Analyze вычисляет базовый вектор ресурсов из нормализованной спецификации,
// используя активные (глобальные) коэффициенты модели. Оставлено для CLI и
// обратной совместимости; серверный путь должен вызывать AnalyzeWith с явными
// коэффициентами, чтобы конкурентные запросы не влияли друг на друга.
func Analyze(ps config.PreparedSpec) model.ResourceVector {
	return AnalyzeWith(ps, config.GetModelParams())
}

// AnalyzeWith вычисляет базовый вектор ресурсов с явно переданными
// коэффициентами модели. Функция не читает и не изменяет глобальное состояние,
// поэтому безопасна для параллельных вызовов с разными model_params.
func AnalyzeWith(ps config.PreparedSpec, p config.ModelParams) model.ResourceVector {
	var v model.ResourceVector

	// --- vCPU: ядро M/G/m. ---
	serviceSec := serviceTimeSec(ps, p)
	cores := (ps.PeakQPS * serviceSec) / p.UtilTarget
	v.VCPU = int64(math.Ceil(math.Max(cores, 1)))

	// --- RAM: кэш рабочего набора + коннекты + постоянные накладные. ---
	ramMB := ps.WorkingSetGB*1024*p.CacheBufferRatio +
		float64(ps.ActiveConnections)*p.ConnRAMMB +
		p.RAMOverheadMB
	v.RAMMB = int64(math.Ceil(ramMB))

	// --- Диск: ёмкость с учётом репликации и запаса. ---
	v.DiskGB = int64(math.Ceil(ps.TotalDataSizeGB * float64(ps.ReplicationFactor) * p.StorageHeadroom))

	// --- Диск: IOPS и пропускная способность из профиля нагрузки. ---
	readMissIOPS := ps.ReadQPS * (1 - p.CacheHitAssumption)
	writeIOPS := ps.WriteQPS * p.DiskIOAmplification
	v.DiskIOPS = int64(math.Ceil(readMissIOPS + writeIOPS))

	v.DiskThroughputMBs = ps.WALRateMBs + ps.WriteQPS/1024.0
	v.WALRateMBs = ps.WALRateMBs

	return v
}

// serviceTimeSec оценивает среднее время обслуживания запроса на CPU (сек) с
// учётом микса сложности запросов и среднего времени транзакции.
func serviceTimeSec(ps config.PreparedSpec, p config.ModelParams) float64 {
	weights := p.ComplexityWeights
	// Взвешенная стоимость по доле типов запросов.
	weight := 0.0
	for i := 0; i < 3; i++ {
		weight += weights[i] * ps.QueryMix[i]
	}
	// Базовое время обслуживания: доля CPU-времени транзакции (~35%), усиленная
	// сложностью микса и амплификацией планировщика.
	baseSec := (ps.AvgTransactionDurationMS * 0.35) / 1000.0
	return baseSec * weight * p.ServiceAmplification
}
