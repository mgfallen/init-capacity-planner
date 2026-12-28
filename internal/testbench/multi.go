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

// RunMany выполняет несколько pgbench-прогонов в одном контейнере.
func (r DockerRunner) RunMany(ctx context.Context, cfg Config, runs int) ([]Result, error) {
	cfg = normalizeConfig(cfg)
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

	client, err := startPgbenchClient(ctx, pc, cfg)
	if err != nil {
		return nil, err
	}
	defer client.Terminate(ctx)

	collector := r.Collector
	if collector == nil {
		collector = telemetry.NewCgroupCollector()
	}
	tailFactor := cfg.P95TailFactor
	if tailFactor <= 0 {
		tailFactor = config.GetModelParams().P95TailFactor
	}

	// Прогрев один раз на контейнер; измеряемые runs идут после него.
	warmupCmd := buildRunCmdWithLog(
		cfg.Clients, cfg.Threads, cfg.WarmupSeconds, cfg.Rate, cfg.Database, cfg.Username)
	if _, err := pgbenchExecWithLogs(ctx, client, pc, warmupCmd); err != nil {
		return nil, fmt.Errorf("pgbench warmup: %w", err)
	}

	results := make([]Result, 0, runs)
	for i := 0; i < runs; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Форсированный flush — best-effort: pg_stat_database может быть уже
		// актуален, а сбой pg_stat_force_next_flush не должен скрывать измерение.
		flushPgStats(ctx, pc, cfg)
		hitBefore, readBefore, statsBefore := pgDatabaseStats(ctx, pc, cfg)
		cgStart := collector.Sample(ctx, pc)

		runCmd := buildRunCmdWithLog(
			cfg.Clients, cfg.Threads, cfg.DurationSeconds, cfg.Rate, cfg.Database, cfg.Username)
		raw, err := pgbenchExecWithLogs(ctx, client, pc, runCmd)
		if err != nil {
			return nil, fmt.Errorf("pgbench run %d: %w", i+1, err)
		}

		logText, _ := pgbenchLog(ctx, client)
		pg := parsePgbenchOutputWithLog(raw, logText, tailFactor)
		metrics := model.TestMetrics{
			P95LatencyMs:   pg.P95LatencyMS,
			MeanLatencyMs:  pg.AvgLatencyMS,
			QPS:            pg.TPS,
			TxThroughput:   pg.TPS,
			ErrorsPct:      pg.ErrorsRatio,
			P95Samples:     pg.Samples,
			P95Estimated:   pg.P95Estimated,
			CacheHitSource: "unavailable",
		}
		metrics.CPUUtilPercent, metrics.RAMUsagePercent =
			collector.Utilization(ctx, pc, cgStart, cfg.Limits, cfg.DurationSeconds)

		flushPgStats(ctx, pc, cfg)
		hitAfter, readAfter, statsAfter := pgDatabaseStats(ctx, pc, cfg)
		if statsBefore && statsAfter {
			hit := hitAfter - hitBefore
			read := readAfter - readBefore
			if hit+read > 0 {
				metrics.CacheHitRatio = hit / (hit + read)
				if metrics.CacheHitRatio > 1 {
					metrics.CacheHitRatio = 1
				}
				metrics.CacheHitSource = "measured"
			} else {
				metrics.CacheHitSource = "measured_zero"
			}
		}
		results = append(results, Result{Metrics: metrics, RawOutput: raw})
	}
	return results, nil
}

// buildRunCmdWithLog запускает pgbench с target rate и per-transaction log.
func buildRunCmdWithLog(clients, threads, durationSeconds, rate int, database string, user ...string) []string {
	parts := append(buildRunCmdWithRate(clients, threads, durationSeconds, rate, user...), database)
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

// flushPgStats просит PostgreSQL сбросить накопленную статистику. Ошибка
// игнорируется: pg_stat_database остаётся доступен, а отсутствие flush не
// делает измеренный cache hit ratio недоступным.
func flushPgStats(ctx context.Context, pc testcontainers.Container, cfg Config) {
	query := fmt.Sprintf(
		"PGPASSWORD=%s psql -h 127.0.0.1 -U %s -d %s -At -c 'select pg_stat_force_next_flush()' >/dev/null 2>&1",
		cfg.Password, cfg.Username, cfg.Database,
	)
	_, _, _ = safeExec(ctx, pc, []string{"sh", "-c", query})
}

// pgDatabaseStats читает накопительные blks_hit/blks_read по базе теста.
func pgDatabaseStats(ctx context.Context, pc testcontainers.Container, cfg Config) (float64, float64, bool) {
	query := fmt.Sprintf(
		"PGPASSWORD=%s psql -h 127.0.0.1 -U %s -d %s -At -F ',' "+
			"-c \"select coalesce(sum(blks_hit),0), coalesce(sum(blks_read),0) "+
			"from pg_stat_database where datname='%s'\" 2>/dev/null",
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

// parsePgbenchLog читает per-transaction log; третье поле — микросекунды.
func parsePgbenchLog(logText string) []float64 {
	var latencies []float64
	for _, line := range strings.Split(logText, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 3 {
			continue
		}
		latencyUS, err := strconv.ParseFloat(fields[2], 64)
		if err != nil || latencyUS < 0 {
			continue
		}
		latencies = append(latencies, latencyUS/1000.0)
	}
	sort.Float64s(latencies)
	return latencies
}

// percentile возвращает значение по методу ближайшего ранга.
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
