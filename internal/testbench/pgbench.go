package testbench

import (
	"strconv"
	"strings"

	"github.com/mgfallen/init-capacity-planner/internal/config"
)

// PgbenchResult — результаты прогона pgbench, извлекаемые из вывода.
type PgbenchResult struct {
	// AvgLatencyMS — средняя задержка транзакции.
	AvgLatencyMS float64
	// P95LatencyMS — оценка P95 = средняя * коэффициент хвоста.
	P95LatencyMS float64
	// TPS — пропускная способность транзакций.
	TPS float64
	// ErrorsRatio — доля ошибок (из статистики pgbench, если доступна), %.
	ErrorsRatio float64
	// P95MeasuredMS/P99MeasuredMS — перцентили по per-transaction log.
	P95MeasuredMS float64
	P99MeasuredMS float64
	// Samples — число транзакций в логе.
	Samples int
	// P95Estimated — true, если p95 пришлось оценить через tail factor.
	P95Estimated bool
}

// p95TailFactor — отношение P95 к среднему для транзакционной нагрузки
// PostgreSQL (эвристика при отсутствии прямой перцентильной статистики).
const p95TailFactor = 1.65

// pgbenchHost — подключение по TCP localhost: надёжнее unix-сокета внутри
// контейнера (сокет может не появиться/исчезнуть при сбоях postmaster).
const pgbenchHost = "127.0.0.1"

// buildInitCmd формирует команду инициализации схемы pgbench (--scale).
func buildInitCmd(scale int, user ...string) []string {
	cmd := []string{"pgbench", "-i"}
	if scale > 0 {
		cmd = append(cmd, "-s", strconv.Itoa(scale))
	}
	return appendConn(cmd, user)
}

// buildRunCmd формирует команду транзакционного прогона без rate limit.
func buildRunCmd(clients, threads, durationSeconds int, user ...string) []string {
	return buildRunCmdWithRate(clients, threads, durationSeconds, 0, user...)
}

// buildRunCmdWithRate формирует команду pgbench с целевым TPS; rate <= 0 — без лимита.
func buildRunCmdWithRate(clients, threads, durationSeconds, rate int, user ...string) []string {
	cmd := []string{
		"pgbench", "-c", strconv.Itoa(clients),
		"-j", strconv.Itoa(threads),
		"-T", strconv.Itoa(durationSeconds),
		"-n", // без повторной инициализации
	}
	if rate > 0 {
		cmd = append(cmd, "-R", strconv.Itoa(rate))
	}
	return appendConn(cmd, user)
}

// appendConn добавляет TCP-адрес и явную роль БД (-U): без -U pgbench
// подставит системную роль контейнера (root), которой в PostgreSQL нет.
func appendConn(cmd []string, user []string) []string {
	cmd = append(cmd, "-h", pgbenchHost)
	if len(user) > 0 && user[0] != "" {
		cmd = append(cmd, "-U", user[0])
	}
	return cmd
}

// parsePgbenchOutput извлекает метрики из стандартного вывода pgbench,
// используя активные ModelParams (CLI и обратная совместимость).
func parsePgbenchOutput(out string) PgbenchResult {
	return parsePgbenchOutputWithTail(out, config.GetModelParams().P95TailFactor)
}

// parsePgbenchOutputWithTail — вариант с явным коэффициентом P95/mean для
// конкурентного серверного пути без глобального состояния.
func parsePgbenchOutputWithTail(out string, tailFactor float64) PgbenchResult {
	var res PgbenchResult
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "latency average"):
			res.AvgLatencyMS = parseFloat(line)
		case strings.HasPrefix(line, "tps "):
			res.TPS = parseFloat(strings.TrimPrefix(line, "tps ="))
		case strings.HasPrefix(line, "number of failed transactions"):
			// Строка вида "number of failed transactions: 0 (0.000%)".
			res.ErrorsRatio = parsePercent(line)
		}
	}
	// Хвостовой коэффициент P95/mean берётся из модели (настраиваемый).
	res.P95LatencyMS = res.AvgLatencyMS * tailFactor
	return res
}

// parsePgbenchOutputWithLog использует реальные per-transaction задержки,
// если pgbench -l оставил лог. Иначе p95 остаётся оценкой mean*tailFactor.
func parsePgbenchOutputWithLog(out, logText string, tailFactor float64) PgbenchResult {
	res := parsePgbenchOutputWithTail(out, tailFactor)
	res.P95Estimated = true
	latencies := parsePgbenchLog(logText)
	if len(latencies) == 0 {
		return res
	}
	res.P95MeasuredMS = percentile(latencies, 0.95)
	res.P99MeasuredMS = percentile(latencies, 0.99)
	res.P95LatencyMS = res.P95MeasuredMS
	res.Samples = len(latencies)
	res.P95Estimated = false
	return res
}

// parsePercent извлекает число из токена с процентом: "(0.125%)" -> 0.125.
func parsePercent(s string) float64 {
	for _, f := range strings.Fields(s) {
		if !strings.Contains(f, "%") {
			continue
		}
		f = strings.Trim(f, "()%")
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			return v
		}
	}
	return 0
}

func parseFloat(s string) float64 {
	// Возвращаем первое токен-число в строке, пропуская слова и скобки
	// (например, «tps = 17434.10 (including connections establishing)»).
	for _, f := range strings.Fields(s) {
		if strings.ContainsAny(f, "()") {
			continue
		}
		if val, err := strconv.ParseFloat(f, 64); err == nil {
			return val
		}
	}
	return 0
}
