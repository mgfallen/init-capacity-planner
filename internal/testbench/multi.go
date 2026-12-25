package testbench

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/testcontainers/testcontainers-go"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/telemetry"
)

// RunMany выполняет несколько pgbench-прогонов на одном реальном
// PostgreSQL-контейнере. Контейнер и схема создаются один раз, поэтому
// повторные сэмплы не платят за initdb и pgbench -i.
func (r DockerRunner) RunMany(ctx context.Context, cfg Config, runs int) ([]Result, error) {
	if cfg.Clients <= 0 {
		cfg.Clients = 8
	}
	if cfg.Threads <= 0 {
		cfg.Threads = 4
	}
	if cfg.DurationSeconds <= 0 {
		cfg.DurationSeconds = 30
	}
	if runs < 1 {
		runs = 1
	}

	pc, err := r.startContainer(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer pc.Terminate(ctx)

	initCmd := append(buildInitCmd(cfg.Scale, cfg.Username), cfg.Database)
	if _, err := pgbenchExec(ctx, pc, initCmd); err != nil {
		return nil, fmt.Errorf("pgbench init: %w", err)
	}

	collector := r.Collector
	if collector == nil {
		collector = telemetry.NewCgroupCollector()
	}
	tailFactor := cfg.P95TailFactor
	if tailFactor <= 0 {
		tailFactor = config.GetModelParams().P95TailFactor
	}

	results := make([]Result, 0, runs)
	for i := 0; i < runs; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hitBefore, readBefore, statsBefore := pgDatabaseStats(ctx, pc, cfg)
		cgStart := collector.Sample(ctx, pc)

		runCmd := buildRunCmdWithLog(cfg.Clients, cfg.Threads, cfg.DurationSeconds, cfg.Database, cfg.Username)
		raw, err := pgbenchExec(ctx, pc, runCmd)
		if err != nil {
			return nil, fmt.Errorf("pgbench run %d: %w", i+1, err)
		}

		logText, _ := pgbenchLog(ctx, pc)
		pg := parsePgbenchOutputWithLog(raw, logText, tailFactor)
		metrics := model.TestMetrics{
			P95LatencyMs:  pg.P95LatencyMS,
			MeanLatencyMs: pg.AvgLatencyMS,
			QPS:           pg.TPS,
			TxThroughput:  pg.TPS,
			ErrorsPct:     pg.ErrorsRatio,
			P95Samples:    pg.Samples,
			P95Estimated:  pg.P95Estimated,
		}
		metrics.CPUUtilPercent, metrics.RAMUsagePercent =
			collector.Utilization(ctx, pc, cgStart, cfg.Limits, cfg.DurationSeconds)

		hitAfter, readAfter, statsAfter := pgDatabaseStats(ctx, pc, cfg)
		if statsBefore && statsAfter {
			hit := hitAfter - hitBefore
			read := readAfter - readBefore
			if hit+read > 0 {
				metrics.CacheHitRatio = hit / (hit + read)
				if metrics.CacheHitRatio > 1 {
					metrics.CacheHitRatio = 1
				}
			}
		}
		results = append(results, Result{Metrics: metrics, RawOutput: raw})
	}
	return results, nil
}

// buildRunCmdWithLog запускает pgbench в /tmp с per-transaction log.
// Sampling 1% оставляет достаточно данных для p95 и не раздувает лог.
func buildRunCmdWithLog(clients, threads, durationSeconds int, database string, user ...string) []string {
	parts := append(buildRunCmd(clients, threads, durationSeconds, user...), database)
	script := "rm -f /tmp/pgbench_log.*; cd /tmp && " +
		strings.Join(parts, " ") + " -l --sampling-rate=0.01"
	return []string{"sh", "-c", script}
}

func pgbenchLog(ctx context.Context, pc testcontainers.Container) (string, error) {
	code, out, err := safeExec(ctx, pc, []string{
		"sh", "-c", "cat /tmp/pgbench_log.* 2>/dev/null || true",
	})
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("pgbench log read exit code %d", code)
	}
	return out, nil
}

// pgDatabaseStats читает накопительные blks_hit/blks_read по базе теста.
func pgDatabaseStats(ctx context.Context, pc testcontainers.Container, cfg Config) (float64, float64, bool) {
	query := fmt.Sprintf(
		"PGPASSWORD=%s psql -h 127.0.0.1 -U %s -d %s -At -F ',' "+
			"-c \"select coalesce(sum(blks_hit),0), coalesce(sum(blks_read),0) "+
			"from pg_stat_database where datname='%s'\"",
		cfg.Password, cfg.Username, cfg.Database, cfg.Database,
	)
	code, out, err := safeExec(ctx, pc, []string{"sh", "-c", query})
	if err != nil || code != 0 {
		return 0, 0, false
	}
	fields := strings.Split(strings.TrimSpace(out), ",")
	if len(fields) != 2 {
		return 0, 0, false
	}
	hit, err1 := strconv.ParseFloat(strings.TrimSpace(fields[0]), 64)
	read, err2 := strconv.ParseFloat(strings.TrimSpace(fields[1]), 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return hit, read, true
}

// parsePgbenchLog разбирает per-transaction log pgbench. Третье поле строки —
// длительность транзакции в миллисекундах (формат pgbench: client_id
// transaction_no time script_no ...), поэтому пересчёт не нужен.
func parsePgbenchLog(logText string) []float64 {
	var latencies []float64
	for _, line := range strings.Split(logText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 3 {
			continue
		}
		latencyMS, err := strconv.ParseFloat(fields[2], 64)
		if err != nil || latencyMS < 0 {
			continue
		}
		latencies = append(latencies, latencyMS)
	}
	sort.Float64s(latencies)
	return latencies
}

// percentile возвращает значение по методу ближайшего ранга: для p95 и 5
// сэмплов это пятый (максимальный) элемент, а не четвёртый. Так измеренный
// хвост не занижается на коротких логах pgbench.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
