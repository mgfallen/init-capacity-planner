package config

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// PerShard возвращает спецификацию одного шарда (ноды) из полномасштабной
// спецификации кластера. Пиковый QPS, объём данных, рабочий набор и WAL
// распределяются равномерно по шардам (QPS_шарда = QPS/shard_count·(1+imbalance)),
// при этом самый нагруженный шард несёт долю имбаланса (горячие ключи/zipf).
//
// Отдельный шард считается независимым инстансом PostgreSQL: репликация, WAL и
// рабочий набор оцениваются на уровне шарда, а микро-тест выполняется на одной
// ноде. При shard_count<=1 возвращается исходная спецификация (без шардирования).
func PerShard(ps PreparedSpec) PreparedSpec {
	if ps.ShardCount <= 1 {
		return ps
	}
	f := (1 + ps.ShardImbalance) / float64(ps.ShardCount)
	out := ps
	out.PeakQPS = ps.PeakQPS * f
	out.WriteQPS = ps.WriteQPS * f
	out.ReadQPS = ps.ReadQPS * f
	out.TotalDataSizeGB = ps.TotalDataSizeGB * f
	out.WorkingSetGB = ps.WorkingSetGB * f
	out.WALRateMBs = ps.WALRateMBs * f
	out.ActiveConnections = int(math.Ceil(float64(ps.ActiveConnections) * f))
	return out
}

// ClusterResources расширяет ресурсы одного шарда (ноды) до ресурсов всего
// кластера: нода·shard_count, дополнительно применяя CPU-оверхед координатора
// на vCPU. При shard_count<=1 возвращает входной вектор без изменений.
func ClusterResources(node model.ResourceVector, ps PreparedSpec) model.ResourceVector {
	if ps.ShardCount <= 1 {
		return node
	}
	mul := float64(ps.ShardCount)
	coordinator := 1 + ps.CoordinatorOverheadPercent/100.0
	return model.ResourceVector{
		VCPU:               int64(math.Ceil(float64(node.VCPU) * mul * coordinator)),
		RAMMB:              int64(math.Ceil(float64(node.RAMMB) * mul)),
		DiskGB:             int64(math.Ceil(float64(node.DiskGB) * mul)),
		DiskIOPS:           int64(math.Ceil(float64(node.DiskIOPS) * mul)),
		DiskThroughputMBs:  node.DiskThroughputMBs * mul,
		WALRateMBs:         node.WALRateMBs * mul,
	}
}
