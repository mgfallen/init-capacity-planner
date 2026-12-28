package config

import (
	"math"
	"testing"
)

func TestNormalizeReadWriteRatio(t *testing.T) {
	rs := sampleRawSpec()
	rs.WorkloadCharacteristics.ReadWriteRatio = "90:10"
	ps, err := Normalize(rs)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if math.Abs(ps.WriteRatio-0.1) > 1e-9 || math.Abs(ps.ReadRatio-0.9) > 1e-9 {
		t.Fatalf("unexpected ratios: r=%v w=%v", ps.ReadRatio, ps.WriteRatio)
	}
	if ps.WriteQPS != 1000 || ps.ReadQPS != 9000 {
		t.Fatalf("unexpected qps split: w=%v r=%v", ps.WriteQPS, ps.ReadQPS)
	}
}

func TestNormalizeInvalidRatio(t *testing.T) {
	rs := sampleRawSpec()
	rs.WorkloadCharacteristics.ReadWriteRatio = "banana"
	if _, err := Normalize(rs); err == nil {
		t.Fatal("expected error for invalid ratio")
	}
}

func TestNormalizeWorkingSetWithinTotal(t *testing.T) {
	rs := sampleRawSpec()
	ps, err := Normalize(rs)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if ps.WorkingSetGB <= 0 {
		t.Fatalf("working set must be positive, got %v", ps.WorkingSetGB)
	}
	if ps.WorkingSetGB > ps.TotalDataSizeGB {
		t.Fatalf("working set %v > total data %v", ps.WorkingSetGB, ps.TotalDataSizeGB)
	}
	if ps.WALRateMBs <= 0 || ps.TotalDataSizeGB <= 0 {
		t.Fatalf("expected positive WAL/data: wal=%v data=%v", ps.WALRateMBs, ps.TotalDataSizeGB)
	}
}

func TestParse(t *testing.T) {
	const yamlSpec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 2000
  read_write_ratio: "50:50"
`
	rs, err := Parse([]byte(yamlSpec))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	ps, err := Normalize(rs)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if ps.PeakQPS != 2000 || ps.WriteRatio != 0.5 {
		t.Fatalf("unexpected normalised: qps=%v wr=%v", ps.PeakQPS, ps.WriteRatio)
	}
}

func sampleRawSpec() RawSpec {
	return RawSpec{
		InfrastructureConstraints: InfrastructureConstraints{TargetP95LatencyMS: 100},
		WorkloadCharacteristics: WorkloadCharacteristics{
			PeakQPS: 10000, ReadWriteRatio: "80:20",
			ZipfAlpha: 0.9, AvgTransactionDurationMS: 15,
			QueryComplexityMix: QueryComplexityMix{70, 20, 10},
		},
		SchemaAndGrowth: SchemaAndGrowth{
			DailyNewRecords: 5_000_000, RetentionDays: 365, AvgRowRawBytes: 512,
			IndexesPerTable: 3, TOASTUsagePercent: 15,
		},
		PartitioningStrategy: PartitioningStrategy{
			Enabled: true, TotalPartitionsCount: 52, ActivePartitionsCount: 4,
			PruningEfficiency: 0.85,
		},
		ReplicationAndHA: ReplicationAndHA{ReplicationFactor: 3, ReplicationMode: "asynchronous", CrossAZReplication: true},
		MVCCAndConcurrency: MVCCAndConcurrency{
			ActiveClientConnections: 2000, TargetDeadTupleRatio: 0.15, AvgTransactionDurationMS: 15,
		},
	}
}

func TestParseAndNormalizeSchemaProfile(t *testing.T) {
	t.Parallel()

	const yamlSpec = `
apiVersion: capacity.ozon.ru/v1
kind: CapacitySpec
workload_characteristics:
  peak_qps: 100
schema:
  tables:
    orders:
      rows: 1000
      row_bytes: 100
      columns:
        - name: id
          type: bigint
        - name: customer_id
          type: bigint
      primary_key: [id]
      indexes:
        - name: orders_customer_idx
          columns: [customer_id]
          key_bytes: 8
`
	rs, err := Parse([]byte(yamlSpec))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if rs.Schema == nil || rs.Schema.TableCount() != 1 || rs.Schema.IndexCount() != 2 {
		t.Fatalf("schema = %+v", rs.Schema)
	}
	ps, err := Normalize(rs)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	if ps.Schema == nil || ps.TotalDataSizeGB <= 0 {
		t.Fatalf("normalized schema/data = %+v/%v", ps.Schema, ps.TotalDataSizeGB)
	}
}
