// Package config реализует Блоки 1–2 конвейера Initial Capacity Planning:
// прием декларативной спецификации рабочей нагрузки (RawSpec, Блок 1) и её
// нормализацию в производные метрики для аналитического ядра (PreparedSpec,
// Блок 2).
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/mgfallen/init-capacity-planner/internal/schema"
)

// Версия и вид входного контракта. Версия обязательна: она позволяет
// развивать спецификацию, не ломая ранее сохранённые файлы.
const (
	APIVersionV1     = "capacity.ozon.ru/v1"
	KindCapacitySpec = "CapacitySpec"
)

// RawSpec — машиночитаемый контракт бизнес-нагрузки будущей СУБД (Блок 1).
// Соответствует входному конфигу postgres_capacity_profile.
type RawSpec struct {
	// APIVersion и Kind идентифицируют версию контракта. Проверяются в
	// Validate; неизвестная версия — ошибка, а не молчаливое толкование.
	APIVersion string `yaml:"apiVersion" json:"api_version"`
	Kind       string `yaml:"kind" json:"kind"`

	InfrastructureConstraints InfrastructureConstraints `yaml:"infrastructure_constraints"`
	WorkloadCharacteristics   WorkloadCharacteristics   `yaml:"workload_characteristics"`
	SchemaAndGrowth           SchemaAndGrowth           `yaml:"schema_and_growth"`
	PartitioningStrategy      PartitioningStrategy      `yaml:"partitioning_strategy"`
	ReplicationAndHA          ReplicationAndHA          `yaml:"replication_and_ha"`
	MVCCAndConcurrency        MVCCAndConcurrency        `yaml:"mvcc_and_concurrency"`
	Sharding                  ShardingConfig            `yaml:"sharding"`
	Planning                  PlanningConfig            `yaml:"planning"`
	Schema                    *schema.Profile           `yaml:"schema,omitempty"`

	// ModelParams — переопределения коэффициентов гибридной модели.
	// Незаданные (нулевые) поля берут значения из DefaultModelParams, поэтому
	// в файле достаточно указать только отклонения от базовой калибровки.
	ModelParams *ModelParams `yaml:"model_params,omitempty" json:"model_params,omitempty"`
}

// ShardingConfig — топология запроса к кластеру (шардирование). Отвечает на
// вопрос «как строить нагрузку и понимать init capacity», когда одна нода не
// выдерживает пиковый RPS (например 10k rps на одну базу — многовато):
// нагрузка и данные декомпозируются по независимым шардам до расчёта ёмкости.
type ShardingConfig struct {
	// Enabled — использовать ли шардирование.
	Enabled bool `yaml:"enabled"`
	// ShardCount — число шардов (независимых инстансов PostgreSQL).
	ShardCount int `yaml:"shard_count"`
	// Distribution — стратегия распределения ключей: "hash" или "range".
	Distribution string `yaml:"distribution"`
	// HotspotImbalance — макс. дисбаланс самого нагруженного шарда (доля):
	// QPS_шарда = PeakQPS/shard_count*(1+imbalance). Учитывает горячие ключи
	// (zipf) и неравномерность данных.
	HotspotImbalance float64 `yaml:"hotspot_imbalance"`
	// CoordinatorOverheadPercent — накладные расходы координатора/шард-ключа
	// на CPU поверх суммы шардов (%, 0 = нет).
	CoordinatorOverheadPercent float64 `yaml:"coordinator_overhead_percent"`
}

// PlanningConfig — параметры горизонта планирования и учёта роста (Q5):
// на какой срок закладываем ресурсы и ожидаем ли рост нагрузки и данных.
type PlanningConfig struct {
	// HorizonMonths — горизонт планирования, на который закладываются ресурсы.
	HorizonMonths int `yaml:"horizon_months"`
	// QPSGrowthPercentPerYear — ожидаемый рост пиковой нагрузки, %/год.
	QPSGrowthPercentPerYear float64 `yaml:"qps_growth_percent_per_year"`
	// DataGrowthPercentPerYear — ожидаемый рост объёма данных, %/год.
	DataGrowthPercentPerYear float64 `yaml:"data_growth_percent_per_year"`
	// ConfidenceLevel — доверительный уровень прогноза (0..1, напр. 0.90/0.95).
	ConfidenceLevel float64 `yaml:"confidence_level"`
	// UncertaintyCV — относительная неопределённость (коэф. вариации) параметров
	// модели; определяет ширину доверительного интервала (Q4).
	UncertaintyCV float64 `yaml:"uncertainty_cv"`
}

// InfrastructureConstraints — жёсткие вводные инфраструктуры (Блок 1).
type InfrastructureConstraints struct {
	TargetEnvironment  string  `yaml:"target_environment"`
	StorageClass       string  `yaml:"storage_class"`
	InterNodeLatencyMS float64 `yaml:"inter_node_latency_ms"`
	CPUArchitecture    string  `yaml:"cpu_architecture"`
	TargetP95LatencyMS float64 `yaml:"target_p95_latency_ms"`
	FailoverBudgetMS   float64 `yaml:"failover_budget_ms"`
}

// WorkloadCharacteristics — профиль нагрузки (Блок 1).
type WorkloadCharacteristics struct {
	PeakQPS                  int                `yaml:"peak_qps"`
	ReadWriteRatio           string             `yaml:"read_write_ratio"`
	DataAccessPattern        string             `yaml:"data_access_pattern"`
	ZipfAlpha                float64            `yaml:"zipf_alpha"`
	AvgTransactionDurationMS float64            `yaml:"avg_transaction_duration_ms"`
	QueryComplexityMix       QueryComplexityMix `yaml:"query_complexity_mix"`
}

// QueryComplexityMix — доли типов запросов в нагрузке.
type QueryComplexityMix struct {
	PointSelectsPercent int `yaml:"point_selects_percent"`
	RangeScansPercent   int `yaml:"range_scans_percent"`
	ComplexJoinsPercent int `yaml:"complex_joins_percent"`
}

// SchemaAndGrowth — динамика данных и структуры схемы (Блок 1).
type SchemaAndGrowth struct {
	DailyNewRecords   int64   `yaml:"daily_new_records"`
	RetentionDays     int     `yaml:"retention_days"`
	AvgRowRawBytes    int     `yaml:"avg_row_raw_bytes"`
	IndexesPerTable   int     `yaml:"indexes_per_table"`
	TOASTUsagePercent float64 `yaml:"toast_usage_percent"`
}

// PartitioningStrategy — описание партиционирования (Блок 1).
type PartitioningStrategy struct {
	Enabled               bool    `yaml:"enabled"`
	PartitionType         string  `yaml:"partition_type"`
	TotalPartitionsCount  int     `yaml:"total_partitions_count"`
	ActivePartitionsCount int     `yaml:"active_partitions_count"`
	PruningEfficiency     float64 `yaml:"pruning_efficiency"`
}

// ReplicationAndHA — параметры репликации и отказоустойчивости (Блок 1).
type ReplicationAndHA struct {
	ReplicationFactor  int    `yaml:"replication_factor"`
	ReplicationMode    string `yaml:"replication_mode"`
	CrossAZReplication bool   `yaml:"cross_az_replication"`
}

// MVCCAndConcurrency — параметры MVCC и пула соединений (Блок 1).
type MVCCAndConcurrency struct {
	AvgTransactionDurationMS float64 `yaml:"avg_transaction_duration_ms"`
	ConnectionPooling        bool    `yaml:"connection_pooling"`
	PoolerMode               string  `yaml:"pooler_mode"`
	ActiveClientConnections  int     `yaml:"active_client_connections"`
	TargetDeadTupleRatio     float64 `yaml:"target_dead_tuple_ratio"`
}

// LoadFromFile читает, строго парсит и валидирует YAML-спецификацию (Блок 1).
// Побочный эффект: применяет коэффициенты модели из спецификации к активному
// набору (SetModelParams), чтобы все стадии конвейера использовали один и тот
// же набор калибровки.
func LoadFromFile(path string) (RawSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return RawSpec{}, fmt.Errorf("read config %q: %w", path, err)
	}
	rs, err := Parse(data)
	if err != nil {
		return RawSpec{}, fmt.Errorf("config %q: %w", path, err)
	}
	SetModelParams(rs.EffectiveModelParams())
	return rs, nil
}

// Parse декодирует YAML-конфиг из байтов. Разбор строгий: неизвестные поля
// считаются ошибкой (защита от опечаток, которые иначе превращаются в нули),
// допускается ровно один YAML-документ; после разбора выполняется Validate.
func Parse(data []byte) (RawSpec, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var rs RawSpec
	if err := dec.Decode(&rs); err != nil {
		if errors.Is(err, io.EOF) {
			return RawSpec{}, errors.New("parse config: empty document")
		}
		return RawSpec{}, fmt.Errorf("parse config: %w", err)
	}

	// Лишние документы в одном файле не поддерживаются: это почти всегда
	// ошибка склейки спецификаций.
	var extra yaml.Node
	switch err := dec.Decode(&extra); {
	case errors.Is(err, io.EOF):
	case err != nil:
		return RawSpec{}, fmt.Errorf("parse config: %w", err)
	default:
		return RawSpec{}, errors.New("parse config: multiple YAML documents are not supported")
	}

	if err := rs.Validate(); err != nil {
		return RawSpec{}, err
	}
	return rs, nil
}

// InputHash возвращает sha256 канонического YAML-представления спецификации.
// Одинаковый вход даёт одинаковый хеш — это позволяет воспроизвести расчёт и
// сопоставить отчёт с конкретной версией входных данных.
func (rs RawSpec) InputHash() string {
	b, err := yaml.Marshal(rs)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
