package config

import (
	"testing"

	"github.com/mgfallen/init-capacity-planner/internal/model"
)

func TestPerShardQPSandData(t *testing.T) {
	ps := PreparedSpec{
		PeakQPS:          10000,
		WriteQPS:         2000,
		ReadQPS:          8000,
		TotalDataSizeGB:  1000,
		WorkingSetGB:     80,
		WALRateMBs:       20,
		ShardCount:       8,
		ShardImbalance:   0.20,
	}
	// f = (1+0.20)/8 = 0.15 на шard
	ps.ActiveConnections = 2000
	s := PerShard(ps)
	const eps = 1e-9
	check := func(name string, got, want float64) {
		t.Helper()
		if got-want > eps || want-got > eps {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}
	check("per-shard peak qps", s.PeakQPS, 10000*0.15)
	check("per-shard write qps", s.WriteQPS, 2000*0.15)
	check("per-shard read qps", s.ReadQPS, 8000*0.15)
	check("per-shard data", s.TotalDataSizeGB, 1000*0.15)
	check("per-shard working set", s.WorkingSetGB, 80*0.15)
	check("per-shard wal", s.WALRateMBs, 20*0.15)
	// ceil(2000*0.15) = 300 соединений на шard.
	if s.ActiveConnections != 300 {
		t.Fatalf("per-shard connections = %d, want 300", s.ActiveConnections)
	}
	if s.ShardCount != 8 {
		t.Fatalf("shard count must be preserved: %v", s.ShardCount)
	}
}

func TestPerShardSingleNode(t *testing.T) {
	ps := PreparedSpec{PeakQPS: 10000, TotalDataSizeGB: 1000, ShardCount: 1}
	s := PerShard(ps)
	if s.PeakQPS != 10000 || s.TotalDataSizeGB != 1000 {
		t.Fatalf("single-node spec must be returned unchanged: %+v", s)
	}
}

func TestClusterResources(t *testing.T) {
	node := model.ResourceVector{
		VCPU: 40, RAMMB: 65536, DiskGB: 200, DiskIOPS: 500,
		DiskThroughputMBs: 30, WALRateMBs: 3,
	}
	ps := PreparedSpec{ShardCount: 8, CoordinatorOverheadPercent: 0}
	c := ClusterResources(node, ps)
	if c.VCPU != 40*8 || c.RAMMB != 65536*8 || c.DiskGB != 200*8 || c.DiskIOPS != 500*8 {
		t.Fatalf("cluster scaling wrong: %+v", c)
	}
	if c.DiskThroughputMBs-240 > 1e-9 || c.WALRateMBs-24 > 1e-9 {
		t.Fatalf("cluster float scaling wrong: %+v", c)
	}
}

func TestClusterResourcesCoordinatorOverhead(t *testing.T) {
	node := model.ResourceVector{VCPU: 40}
	ps := PreparedSpec{ShardCount: 8, CoordinatorOverheadPercent: 10}
	c := ClusterResources(node, ps)
	// ceil(40*8*1.10) = ceil(352) = 352; пусть CPU растёт на 10%% поверх суммы.
	if c.VCPU != 352 {
		t.Fatalf("coordinator overhead vCPU = %v, want 352", c.VCPU)
	}
}

func TestClusterResourcesNoSharding(t *testing.T) {
	node := model.ResourceVector{VCPU: 40, RAMMB: 1000}
	ps := PreparedSpec{ShardCount: 1, CoordinatorOverheadPercent: 5}
	got := ClusterResources(node, ps)
	if got != node {
		t.Fatalf("no-sharding must return input unchanged: %+v", got)
	}
}
