// Package transformer реализует Блоки 4 и 6: Downscale Transformer (сжатие
// масштабных характеристик рабочей нагрузки до параметров микро-теста,
// умещающихся в эфемерный контейнер) и Upscale Transformer (обратное
// проецирование метрик на промышленные объёмы с компенсацией деградации
// Cache Hit Ratio).
package transformer

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// DownscaleParams — параметры эфемерного микро-теста после сжатия.
type DownscaleParams struct {
	// ScaleFactor — коэффициент сжатия (0..1): отношение микро-масштаба к
	// полномасштабной нагрузке.
	ScaleFactor float64 `json:"scale_factor"`
	// MicroDataGB — объём данных, загружаемый в тестовую базу.
	MicroDataGB float64 `json:"micro_data_gb"`
	// MicroQPS — интенсивность нагрузки в микро-тесте.
	MicroQPS int64 `json:"micro_qps"`
	// MicroConnections — число параллельных клиентов pgbench.
	MicroConnections int `json:"micro_connections"`
	// MicroBufferMB — размер пула буферов тестового инстанса.
	MicroBufferMB int64 `json:"micro_buffer_mb"`
}

const (
	// defaultMicroRAMMB — целевой объём RAM эфемерного контейнера.
	defaultMicroRAMMB = 4096
	// dataOverheadFraction — часть RAM, отводимая под данные микро-теста
	// (остальное — буферный пул и накладные расходы PostgreSQL).
	dataOverheadFraction = 0.55
	// minMicroDataGB — минимальный объём репрезентативных данных теста.
	minMicroDataGB = 1.0
	// clientHeadroom — запас клиентов pgbench над оценкой Литтла.
	clientHeadroom = 1.2
	// minMicroConnections — минимум клиентов для насыщения теста.
	minMicroConnections = 8
)

// Downscale сжимает полномасштабные параметры до масштаба микро-теста
// (Блок 4). Сжатие пропорциональное: сохраняется соотношение рабочего набора
// к данным и доля QPS на единицу данных, что делает поведение СУБД
// репрезентативным на сжатых объёмах.
func Downscale(ps config.PreparedSpec, base model.ResourceVector, targetRAMMB int64) DownscaleParams {
	if targetRAMMB <= 0 {
		targetRAMMB = defaultMicroRAMMB
	}
	microDataGB := float64(targetRAMMB) * dataOverheadFraction / 1024.0
	microDataGB = math.Max(microDataGB, minMicroDataGB)

	// Масштаб определяется тем, во сколько раз рабочий набор превышает
	// микро-объём данных. Если вся рабочая выборка умещается в микро-тесте,
	// сжатие не требуется (ScaleFactor = 1).
	scale := 1.0
	if ps.WorkingSetGB > microDataGB {
		scale = microDataGB / ps.WorkingSetGB
	}

	microQPS := int64(math.Ceil(ps.PeakQPS * scale))
	if microQPS < 1 {
		microQPS = 1
	}
	clients := scaleClients(ps.ActiveConnections, scale)
	clients = calibrateClients(clients, microQPS, ps.TargetP95LatencyMS)
	return DownscaleParams{
		ScaleFactor:      scale,
		MicroDataGB:      microDataGB,
		MicroQPS:         microQPS,
		MicroConnections: clients,
		MicroBufferMB:    int64(math.Ceil(float64(base.RAMMB) * scale)),
	}
}

// scaleClients уменьшает число клиентов, сохраняя их достаточность для
// насыщения теста (не ниже безопасного минимума).
func scaleClients(total int, scale float64) int {
	if total <= 0 {
		total = 32
	}
	if total > 0 {
		c := int(math.Ceil(float64(total) * scale))
		if c < minMicroConnections {
			c = minMicroConnections
		}
		return c
	}
	return 32
}

// calibrateClients ограничивает клиентов оценкой Литтла под целевой P95.
func calibrateClients(limit int, qps int64, targetP95MS float64) int {
	if limit <= 0 {
		limit = 32
	}
	if targetP95MS <= 0 {
		targetP95MS = 100
	}
	needed := int(math.Ceil(float64(qps) * targetP95MS / 1000.0 * clientHeadroom))
	if needed < minMicroConnections {
		needed = minMicroConnections
	}
	if needed > limit {
		needed = limit
	}
	return needed
}
