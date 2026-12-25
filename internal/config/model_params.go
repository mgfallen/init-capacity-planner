package config

// ModelParams — настраиваемые коэффициенты гибридной модели Initial Capacity
// Planning. Исторически это были константы (utilTarget, cacheBufferRatio, …),
// зашитые в analyzer/transformer/pgbench. Для анализа чувствительности и
// перенастройки они вынесены в структуру: пакеты читают значения через
// GetModelParams(), а не жёстко кодируют.
//
// Во входной YAML-спецификации коэффициенты задаются секцией model_params.
// Нулевое значение означает «не переопределено»: действует DefaultModelParams.
//
// Часть коэффициентов остаётся параметризованной в собственных местах
// (пример: Params в transformer/upscale_variants.go для вариантов проекции).
type ModelParams struct {
	// UtilTarget — целевая утилизация CPU на пике (<1). Запас на всплески.
	UtilTarget float64 `json:"util_target" yaml:"util_target"`
	// ServiceAmplification — амплификация времени обслуживания (планировщик,
	// переключения контекста, координация параллелизма).
	ServiceAmplification float64 `json:"service_amplification" yaml:"service_amplification"`
	// CacheBufferRatio — требуемое отношение RAM-кэша к рабочему набору.
	CacheBufferRatio float64 `json:"cache_buffer_ratio" yaml:"cache_buffer_ratio"`
	// RAMOverheadMB — постоянные накладные расходы (ОС, стек, процессы).
	RAMOverheadMB float64 `json:"ram_overhead_mb" yaml:"ram_overhead_mb"`
	// ConnRAMMB — память одного активного соединения (PostgreSQL backend ~2-10MB).
	ConnRAMMB float64 `json:"conn_ram_mb" yaml:"conn_ram_mb"`
	// StorageHeadroom — запас ёмкости (вакуум, резерв, перераспределение).
	StorageHeadroom float64 `json:"storage_headroom" yaml:"storage_headroom"`
	// DiskIOAmplification — амплификация записи в подсистему I/O (WAL, грязь).
	DiskIOAmplification float64 `json:"disk_io_amplification" yaml:"disk_io_amplification"`
	// CacheHitAssumption — доля чтений из кэша (консервативная оценка).
	CacheHitAssumption float64 `json:"cache_hit_assumption" yaml:"cache_hit_assumption"`
	// ComplexityWeights — относительная CPU-стоимость типов запросов
	// (point / range / join).
	ComplexityWeights [3]float64 `json:"complexity_weights" yaml:"complexity_weights"`

	// CacheK — буфер/данные, при котором cache hit = 0.5 (hit=r/(r+k)).
	CacheK float64 `json:"cache_k" yaml:"cache_k"`
	// MissPenaltyMS — штраф за дополнительный промах кэша при upscale, мс.
	MissPenaltyMS float64 `json:"miss_penalty_ms" yaml:"miss_penalty_ms"`
	// P95TailFactor — хвостовой коэффициент P95/mean для pgbench.
	P95TailFactor float64 `json:"p95_tail_factor" yaml:"p95_tail_factor"`

	// HeadroomZ и HeadroomCV — доверительный запас рекомендации поверх базы:
	// headroom_frac = HeadroomZ * HeadroomCV (верх 90% ДИ для cv).
	HeadroomZ  float64 `json:"headroom_z" yaml:"headroom_z"`
	HeadroomCV float64 `json:"headroom_cv" yaml:"headroom_cv"`
}

// DefaultModelParams возвращает коэффициенты модели по умолчанию (бывшие
// константы анализатора/трансформера).
func DefaultModelParams() ModelParams {
	return ModelParams{
		UtilTarget:           0.65,
		ServiceAmplification: 1.3,
		CacheBufferRatio:     1.5,
		RAMOverheadMB:        2048,
		ConnRAMMB:            8,
		StorageHeadroom:      1.3,
		DiskIOAmplification:  4.0,
		CacheHitAssumption:   0.90,
		ComplexityWeights:    [3]float64{1.0, 2.5, 6.0},

		CacheK:        1.0,
		MissPenaltyMS: 10.0,
		P95TailFactor: 1.65,

		// headroom = z(0.95 ДИ) · cv(0.10) = 1.645·0.10 (как было в ml_service).
		HeadroomZ:  1.645,
		HeadroomCV: 0.10,
	}
}

// EffectiveModelParams собирает коэффициенты из спецификации: берёт дефолты и
// заменяет только те поля, которые явно заданы (ненулевые).
func (rs RawSpec) EffectiveModelParams() ModelParams {
	p := DefaultModelParams()
	o := rs.ModelParams
	if o == nil {
		return p
	}
	if o.UtilTarget != 0 {
		p.UtilTarget = o.UtilTarget
	}
	if o.ServiceAmplification != 0 {
		p.ServiceAmplification = o.ServiceAmplification
	}
	if o.CacheBufferRatio != 0 {
		p.CacheBufferRatio = o.CacheBufferRatio
	}
	if o.RAMOverheadMB != 0 {
		p.RAMOverheadMB = o.RAMOverheadMB
	}
	if o.ConnRAMMB != 0 {
		p.ConnRAMMB = o.ConnRAMMB
	}
	if o.StorageHeadroom != 0 {
		p.StorageHeadroom = o.StorageHeadroom
	}
	if o.DiskIOAmplification != 0 {
		p.DiskIOAmplification = o.DiskIOAmplification
	}
	if o.CacheHitAssumption != 0 {
		p.CacheHitAssumption = o.CacheHitAssumption
	}
	if o.ComplexityWeights != [3]float64{} {
		p.ComplexityWeights = o.ComplexityWeights
	}
	if o.CacheK != 0 {
		p.CacheK = o.CacheK
	}
	if o.MissPenaltyMS != 0 {
		p.MissPenaltyMS = o.MissPenaltyMS
	}
	if o.P95TailFactor != 0 {
		p.P95TailFactor = o.P95TailFactor
	}
	if o.HeadroomZ != 0 {
		p.HeadroomZ = o.HeadroomZ
	}
	if o.HeadroomCV != 0 {
		p.HeadroomCV = o.HeadroomCV
	}
	return p
}

// HeadroomFraction — относительный доверительный запас рекомендации поверх
// базовой нижней границы: recommended/base − 1 (например 1.645·0.10 = 0.1645).
func (p ModelParams) HeadroomFraction() float64 {
	return p.HeadroomZ * p.HeadroomCV
}

// Пакетный синглтон с дефолтами; заменяется через SetModelParams для анализа
// чувствительности (все потребители читают актуальное значение на каждом
// вызове). Заполняется из спецификации в LoadFromFile.
var activeParams = DefaultModelParams()

// GetModelParams возвращает активные коэффициенты модели.
func GetModelParams() ModelParams { return activeParams }

// SetModelParams переопределяет активные коэффициенты. Возвращает предыдущий
// набор — удобно для анализа чувствительности и для тестов.
func SetModelParams(p ModelParams) ModelParams {
	prev := activeParams
	activeParams = p
	return prev
}
