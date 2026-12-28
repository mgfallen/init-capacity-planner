package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Validate проверяет контракт спецификации: версию, диапазоны значений и
// кросс-полевые ограничения. Нулевые значения там, где предусмотрен дефолт
// (например confidence_level или target_p95_latency_ms), считаются «не задано»
// и ошибкой не являются — их подставляет Normalize.
//
// Проверка намеренно отделена от нормализации: Validate отвечает на вопрос
// «корректен ли вход», Normalize — «какие производные метрики из него следуют».
func (rs *RawSpec) Validate() error {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	// --- Версия контракта ---------------------------------------------------
	if rs.APIVersion == "" {
		add("apiVersion is required (supported: %q)", APIVersionV1)
	} else if rs.APIVersion != APIVersionV1 {
		add("unsupported apiVersion %q (supported: %q)", rs.APIVersion, APIVersionV1)
	}
	if rs.Kind == "" {
		add("kind is required (expected %q)", KindCapacitySpec)
	} else if rs.Kind != KindCapacitySpec {
		add("unsupported kind %q (expected %q)", rs.Kind, KindCapacitySpec)
	}

	// --- Инфраструктура -----------------------------------------------------
	ic := rs.InfrastructureConstraints
	if ic.TargetP95LatencyMS < 0 {
		add("infrastructure_constraints.target_p95_latency_ms must be >= 0, got %v", ic.TargetP95LatencyMS)
	}
	if ic.InterNodeLatencyMS < 0 {
		add("infrastructure_constraints.inter_node_latency_ms must be >= 0, got %v", ic.InterNodeLatencyMS)
	}
	if ic.FailoverBudgetMS < 0 {
		add("infrastructure_constraints.failover_budget_ms must be >= 0, got %v", ic.FailoverBudgetMS)
	}
	checkEnum(add, "infrastructure_constraints.target_environment", ic.TargetEnvironment,
		"production", "staging", "development", "test")
	checkEnum(add, "infrastructure_constraints.storage_class", ic.StorageClass,
		"nvme", "ssd", "hdd", "network")
	checkEnum(add, "infrastructure_constraints.cpu_architecture", ic.CPUArchitecture,
		"amd64", "arm64")

	// --- Нагрузка -----------------------------------------------------------
	w := rs.WorkloadCharacteristics
	if w.PeakQPS <= 0 {
		add("workload_characteristics.peak_qps must be > 0, got %d", w.PeakQPS)
	}
	if w.ZipfAlpha < 0 || w.ZipfAlpha > 2 {
		add("workload_characteristics.zipf_alpha must be in [0, 2], got %v", w.ZipfAlpha)
	}
	if w.AvgTransactionDurationMS < 0 {
		add("workload_characteristics.avg_transaction_duration_ms must be >= 0, got %v", w.AvgTransactionDurationMS)
	}
	if w.ReadWriteRatio != "" {
		if err := validateReadWriteRatio(w.ReadWriteRatio); err != nil {
			add("workload_characteristics.read_write_ratio: %v", err)
		}
	}
	if err := validateQueryMix(w.QueryComplexityMix); err != nil {
		add("workload_characteristics.query_complexity_mix: %v", err)
	}

	// --- Данные и схема -----------------------------------------------------
	sg := rs.SchemaAndGrowth
	if sg.DailyNewRecords < 0 {
		add("schema_and_growth.daily_new_records must be >= 0, got %d", sg.DailyNewRecords)
	}
	if sg.RetentionDays < 0 {
		add("schema_and_growth.retention_days must be >= 0, got %d", sg.RetentionDays)
	}
	if sg.AvgRowRawBytes < 0 {
		add("schema_and_growth.avg_row_raw_bytes must be >= 0, got %d", sg.AvgRowRawBytes)
	}
	if sg.IndexesPerTable < 0 {
		add("schema_and_growth.indexes_per_table must be >= 0, got %d", sg.IndexesPerTable)
	}
	if sg.TOASTUsagePercent < 0 || sg.TOASTUsagePercent > 100 {
		add("schema_and_growth.toast_usage_percent must be in [0, 100], got %v", sg.TOASTUsagePercent)
	}
	if sg.DailyNewRecords > 0 {
		if sg.RetentionDays < 1 {
			add("schema_and_growth.retention_days must be >= 1 when daily_new_records > 0")
		}
		if sg.AvgRowRawBytes < 1 {
			add("schema_and_growth.avg_row_raw_bytes must be > 0 when daily_new_records > 0")
		}
	}

	if rs.Schema != nil {
		if err := rs.Schema.Validate(); err != nil {
			add("schema: %v", err)
		}
	}

	// --- Партиционирование --------------------------------------------------
	p := rs.PartitioningStrategy
	if p.TotalPartitionsCount < 0 {
		add("partitioning_strategy.total_partitions_count must be >= 0, got %d", p.TotalPartitionsCount)
	}
	if p.ActivePartitionsCount < 0 {
		add("partitioning_strategy.active_partitions_count must be >= 0, got %d", p.ActivePartitionsCount)
	}
	if p.Enabled && p.TotalPartitionsCount < 1 {
		add("partitioning_strategy.total_partitions_count must be >= 1 when partitioning is enabled")
	}
	if p.TotalPartitionsCount > 0 && p.ActivePartitionsCount > p.TotalPartitionsCount {
		add("partitioning_strategy.active_partitions_count (%d) must not exceed total_partitions_count (%d)",
			p.ActivePartitionsCount, p.TotalPartitionsCount)
	}
	if p.PruningEfficiency < 0 || p.PruningEfficiency > 1 {
		add("partitioning_strategy.pruning_efficiency must be in [0, 1], got %v", p.PruningEfficiency)
	}
	checkEnum(add, "partitioning_strategy.partition_type", p.PartitionType,
		"range", "hash", "list")

	// --- Репликация и MVCC --------------------------------------------------
	r := rs.ReplicationAndHA
	if r.ReplicationFactor < 0 {
		add("replication_and_ha.replication_factor must be >= 0, got %d", r.ReplicationFactor)
	}
	checkEnum(add, "replication_and_ha.replication_mode", r.ReplicationMode,
		"synchronous", "asynchronous")

	m := rs.MVCCAndConcurrency
	if m.AvgTransactionDurationMS < 0 {
		add("mvcc_and_concurrency.avg_transaction_duration_ms must be >= 0, got %v", m.AvgTransactionDurationMS)
	}
	if m.ActiveClientConnections < 0 {
		add("mvcc_and_concurrency.active_client_connections must be >= 0, got %d", m.ActiveClientConnections)
	}
	if m.TargetDeadTupleRatio < 0 || m.TargetDeadTupleRatio > 1 {
		add("mvcc_and_concurrency.target_dead_tuple_ratio must be in [0, 1], got %v", m.TargetDeadTupleRatio)
	}
	checkEnum(add, "mvcc_and_concurrency.pooler_mode", m.PoolerMode,
		"transaction", "session", "statement")

	// --- Шардирование -------------------------------------------------------
	s := rs.Sharding
	if s.ShardCount < 0 {
		add("sharding.shard_count must be >= 0, got %d", s.ShardCount)
	}
	if s.Enabled && s.ShardCount < 1 {
		add("sharding.shard_count must be >= 1 when sharding is enabled")
	}
	checkEnum(add, "sharding.distribution", s.Distribution, "hash", "range")
	if s.HotspotImbalance < 0 || s.HotspotImbalance > 2 {
		add("sharding.hotspot_imbalance must be in [0, 2], got %v", s.HotspotImbalance)
	}
	if s.CoordinatorOverheadPercent < 0 || s.CoordinatorOverheadPercent > 100 {
		add("sharding.coordinator_overhead_percent must be in [0, 100], got %v", s.CoordinatorOverheadPercent)
	}

	// --- Горизонт планирования ---------------------------------------------
	pl := rs.Planning
	if pl.HorizonMonths < 0 || pl.HorizonMonths > 120 {
		add("planning.horizon_months must be in [0, 120], got %d", pl.HorizonMonths)
	}
	if pl.QPSGrowthPercentPerYear < -100 {
		add("planning.qps_growth_percent_per_year must be >= -100, got %v", pl.QPSGrowthPercentPerYear)
	}
	if pl.DataGrowthPercentPerYear < -100 {
		add("planning.data_growth_percent_per_year must be >= -100, got %v", pl.DataGrowthPercentPerYear)
	}
	if pl.ConfidenceLevel != 0 && !(pl.ConfidenceLevel > 0 && pl.ConfidenceLevel < 1) {
		add("planning.confidence_level must be in (0, 1), got %v", pl.ConfidenceLevel)
	}
	if pl.UncertaintyCV != 0 && !(pl.UncertaintyCV > 0 && pl.UncertaintyCV < 1) {
		add("planning.uncertainty_cv must be in (0, 1), got %v", pl.UncertaintyCV)
	}

	// --- Коэффициенты модели ------------------------------------------------
	if rs.ModelParams != nil {
		rs.ModelParams.validate(add)
	}

	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("spec validation failed:\n  - %s", strings.Join(problems, "\n  - "))
}

// validateReadWriteRatio проверяет формат "read:write" (допускается "/").
// Значения должны быть положительными; масштаб нормализует Normalize.
func validateReadWriteRatio(expr string) error {
	normalized := strings.ReplaceAll(expr, "/", ":")
	parts := strings.SplitN(normalized, ":", 2)
	if len(parts) != 2 {
		return fmt.Errorf("expected \"read:write\" ratio, got %q", expr)
	}
	rd, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	wr, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || rd < 0 || wr < 0 || rd+wr <= 0 {
		return fmt.Errorf("expected positive \"read:write\" ratio, got %q", expr)
	}
	return nil
}

// validateQueryMix проверяет доли типов запросов: каждая в [0, 100].
// Сумма не обязана равняться 100: Normalize нормирует доли к единице, поэтому
// допустимы как проценты, так и произвольные веса. Полностью нулевой микс —
// «не задано».
func validateQueryMix(q QueryComplexityMix) error {
	for _, v := range []int{q.PointSelectsPercent, q.RangeScansPercent, q.ComplexJoinsPercent} {
		if v < 0 || v > 100 {
			return fmt.Errorf("percentages must be in [0, 100], got %d", v)
		}
	}
	return nil
}

// checkEnum проверяет непустое строковое значение на принадлежность набору.
// Пустая строка означает «не задано»: дефолт подставит Normalize.
func checkEnum(add func(string, ...any), field, value string, allowed ...string) {
	if value == "" {
		return
	}
	if slices.Contains(allowed, value) {
		return
	}
	add("%s: unsupported value %q (allowed: %s)", field, value, strings.Join(allowed, ", "))
}

// validate проверяет переопределения коэффициентов модели. Нулевое значение
// означает «взять дефолт» и ошибкой не считается.
func (p ModelParams) validate(add func(string, ...any)) {
	positive := func(name string, v float64, allowZero bool) {
		if v == 0 && allowZero {
			return
		}
		if v <= 0 {
			add("model_params.%s must be > 0, got %v", name, v)
		}
	}
	positive("service_amplification", p.ServiceAmplification, true)
	positive("cache_buffer_ratio", p.CacheBufferRatio, true)
	positive("conn_ram_mb", p.ConnRAMMB, true)
	positive("disk_io_amplification", p.DiskIOAmplification, true)
	positive("cache_k", p.CacheK, true)
	positive("p95_tail_factor", p.P95TailFactor, true)

	if p.UtilTarget != 0 && !(p.UtilTarget > 0 && p.UtilTarget < 1) {
		add("model_params.util_target must be in (0, 1), got %v", p.UtilTarget)
	}
	if p.CacheHitAssumption != 0 && !(p.CacheHitAssumption > 0 && p.CacheHitAssumption < 1) {
		add("model_params.cache_hit_assumption must be in (0, 1), got %v", p.CacheHitAssumption)
	}
	if p.HeadroomCV != 0 && !(p.HeadroomCV > 0 && p.HeadroomCV < 1) {
		add("model_params.headroom_cv must be in (0, 1), got %v", p.HeadroomCV)
	}
	if p.RAMOverheadMB < 0 {
		add("model_params.ram_overhead_mb must be >= 0, got %v", p.RAMOverheadMB)
	}
	if p.MissPenaltyMS < 0 {
		add("model_params.miss_penalty_ms must be >= 0, got %v", p.MissPenaltyMS)
	}
	if p.HeadroomZ < 0 {
		add("model_params.headroom_z must be >= 0, got %v", p.HeadroomZ)
	}
	if p.StorageHeadroom != 0 && p.StorageHeadroom < 1 {
		add("model_params.storage_headroom must be >= 1, got %v", p.StorageHeadroom)
	}
	if p.P95TailFactor != 0 && p.P95TailFactor < 1 {
		add("model_params.p95_tail_factor must be >= 1, got %v", p.P95TailFactor)
	}
	for i, w := range p.ComplexityWeights {
		if w < 0 {
			add("model_params.complexity_weights[%d] must be >= 0, got %v", i, w)
		}
	}
}
