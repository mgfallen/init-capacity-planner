// Package telemetry реализует сбор метрик с эфемерного контейнера PostgreSQL
// (Блок 5): утилизация CPU/RAM через статистику Docker-демона и слияние с
// метриками pgbench. Best-effort: при недоступности телеметрии возвращаются
// метрики pgbench без CPU/RAM, конвейер не прерывается.
package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"
)

// Limits — лимиты ресурсов эфемерного контейнера (из сжатого вектора).
type Limits struct {
	MemoryBytes int64
	NanoCPUs    int64
}

// CgroupSample — срез потребления контейнера на старте нагрузки. Разность с
// «после» даёт среднюю утилизацию за весь прогон (замер уже ПОСЛЕ pgbench
// давал ~0% — нагрузка закончилась).
type CgroupSample struct {
	CPUTimeNS float64
	HasCPU    bool
}

// Collector агрегирует телеметрию контейнера: Sample — до нагрузки,
// Utilization — после (дельта CPU за прогон + пик RAM).
type Collector interface {
	Sample(ctx context.Context, c testcontainers.Container) CgroupSample
	Utilization(ctx context.Context, c testcontainers.Container, start CgroupSample, limits Limits, durationSeconds int) (cpuPct, ramPct float64)
}

// CgroupCollector читает статистику через Docker-демон (ContainerStats).
type CgroupCollector struct{}

// NewCgroupCollector создаёт коллектор.
func NewCgroupCollector() *CgroupCollector {
	return &CgroupCollector{}
}

// Sample фиксирует суммарное CPU-время контейнера (гибрид источников).
func (cc *CgroupCollector) Sample(ctx context.Context, c testcontainers.Container) CgroupSample {
	v, ok := cgroupCPUTime(ctx, c)
	if !ok {
		return CgroupSample{}
	}
	return CgroupSample{CPUTimeNS: v, HasCPU: true}
}

// Utilization считает средний % CPU за прогон (прирост CPU-времени / capacity)
// и % RAM по пику (MaxUsage) или текущему потреблению.
func (cc *CgroupCollector) Utilization(ctx context.Context, c testcontainers.Container, start CgroupSample, limits Limits, durationSeconds int) (float64, float64) {
	cpuPct := 0.0
	if start.HasCPU && durationSeconds > 0 && limits.NanoCPUs > 0 {
		if end, ok := cgroupCPUTime(ctx, c); ok {
			cpuPct = cpuPercent(end-start.CPUTimeNS, limits.NanoCPUs, durationSeconds)
		}
	}
	ramPct := 0.0
	if limits.MemoryBytes > 0 {
		if v, ok := dockerStats(ctx, c); ok {
			bytes := v.MemoryStats.MaxUsage
			if bytes == 0 {
				bytes = v.MemoryStats.Usage
			}
			ramPct = float64(bytes) / float64(limits.MemoryBytes) * 100.0
		}
	}
	return cpuPct, ramPct
}

// cpuPercent переводит дельту CPU-времени (нс) и лимит NanoCPUs в проценты.
// NanoCPUs — это нано-CPU: 1e9 = одно ядро. Ёмкость за прогон в нано-CPU-
// секундах численно равна нс CPU-времени, поэтому дополнительный множитель
// 1e9 здесь не нужен.
func cpuPercent(deltaNS float64, nanoCPUs int64, durationSeconds int) float64 {
	if deltaNS <= 0 || nanoCPUs <= 0 || durationSeconds <= 0 {
		return 0
	}
	capacity := float64(nanoCPUs) * float64(durationSeconds)
	if capacity <= 0 {
		return 0
	}
	return deltaNS / capacity * 100.0
}

// cgroupCPUTime возвращает суммарное CPU-время контейнера (нс). Сначала —
// статистика демона (ContainerStats); если демон не заполняет total_usage
// (нет CPU-controller в cgroup v2), fallback — чтение cpu.stat/cpuacct.usage
// через exec внутри контейнера.
func cgroupCPUTime(ctx context.Context, c testcontainers.Container) (float64, bool) {
	if v, ok := dockerStats(ctx, c); ok && v.CPUStats.CPUUsage.TotalUsage > 0 {
		return float64(v.CPUStats.CPUUsage.TotalUsage), true
	}
	if out, ok := execOutput(ctx, c, "cat /sys/fs/cgroup/cpu.stat 2>/dev/null || true"); ok {
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "usage_usec") {
				if v, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimPrefix(line, "usage_usec")), 64); err == nil {
					return v * 1e3, true // мкс -> нс
				}
			}
		}
	}
	if v, ok := cgroupUint64(ctx, c, "cpuacct.usage", "cpu/cpuacct.usage"); ok {
		return float64(v), true
	}
	return 0, false
}

// execOutput выполняет команду в контейнере и возвращает stdout полностью.
func execOutput(ctx context.Context, c testcontainers.Container, cmd string) (string, bool) {
	code, reader, err := c.Exec(ctx, []string{"sh", "-c", cmd})
	if err != nil || code != 0 || reader == nil {
		return "", false
	}
	buf, err := io.ReadAll(reader)
	if err != nil {
		return "", false
	}
	return string(buf), true
}

// cgroupUint64 читает числовое значение из указанных кандидатов cgroup-путей
// (сначала пробуется v2-путь, затем v1).
func cgroupUint64(ctx context.Context, c testcontainers.Container, v2Schema, v1Schema string) (uint64, bool) {
	for _, p := range []string{
		"/sys/fs/cgroup/" + v2Schema,
		"/sys/fs/cgroup/" + v1Schema,
	} {
		out, ok := execOutput(ctx, c, "cat "+p+" 2>/dev/null || true")
		if !ok {
			continue
		}
		fields := strings.Fields(strings.TrimSpace(out))
		if len(fields) == 0 {
			continue
		}
		if v, err := strconv.ParseUint(fields[0], 10, 64); err == nil && v > 0 {
			return v, true
		}
	}
	return 0, false
}

// dockerStats — однократный снимок статистики контейнера от демона.
func dockerStats(ctx context.Context, c testcontainers.Container) (*container.StatsResponse, bool) {
	cli, err := client.NewClientWithOpts(client.FromEnv)
	if err != nil {
		return nil, false
	}
	defer cli.Close()
	res, err := cli.ContainerStats(ctx, c.GetContainerID(), client.ContainerStatsOptions{})
	if err != nil {
		return nil, false
	}
	defer res.Body.Close()
	var out container.StatsResponse
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, false
	}
	return &out, true
}
