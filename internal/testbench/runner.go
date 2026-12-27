// Package testbench реализует Блок 5 — Ephemeral Micro-Test Execution:
// автоматизированный запуск коротких стресс-тестов в изолированном инстансе
// PostgreSQL (testcontainers-go) с жёсткими лимитами cgroups и прогоном pgbench.
package testbench

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/telemetry"
)

// Config — параметры эфемерного микро-теста.
type Config struct {
	Image           string
	Database        string
	Username        string
	Password        string
	InitScripts     []string
	Scale           int // scale-фактор pgbench
	Clients         int
	Threads         int
	DurationSeconds int // измеряемый прогон, сек
	WarmupSeconds   int // прогрев перед измерением, сек
	Rate            int // целевой TPS pgbench; 0 = без ограничения
	Limits          telemetry.Limits
	MaxConnections  int // лимит подключений postgres; 0 = clients + запас
	// P95TailFactor — отношение P95/mean для pgbench; 0 = взять из активных
	// ModelParams (обратная совместимость с CLI).
	P95TailFactor float64
}

// Result — результат микро-теста с телеметрией.
type Result struct {
	Metrics   model.TestMetrics
	RawOutput string
}

// Runner — контракт запуска эфемерного микро-теста.
type Runner interface {
	Run(ctx context.Context, cfg Config) (Result, error)
}

// DockerRunner — реализация через рабочую среду Docker.
type DockerRunner struct {
	Collector telemetry.Collector
}

const defaultPostgresImage = "postgres:16-alpine"

const (
	defaultMeasureSeconds = 180
	defaultWarmupSeconds  = 30
)

func normalizeConfig(cfg Config) Config {
	if cfg.Clients <= 0 {
		cfg.Clients = 8
	}
	if cfg.Threads <= 0 {
		cfg.Threads = 4
	}
	if cfg.DurationSeconds <= 0 {
		cfg.DurationSeconds = defaultMeasureSeconds
	}
	if cfg.WarmupSeconds <= 0 {
		cfg.WarmupSeconds = defaultWarmupSeconds
	}
	return cfg
}

// Run выполняет полный жизненный цикл микро-теста (Блок 5):
//  1. выделение изолированного контейнера с лимитами cgroups;
//  2. инициализация схемы и заполнение данных пропорционально сжатию;
//  3. прогон транзакционной нагрузки pgbench и сбор телеметрии;
//  4. уничтожение контейнера (defer Terminate) и возврат отчёта.
func (r DockerRunner) Run(ctx context.Context, cfg Config) (Result, error) {
	cfg = normalizeConfig(cfg)

	pc, err := r.startContainer(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	defer pc.Terminate(ctx) // шаг 4: гарантированное освобождение ресурсов

	// Шаг 2: инициализация и заполнение схемы pgbench.
	initCmd := append(buildInitCmd(cfg.Scale, cfg.Username), cfg.Database)
	if _, err := pgbenchExec(ctx, pc, initCmd); err != nil {
		return Result{}, fmt.Errorf("pgbench init: %w", err)
	}

	client, err := startPgbenchClient(ctx, pc, cfg)
	if err != nil {
		return Result{}, err
	}
	defer client.Terminate(ctx)

	// Прогрев не входит в метрики: он наполняет кэш и стабилизирует autovacuum.
	warmupCmd := append(buildRunCmdWithRate(
		cfg.Clients, cfg.Threads, cfg.WarmupSeconds, cfg.Rate, cfg.Username), cfg.Database)
	if _, err := pgbenchExecWithLogs(ctx, client, pc, warmupCmd); err != nil {
		return Result{}, fmt.Errorf("pgbench warmup: %w", err)
	}

	// Шаг 3: транзакционный прогон (срез cgroups фиксируем ДО нагрузки).
	collector := r.Collector
	if collector == nil {
		collector = telemetry.NewCgroupCollector()
	}
	cgStart := collector.Sample(ctx, pc)

	runCmd := append(buildRunCmdWithRate(
		cfg.Clients, cfg.Threads, cfg.DurationSeconds, cfg.Rate, cfg.Username), cfg.Database)
	raw, err := pgbenchExecWithLogs(ctx, client, pc, runCmd)
	if err != nil {
		return Result{}, fmt.Errorf("pgbench run: %w", err)
	}

	tailFactor := cfg.P95TailFactor
	if tailFactor <= 0 {
		tailFactor = config.GetModelParams().P95TailFactor
	}
	pg := parsePgbenchOutputWithTail(raw, tailFactor)
	base := model.TestMetrics{
		P95LatencyMs:  pg.P95LatencyMS,
		MeanLatencyMs: pg.AvgLatencyMS,
		QPS:           pg.TPS,
		TxThroughput:  pg.TPS,
		ErrorsPct:     pg.ErrorsRatio,
		P95Estimated:  true,
	}
	// Дельта CPU за весь прогон + пик RAM (best-effort, при недоступности — 0).
	base.CPUUtilPercent, base.RAMUsagePercent = collector.Utilization(ctx, pc, cgStart, cfg.Limits, cfg.DurationSeconds)

	return Result{Metrics: base, RawOutput: raw}, nil
}

// startContainer выделяет изолированный контейнер с лимитами cgroups.
func (r DockerRunner) startContainer(ctx context.Context, cfg Config) (*postgres.PostgresContainer, error) {
	image := cfg.Image
	if image == "" {
		image = defaultPostgresImage
	}
	opts := []testcontainers.ContainerCustomizer{
		postgres.WithDatabase(cfg.Database),
		postgres.WithUsername(cfg.Username),
		postgres.WithPassword(cfg.Password),
		testcontainers.WithWaitStrategyAndDeadline(90*time.Second,
			wait.ForLog("database system is ready to accept connections")),
	}
	if len(cfg.InitScripts) > 0 {
		opts = append(opts, postgres.WithInitScripts(cfg.InitScripts...))
	}
	// Лимит подключений: дефолт postgres = 100, а pgbench из микро-масштаба
	// создаёт clients соединений — поднимаем с запасом, иначе "too many clients".
	mc := maxConnections(cfg.MaxConnections, cfg.Clients)
	// Трансляция сжатого вектора в лимиты cgroups на уровне HostConfig.
	opts = append(opts, testcontainers.CustomizeRequest(testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Cmd: []string{"-c", fmt.Sprintf("max_connections=%d", mc)},
			HostConfigModifier: func(hc *container.HostConfig) {
				if cfg.Limits.MemoryBytes > 0 {
					hc.Memory = cfg.Limits.MemoryBytes
				}
				if cfg.Limits.NanoCPUs > 0 {
					hc.NanoCPUs = cfg.Limits.NanoCPUs
					if hc.CPUShares == 0 {
						hc.CPUShares = max(1024, int64(cfg.Limits.NanoCPUs/1e6))
					}
				}
			},
		},
	}))

	pc, err := postgres.Run(ctx, image, opts...)
	if err != nil {
		return nil, fmt.Errorf("start postgres container: %w", err)
	}
	return pc, nil
}

// maxConnections возвращает лимит подключений postgres: явный override либо
// clients + запас (не меньше 150, не больше 1000).
func maxConnections(override, clients int) int {
	if override > 0 {
		return override
	}
	mc := clients + 64
	if mc < 150 {
		mc = 150
	}
	if mc > 1000 {
		mc = 1000
	}
	return mc
}

// safeExec выполняет команду и гарантирует чтение буфера вывода.
func safeExec(ctx context.Context, c testcontainers.Container, cmd []string) (int, string, error) {
	code, reader, err := c.Exec(ctx, cmd)
	out, _ := readAll(reader)
	return code, out, err
}

// pgbenchExec выполняет pgbench внутри контейнера БД.
func pgbenchExec(ctx context.Context, pc *postgres.PostgresContainer, cmd []string) (string, error) {
	return pgbenchExecWithLogs(ctx, pc, pc, cmd)
}

// pgbenchExecWithLogs выполняет pgbench в execOn, а логи ошибок берёт из logsOn.
func pgbenchExecWithLogs(ctx context.Context, execOn, logsOn testcontainers.Container, cmd []string) (string, error) {
	var lastOut string
	for attempt := 1; attempt <= 3; attempt++ {
		code, out, err := safeExec(ctx, execOn, cmd)
		if err != nil {
			return "", err
		}
		lastOut = out
		if code == 0 {
			return out, nil
		}
		if attempt < 3 {
			time.Sleep(2 * time.Second)
		}
	}
	logs := containerLogsTail(ctx, logsOn, 500)
	return "", fmt.Errorf("pgbench exit code != 0: %s; container logs tail: %s",
		strings.TrimSpace(lastOut), logs)
}

// containerLogsTail возвращает хвост логов контейнера для диагностики.
func containerLogsTail(ctx context.Context, c testcontainers.Container, n int) string {
	r, err := c.Logs(ctx)
	if err != nil {
		return "(logs unavailable)"
	}
	defer r.Close()
	b, _ := io.ReadAll(r)
	s := string(b)
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return strings.TrimSpace(s)
}

func readAll(reader io.Reader) (string, error) {
	if reader == nil {
		return "", nil
	}
	b, err := io.ReadAll(reader)
	return string(b), err
}
