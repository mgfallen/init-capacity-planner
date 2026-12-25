// Варианты проекции промышленного P95 (Блок 6) — альтернативные формулы
// upscaler, используемые в эксперименте валидности. Один параметризованный
// движок Project(...) выражает весь набор, а варианты — это наборы
// коэффициентов (см. пресеты V0..V3). Так эксперимент явно показывает, что
// «разные способы upscale» = разные предположения о физике прода:
//   * кэш-модель (CacheK, MissPenaltyMS);
//   * очередь M/G/1 (Cv2) от утилизации ядер;
//   * параллелизм USL (USLSigma, USLKappa).
package transformer

import (
	"math"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
)

// Params — коэффициенты одного варианта проекции.
type Params struct {
	UseCacheMiss  bool    // включать кэш-деградацию (промахи -> задержка)
	CacheK        float64 // буфер/данные, при котором hit = 0.5
	MissPenaltyMS float64 // штраф за один доп. промах, мс

	UseMG1 bool    // включать очередь M/G/1 от утилизации
	Cv2    float64 // коэффициент вариации времени обслуживания

	UseUSL   bool    // включать компенсацию параллелизма
	USLSigma float64 // коэффициент сублинейности USL
	USLKappa float64 // коэффициент контеншена USL
}

// Projection — результат проекции микро-теста на промышленный P95.
type Projection struct {
	ProdP95LatencyMs float64
	TargetP95MS      float64
	SlackMS          float64
	ProdSlaMet       bool
}

// Пресеты вариантов. V0 — текущий «cache-only» upscaler (upscaler.go),
// совпадает с Upscale(...) по задержке; V1..V3 добавляют физику.

// V0CacheOnly — только деградация кэша (базовая реализация).
func V0CacheOnly() Params {
	return Params{UseCacheMiss: true, CacheK: 1.0, MissPenaltyMS: 10.0}
}

// V1MG1 — очередь M/G/1 от утилизации ядер (без параллелизма).
func V1MG1() Params {
	return Params{UseMG1: true, Cv2: 1.0}
}

// V2USL — компенсация параллелизма через USL (без очереди/кэша сверх).
func V2USL() Params {
	return Params{UseUSL: true, USLSigma: 0.03, USLKappa: 0.0002}
}

// V3Combined — кэш + M/G/1 + USL (самый физически обоснованный).
func V3Combined() Params {
	return Params{
		UseCacheMiss: true, CacheK: 1.0, MissPenaltyMS: 10.0,
		UseMG1: true, Cv2: 1.0,
		UseUSL: true, USLSigma: 0.03, USLKappa: 0.0002,
	}
}

// Project вычисляет промышленный P95 по параметрам одного варианта.
// Входы все уровня ноды/шарда: micro — телеметрия микро-теста, base — базовый
// вектор узла, ps — prepared spec узла (PerShard), dp — параметры сжатия.
// Прод-ядра берутся из base.VCPU (обычный путь конвейера).
func Project(micro model.TestMetrics, base model.ResourceVector, ps config.PreparedSpec, dp DownscaleParams, p Params) Projection {
	return ProjectCores(micro, base, ps, dp, p, base.VCPU)
}

// ProjectCores — как Project, но число промышленных ядер задаётся явно
// (prodCores): микро-масштаб при этом остаётся от base.VCPU. Нужно для
// SLA-подбора размера ноды (sizing), где base.VCPU нельзя трогать.
func ProjectCores(micro model.TestMetrics, base model.ResourceVector, ps config.PreparedSpec, dp DownscaleParams, p Params, prodCores int64) Projection {
	target := ps.TargetP95LatencyMS
	if target <= 0 {
		target = 100
	}

	// f95: наблюдаемое отношение P95/mean из микро-теста (устойчиво к масштабу).
	mean := micro.MeanLatencyMs
	if mean <= 0 {
		mean = micro.P95LatencyMs
	}
	f95 := 1.0
	if mean > 0 {
		f95 = micro.P95LatencyMs / mean
	}
	if f95 < 1.0 { // инвариант: P95 >= mean
		f95 = 1.0
	}
	if f95 > 20.0 {
		f95 = 20.0
	}

	nProd := math.Max(1, float64(prodCores))
	// Очередь M/G/1: утилизация продуется по соотношению per-core offered load.
	rho := 0.0
	if p.UseMG1 {
		nMicro := microCores(base.VCPU, dp.ScaleFactor)
		rho = prodRho(micro.CPUUtilPercent/100.0, dp.MicroQPS, nMicro, ps.PeakQPS, nProd)
	}

	// Кэш-деградация: доп. промахи между микро и продом.
	miss := 0.0
	if p.UseCacheMiss {
		microHit := micro.CacheHitRatio
		if microHit <= 0 {
			microHit = cacheHitKP(float64(dp.MicroBufferMB)/1024.0, dp.MicroDataGB, p.CacheK)
		}
		prodWS := ps.WorkingSetGB
		if prodWS <= 0 {
			prodWS = ps.TotalDataSizeGB
		}
		prodHit := cacheHitKP(float64(base.RAMMB)/1024.0, prodWS, p.CacheK)
		dMiss := math.Max(0, microHit-prodHit)
		miss = dMiss * p.MissPenaltyMS
	}

	// Проекция среднего времени, затем применение параллелизма и P95-фактора.
	meanProj := mean
	if p.UseMG1 {
		meanProj = pkMean(mean, p.Cv2, rho)
	}
	if p.UseUSL {
		nMicro := microCores(base.VCPU, dp.ScaleFactor)
		eMicro := uslEfficiency(nMicro, p.USLSigma, p.USLKappa)
		eProd := uslEfficiency(nProd, p.USLSigma, p.USLKappa)
		if eMicro > 0 && eProd > 0 {
			meanProj *= eMicro / eProd
		}
	}
	prodP95 := (meanProj + miss) * f95
	if prodP95 < 0 {
		prodP95 = 0
	}

	slack := target - prodP95
	return Projection{
		ProdP95LatencyMs: prodP95,
		TargetP95MS:      target,
		SlackMS:          slack,
		ProdSlaMet:       slack >= 0,
	}
}

// cacheHitKP — насыщающая кривая попаданий с параметром k.
func cacheHitKP(bufferGB, workingSetGB, k float64) float64 {
	if bufferGB <= 0 || workingSetGB <= 0 {
		return 1.0
	}
	r := bufferGB / workingSetGB
	return r / (r + k)
}

// microCores — сколько ядер получил микро-тест (по сжатию базового вектора).
func microCores(baseVCPU int64, scale float64) float64 {
	n := math.Max(1, float64(baseVCPU)*scale)
	return math.Ceil(n)
}

// prodRho проецирует утилизацию микро-теста на промышленную по отношению
// per-core offered load (предполагаем CPU-bound, время обслуживания ~ const).
func prodRho(microUtil float64, microQPS int64, microC, prodQPS, prodC float64) float64 {
	mPerCore := float64(microQPS) / microC
	if mPerCore <= 0 {
		mPerCore = 1
	}
	pPerCore := prodQPS / prodC
	rho := microUtil * (pPerCore / mPerCore)
	if rho >= 1 {
		rho = 0.97
	}
	if rho < 0 {
		rho = 0
	}
	return rho
}

// pkMean — средняя задержка M/G/1 (Полачек–Хинчин) плюс время обслуживания.
func pkMean(meanS, cv2, rho float64) float64 {
	if rho <= 0 {
		return meanS
	}
	if rho >= 1 {
		rho = 0.97
	}
	return meanS*(1+cv2)/2*(rho/(1-rho)) + meanS
}

// uslEfficiency — относительная эффективность N ядер по Universal Scalability Law.
func uslEfficiency(n, sigma, kappa float64) float64 {
	if n <= 1 {
		return 1.0
	}
	d := 1 + sigma*(n-1) + kappa*n*(n-1)
	if d <= 0 {
		d = 1e-9
	}
	return 1.0 / d
}
