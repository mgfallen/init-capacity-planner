// Package model содержит общие доменные типы, разделяемые блоками конвейера
// Initial Capacity Planning (Блоки 1–8): векторы ресурсов, метрики теста и
// финальный результат.
package model

// ResourceVector описывает аппаратный профиль PostgreSQL-инстанса.
// Является носителем как базовой (нижней границы), так и финальной ёмкости.
type ResourceVector struct {
	// VCPU — количество виртуальных ядер.
	VCPU int64 `json:"vcpu"`
	// RAMMB — объём оперативной памяти, МБ.
	RAMMB int64 `json:"ram_mb"`
	// DiskGB — ёмкость дискового хранилища, ГБ (данные + WAL + бэкапы).
	DiskGB int64 `json:"disk_gb"`
	// DiskIOPS — пиковая пропускная способность подсистемы ввода-вывода.
	DiskIOPS int64 `json:"disk_iops"`
	// DiskThroughputMBs — устойчивая пропускная способность диска, МБ/с.
	DiskThroughputMBs float64 `json:"disk_throughput_mbps"`
	// WALRateMBs — интенсивность генерации журнала предзаписи, МБ/с.
	WALRateMBs float64 `json:"wal_rate_mbs"`
}

// SafeFloor возвращает покомпонентно вектор base с гарантией, что любой
// компонент финального вектора не опустится ниже базовой нижней границы.
// Реализует правило Safety Override (Блок 7): запрет недорезервирования.
func SafeFloor(final, base ResourceVector) ResourceVector {
	if final.VCPU < base.VCPU {
		final.VCPU = base.VCPU
	}
	if final.RAMMB < base.RAMMB {
		final.RAMMB = base.RAMMB
	}
	if final.DiskGB < base.DiskGB {
		final.DiskGB = base.DiskGB
	}
	if final.DiskIOPS < base.DiskIOPS {
		final.DiskIOPS = base.DiskIOPS
	}
	if final.DiskThroughputMBs < base.DiskThroughputMBs {
		final.DiskThroughputMBs = base.DiskThroughputMBs
	}
	if final.WALRateMBs > 0 && base.WALRateMBs > 0 && final.WALRateMBs < base.WALRateMBs {
		final.WALRateMBs = base.WALRateMBs
	}
	return final
}

// TestMetrics — агрегированные результаты эфемерного микро-теста (Блок 5).
type TestMetrics struct {
	// P95LatencyMs — наблюдаемая задержка P95, мс.
	P95LatencyMs float64 `json:"p95_latency_ms"`
	// CPUUtilPercent — утилизация CPU на пике, %.
	CPUUtilPercent float64 `json:"cpu_util_percent"`
	// RAMUsagePercent — утилизация RAM, %.
	RAMUsagePercent float64 `json:"ram_usage_percent"`
	// CacheHitRatio — доля попаданий в кэш СУБД (0..1).
	CacheHitRatio float64 `json:"cache_hit_ratio"`
	// CacheHitSource — источник CacheHitRatio: measured, measured_zero или unavailable.
	CacheHitSource string `json:"cache_hit_source,omitempty"`
	// QPS — достигнутая интенсивность транзакций.
	QPS float64 `json:"qps"`
	// TxThroughput — пропускная способность транзакций, TPS.
	TxThroughput float64 `json:"tx_throughput"`
	// MeanLatencyMs — средняя задержка, мс.
	MeanLatencyMs float64 `json:"mean_latency_ms"`
	// ErrorsPct — доля ошибок/перегрузок, %. Валидация считается успешной
	// только при ErrorsPct < порога.
	ErrorsPct float64 `json:"errors_pct"`
	// P95Samples — число транзакций, по которым измерен p95.
	P95Samples int `json:"p95_samples,omitempty"`
	// P95Estimated — true, если p95 получен как mean*tailFactor, а не из лога.
	P95Estimated bool `json:"p95_estimated,omitempty"`
}

// FinalCapacityPlan — выход Блока 8: финальный верифицированный вектор
// ресурсов вместе с обоснованием решения.
type FinalCapacityPlan struct {
	// Vector — финальный аппаратный профиль.
	Vector ResourceVector
	// Reward — значение функции награды, вычисленное RL-агентом (Блок 7).
	Reward float64
	// AppliedSafetyOverrides — перечень сработавших защитных правил.
	AppliedSafetyOverrides []string
	// PolicyNote — комментарий агента/стратегии (для интерпретируемости).
	PolicyNote string
	// Valid — признак успешного прохождения полного конвейера.
	Valid bool
}
