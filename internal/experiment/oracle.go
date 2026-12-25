// Пакет experiment — экспериментальная валидность upscaler/downscaler.
//
// Базовый компонент — «цифровой двойник» прода (oracle): независимая модель
// промышленного поведения, играющая роль ground-truth для оценки вариантов
// проекции. Формально это та же параметризованная семья, что и варианты
// upscaler (кэш-hit + M/G/1 + USL), НО с собственными коэффициентами
// (CacheK, Cv2, USL, MissPenalty), взятыми как «настроенная реальная система»:
// более высокие CacheK, более тяжёлый хвост распредления Cv2 и меньший штраф
// за промах (NVMe). Совпадения с каким-либо из вариантов V0..V3 нет — это
// исключает тавтологию «оракул == лучший вариант».
//
// Честная рамка: холодный старт не даёт абсолютной истины о проде. Оракул —
// «наилучшая доменная модель», поэтому валидируется не абсолютная точность, а
//
//	(1) сохранение порядка/ранжирования профилей и
//	(2) калибровка (насколько вариант отклоняется от двойника по величине).
package experiment

import (
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// oracleParams — независимые коэффициенты двойника.
func oracleParams() transformer.Params {
	return transformer.Params{
		UseCacheMiss:  true,
		CacheK:        1.2, // чуть «меньше попаданий», чем у вариантов (k=1.0)
		MissPenaltyMS: 5.0, // NVMe-подобное случайное чтение, а не 10 мс

		UseMG1: true,
		Cv2:    1.2, // более вариабельное время обслуживания

		UseUSL:   true,
		USLSigma: 0.02,    // слабее сублинейность, чем у V3 (0.03)
		USLKappa: 0.00015, // слабее контеншен, чем у V3 (0.0002)
	}
}

// Oracle — проекция промышленного P95 «настроенной реальной системы».
func Oracle(micro model.TestMetrics, base model.ResourceVector, ps config.PreparedSpec, dp transformer.DownscaleParams) transformer.Projection {
	return OracleProjectAt(micro, base, ps, dp, base.VCPU)
}

// OracleProjectAt — как Oracle, но с явным числом промышленных ядер (для
// SLA-подбора размера ноды в sizing: микро-масштаб остаётся от base.VCPU).
func OracleProjectAt(micro model.TestMetrics, base model.ResourceVector, ps config.PreparedSpec, dp transformer.DownscaleParams, prodCores int64) transformer.Projection {
	return transformer.ProjectCores(micro, base, ps, dp, oracleParams(), prodCores)
}
