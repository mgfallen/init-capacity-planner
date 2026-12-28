package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/mgfallen/init-capacity-planner/internal/schema"
)

// PreparedSpec — нормализованные производные метрики (Блок 2). Сырые
// бизнес-метрики преобразуются в величины, совместимые с формулами теории
// массового обслуживания и внутренними ограничениями PostgreSQL.
type PreparedSpec struct {
	// Schema — декларативная схема таблиц и индексов; nil = legacy-режим.
	Schema *schema.Profile
	// PeakQPS — полная пиковая интенсивность транзакций.
	PeakQPS float64
	// WriteRatio / ReadRatio — точные доли операций (из "80:20").
	WriteRatio float64
	ReadRatio  float64
	// WriteQPS / ReadQPS — разделение пиковой интенсивности.
	WriteQPS float64
	ReadQPS  float64

	// AvgTransactionDurationMS — средняя длительность транзакции (паузы/ввода).
	AvgTransactionDurationMS float64
	// QueryMix — доли типов запросов (точка/диапазон/соединение), в долях 0..1.
	QueryMix [3]float64

	// WALRateMBs — интенсивность генерации журнала предзаписи, МБ/с.
	WALRateMBs float64
	// TotalDataSizeGB — суммарный объём данных с учётом блота, индексов и
	// TOAST (за вычетом выбывающих по retention).
	TotalDataSizeGB float64
	// WorkingSetGB — активный («горячий») набор, умещающийся в кэш.
	WorkingSetGB float64

	// BloatFactor — коэффициент раздувания таблиц и индексов (>1).
	BloatFactor float64
	// ActiveConnections — масштаб одновременных соединений.
	ActiveConnections int
	// TargetP95LatencyMS — целевая задержка P95 из конфига (или дефолт).
	TargetP95LatencyMS float64

	// ReplicationFactor — коэффициент размножения данных по репликам,
	// влияет на объём хранилища и запись (WAL копируется на standby).
	ReplicationFactor int
	// PruningEfficiency — эффективность отсечения партиций (0..1).
	PruningEfficiency float64
	// TotalPartitions / ActivePartitions — число партиций (для отсечения).
	TotalPartitions  int
	ActivePartitions int
	// ZipfAlpha — параметр распределения Zipf для оценки рабочего набора.
	ZipfAlpha float64

	// ShardCount — число шардов кластера (>=1; 1 = без шардирования).
	ShardCount int
	// ShardImbalance — дисбаланс самого нагруженного шарда (доля, >=0).
	ShardImbalance float64
	// CoordinatorOverheadPercent — CPU-оверхед координатора поверх шардов (%).
	CoordinatorOverheadPercent float64

	// HorizonMonths — горизонт планирования (сколько вперёд закладываем).
	HorizonMonths int
	// QPSGrowthPercentPerYear — темп роста нагрузки, %/год (0 = роста нет).
	QPSGrowthPercentPerYear float64
	// DataGrowthPercentPerYear — темп роста объёма данных, %/год.
	DataGrowthPercentPerYear float64
	// ConfidenceLevel — доверительный уровень (0..1).
	ConfidenceLevel float64
	// UncertaintyCV — коэффициент вариации параметров модели (0..1).
	UncertaintyCV float64
}

// Параметры гибридной модели (нормализация). Вынесены в константы для
// интерпретируемости и настройки; в реальной системе выносятся в конфиг.
const (
	// bloatMagnitude — множитель раздувания на единицу доли «мёртвых» кортежей.
	bloatMagnitude = 2.0
	// indexOverheadPerIndex — примерный вклад одного индекса (доля размера таблицы).
	indexOverheadPerIndex = 0.5
	// walWriteFactor — амплификация записи в WAL (страница + заголовки).
	walWriteFactor = 2.5
	// toastOverhead — множитель учёта отчуждаемых значений (TOAST).
	toastOverhead = 1.5
	// hotBaseFraction — минимальная доля горячих данных при равномерном доступе.
	hotBaseFraction = 0.05
)

// defaultConfidence возвращает заданный доверительный уровень или дефолт 0.90.
func defaultConfidence(cl float64) float64 {
	if cl > 0 && cl < 1 {
		return cl
	}
	return 0.90
}

// defaultCV возвращает коэффициент вариации или дефолт 0.10.
func defaultCV(cv float64) float64 {
	if cv > 0 && cv < 1 {
		return cv
	}
	return 0.10
}

// Normalize выполняет математическую подготовку спецификации (Блок 2).
func Normalize(rs RawSpec) (PreparedSpec, error) {
	ps := PreparedSpec{
		Schema:                     rs.Schema,
		WriteRatio:                 0.2, // дефолт 80:20
		ReadRatio:                  0.8,
		ActiveConnections:          rs.MVCCAndConcurrency.ActiveClientConnections,
		ReplicationFactor:          max(rs.ReplicationAndHA.ReplicationFactor, 1),
		PruningEfficiency:          rs.PartitioningStrategy.PruningEfficiency,
		TotalPartitions:            rs.PartitioningStrategy.TotalPartitionsCount,
		ActivePartitions:           rs.PartitioningStrategy.ActivePartitionsCount,
		ZipfAlpha:                  rs.WorkloadCharacteristics.ZipfAlpha,
		TargetP95LatencyMS:         rs.InfrastructureConstraints.TargetP95LatencyMS,
		ShardCount:                 max(rs.Sharding.ShardCount, 1),
		ShardImbalance:             max(rs.Sharding.HotspotImbalance, 0),
		CoordinatorOverheadPercent: max(rs.Sharding.CoordinatorOverheadPercent, 0),
		HorizonMonths:              rs.Planning.HorizonMonths,
		QPSGrowthPercentPerYear:    rs.Planning.QPSGrowthPercentPerYear,
		DataGrowthPercentPerYear:   rs.Planning.DataGrowthPercentPerYear,
		ConfidenceLevel:            defaultConfidence(rs.Planning.ConfidenceLevel),
		UncertaintyCV:              defaultCV(rs.Planning.UncertaintyCV),
	}
	if ps.ZipfAlpha == 0 {
		ps.ZipfAlpha = 0.9
	}
	if ps.TargetP95LatencyMS == 0 {
		ps.TargetP95LatencyMS = 100 // дефолтная цель SLA, мс
	}

	// 1) Доли чтения/записи из "80:20".
	if err := ps.parseReadWriteRatio(rs.WorkloadCharacteristics.ReadWriteRatio); err != nil {
		return PreparedSpec{}, err
	}
	if rs.WorkloadCharacteristics.PeakQPS > 0 {
		ps.PeakQPS = float64(rs.WorkloadCharacteristics.PeakQPS)
		ps.WriteQPS = float64(rs.WorkloadCharacteristics.PeakQPS) * ps.WriteRatio
		ps.ReadQPS = float64(rs.WorkloadCharacteristics.PeakQPS) * ps.ReadRatio
	}

	// Длительность транзакции: приоритет у микса типов запросов, иначе —
	// из секции MVCC.
	if rs.WorkloadCharacteristics.AvgTransactionDurationMS > 0 {
		ps.AvgTransactionDurationMS = rs.WorkloadCharacteristics.AvgTransactionDurationMS
	} else if rs.MVCCAndConcurrency.AvgTransactionDurationMS > 0 {
		ps.AvgTransactionDurationMS = rs.MVCCAndConcurrency.AvgTransactionDurationMS
	} else {
		ps.AvgTransactionDurationMS = 15 // дефолт, мс
	}

	// Микс сложности запросов (нормируем доли).
	{
		q := rs.WorkloadCharacteristics.QueryComplexityMix
		total := q.PointSelectsPercent + q.RangeScansPercent + q.ComplexJoinsPercent
		if total <= 0 {
			ps.QueryMix = [3]float64{0.7, 0.2, 0.1}
		} else {
			ps.QueryMix = [3]float64{
				float64(q.PointSelectsPercent) / float64(total),
				float64(q.RangeScansPercent) / float64(total),
				float64(q.ComplexJoinsPercent) / float64(total),
			}
		}
	}

	// 2) Раздувание (bloat) по доле «мёртвых» кортежей MVCC.
	ps.BloatFactor = 1 + rs.MVCCAndConcurrency.TargetDeadTupleRatio*bloatMagnitude

	// 3) Суммарный объём данных.
	ps.TotalDataSizeGB = computeTotalDataGB(rs, ps.Schema, ps.BloatFactor)

	// 4) WAL: только операции записи амплифицируются в журнал предзаписи.
	rowBytes := int64(rs.SchemaAndGrowth.AvgRowRawBytes)
	if ps.Schema != nil {
		rowBytes = ps.Schema.AverageRowBytes()
	}
	if rowBytes > 0 && ps.WriteQPS > 0 {
		bytesPerSec := ps.WriteQPS * float64(rowBytes) * walWriteFactor
		ps.WALRateMBs = bytesPerSec / (1024 * 1024)
	}

	// 5) Рабочий набор (горячие данные), зависящий от распределения Zipf и
	// эффективности отсечения партиций.
	ps.WorkingSetGB = computeWorkingSetGB(rs, ps)

	return ps, nil
}

// parseReadWriteRatio преобразует строку "80:20" / "70/30" в доли.
func (ps *PreparedSpec) parseReadWriteRatio(expr string) error {
	if expr == "" {
		return nil // дефолт уже выставлен
	}
	expr = strings.ReplaceAll(expr, "/", ":")
	parts := strings.SplitN(expr, ":", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid read:write ratio %q", expr)
	}
	rd, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	wr, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil || rd+wr <= 0 {
		return fmt.Errorf("invalid read:write ratio %q", expr)
	}
	ps.ReadRatio = rd / (rd + wr)
	ps.WriteRatio = wr / (rd + wr)
	return nil
}

// computeTotalDataGB оценивает объём данных с учётом индексов, TOAST,
// блота и удержания по retention.
func computeTotalDataGB(rs RawSpec, schemaProfile *schema.Profile, bloat float64) float64 {
	if schemaProfile != nil {
		return schemaProfile.TotalDataGB(bloat)
	}
	sg := rs.SchemaAndGrowth
	totalBytes := float64(sg.DailyNewRecords) * float64(sg.AvgRowRawBytes) *
		float64(sg.RetentionDays) * bloat
	// Учёт индексов.
	if sg.IndexesPerTable > 0 {
		totalBytes *= 1 + float64(sg.IndexesPerTable)*indexOverheadPerIndex
	}
	// Учёт TOAST.
	if sg.TOASTUsagePercent > 0 {
		totalBytes *= 1 + (sg.TOASTUsagePercent/100.0)*(toastOverhead-1)
	}
	return totalBytes / (1024 * 1024 * 1024)
}

// computeWorkingSetGB оценивает активную часть данных. При аномальной
// асимметрии (высокий alpha Zipf) рабочее множество концентрируется в малой
// доле данных; партиционирование дополнительно сужает его.
func computeWorkingSetGB(rs RawSpec, ps PreparedSpec) float64 {
	sg := rs.SchemaAndGrowth
	hotFraction := hotBaseFraction
	if ps.ZipfAlpha > 1 {
		hotFraction = 1.0 / math.Pow(ps.ZipfAlpha, 1.5)
		hotFraction = max(hotFraction, 0.03)
		hotFraction = min(hotFraction, 0.5)
	}
	workingGB := ps.TotalDataSizeGB * hotFraction
	// Партиционирование: активны только подмножество партиций; отсечение
	// уменьшает долю данных, считываемых в рабочий набор.
	if ps.TotalPartitions > 0 {
		active := float64(rs.PartitioningStrategy.ActivePartitionsCount)
		total := float64(rs.PartitioningStrategy.TotalPartitionsCount)
		if total > 0 {
			pruned := 1 - ps.PruningEfficiency // доля, отсекаемая плановщиком
			workingGB *= active / total * (1 - 0.5*pruned)
		}
	}
	// Минимальная страховка — рабочий набор не может быть меньше дневного инкремента.
	dayGB := float64(sg.DailyNewRecords) * float64(sg.AvgRowRawBytes) / (1024 * 1024 * 1024)
	return max(workingGB, dayGB)
}
