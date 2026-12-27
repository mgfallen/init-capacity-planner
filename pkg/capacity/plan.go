package capacity

import (
	"context"
	"encoding/json"
	"runtime"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/env"
	"github.com/mgfallen/init-capacity-planner/internal/eval"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/testbench"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
	"github.com/mgfallen/init-capacity-planner/pkg/agent_client"
)

// Mode выбирает глубину конвейера.
type Mode int32

const (
	// ModeAnalytic — dry-run без Docker; политика локальная или внешняя.
	ModeAnalytic Mode = 0
	// ModeFull — реальный PostgreSQL-микротест и политика; нужен Docker.
	ModeFull Mode = 1
)

// Options — параметры расчёта.
type Options struct {
	Mode                Mode
	DryRun              bool
	Runs                int
	Episodes            int
	MicroCPU            int
	MicroMeasureSeconds int
	MicroWarmupSeconds  int
	Timeout             time.Duration

	// PolicyAddr — адрес gRPC-политики; пусто или "local" — локальная.
	PolicyAddr string
	// PolicyName — модель в реестре сервиса (cql, heuristic, ...).
	PolicyName string
	// Policy — явная реализация порта. Имеет приоритет над PolicyAddr.
	Policy agent_client.Policy
	// PolicyTimeout ограничивает Info/Decide/Observe. По умолчанию 2 секунды.
	PolicyTimeout time.Duration
	// DisableObserve выключает отправку онлайн-перехода в политику.
	DisableObserve bool
}

// withDefaults нормализует опции; аналитический режим всегда dry-run.
func (o Options) withDefaults() Options {
	if o.Mode != ModeFull {
		o.Mode = ModeAnalytic
	}
	if o.Mode == ModeAnalytic {
		o.DryRun = true
	}
	if o.Runs < 0 {
		o.Runs = 0
	}
	if o.Episodes < 0 {
		o.Episodes = 0
	}
	if o.MicroCPU <= 0 {
		o.MicroCPU = 2
	}
	return o
}

const semanticVersion = "1.0.0"

// Version возвращает версию фасада и Go-рантайма.
func Version() string {
	return "capacity-native/" + semanticVersion + " (" + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH + ")"
}

// PlanYAML выполняет конвейер и возвращает отчёт без побочных эффектов.
func PlanYAML(spec []byte, opts Options) (Report, time.Duration, error) {
	start := time.Now()
	r, err := plan(spec, opts)
	return r, time.Since(start), err
}

// PlanJSON — вариант PlanYAML, возвращающий компактный JSON-отчёт.
func PlanJSON(spec []byte, opts Options) ([]byte, time.Duration, error) {
	r, elapsed, err := PlanYAML(spec, opts)
	if err != nil {
		return nil, elapsed, err
	}
	b, mErr := json.Marshal(r)
	if mErr != nil {
		return nil, elapsed, internal("marshal report: %v", mErr)
	}
	return b, elapsed, nil
}

func plan(specYAML []byte, opts Options) (Report, error) {
	opts = opts.withDefaults()
	if opts.Mode == ModeFull && opts.Episodes > 0 {
		return Report{}, unsupported("RL dataset collection is not available in the server facade")
	}

	ctx := context.Background()
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	check := func(stage string) error {
		if err := ctx.Err(); err != nil {
			return &Error{Kind: KindTimeout, Msg: "capacity plan timed out at " + stage, Err: err}
		}
		return nil
	}

	// Блок 1: строгий разбор без изменения глобальных ModelParams.
	raw, err := config.Parse(specYAML)
	if err != nil {
		return Report{}, invalidSpec(err)
	}
	p := raw.EffectiveModelParams()
	if err := check("parse"); err != nil {
		return Report{}, err
	}

	// Блок 2: нормализация бизнес-метрик.
	prepared, err := config.Normalize(raw)
	if err != nil {
		return Report{}, invalidSpec(err)
	}
	if err := check("normalize"); err != nil {
		return Report{}, err
	}

	// Блок 3: проекция на горизонт, декомпозиция на шард и аналитическое ядро.
	future := planner.Project(prepared)
	nodeNow := config.PerShard(prepared)
	nodeFuture := config.PerShard(future)
	baseNowNode := analyzer.AnalyzeWith(nodeNow, p)
	baseNode := analyzer.AnalyzeWith(nodeFuture, p)
	baseNow := config.ClusterResources(baseNowNode, nodeFuture)
	base := config.ClusterResources(baseNode, nodeFuture)
	if err := check("analyze"); err != nil {
		return Report{}, err
	}

	// Блок 4: сжатие до параметров микро-теста.
	dp := transformer.Downscale(nodeFuture, baseNode, 0)

	var micro model.TestMetrics
	var microSamples []model.TestMetrics
	if opts.Mode == ModeFull && !opts.DryRun {
		// Блок 5: реальный эфемерный PostgreSQL (testcontainers + pgbench).
		runs := opts.Runs
		if runs < 1 {
			runs = 1
		}
		samples, microErr := testbench.RunMicroTestsWithSettings(
			ctx, dp, int64(opts.MicroCPU), p, runs,
			opts.MicroWarmupSeconds, opts.MicroMeasureSeconds,
		)
		if microErr != nil {
			return Report{}, internal("real micro-test: %v", microErr)
		}
		microSamples = samples
		micro = AggregateMicro(samples)
	} else {
		// Синтетическая телеметрия dry-run (Docker не запускается).
		micro = model.TestMetrics{
			P95LatencyMs:  nodeFuture.TargetP95LatencyMS * 0.80,
			MeanLatencyMs: nodeFuture.TargetP95LatencyMS * 0.50,
			QPS:           float64(dp.MicroQPS),
			TxThroughput:  float64(dp.MicroQPS),
		}
	}

	// Блок 6: обратное проецирование на промышленные объёмы.
	up := transformer.UpscaleWith(baseNode, nodeFuture, micro, dp, p)
	if err := check("upscale"); err != nil {
		return Report{}, err
	}

	// Q4: эмпирическая неопределённость P95 по горизонту.
	cv := prepared.UncertaintyCV
	hzP95 := env.HorizonP95(nodeFuture, baseNode, micro, dp, nodeFuture.HorizonMonths)
	if ecv := env.EmpiricalCV(hzP95); ecv > 0 {
		cv = ecv
	}

	ciLoNode, ciHiNode := planner.ConfidenceVector(baseNode, cv, prepared.ConfidenceLevel)
	recommendedNode := model.SafeFloor(ciHiNode, baseNode)
	recommendedNode = model.SafeFloor(recommendedNode, baseNowNode)
	ciLo := config.ClusterResources(ciLoNode, nodeFuture)
	ciHi := config.ClusterResources(ciHiNode, nodeFuture)
	recommended := config.ClusterResources(recommendedNode, nodeFuture)
	if err := check("confidence"); err != nil {
		return Report{}, err
	}

	// Блок 7: политика возвращает ratio, Go применяет его и Safety Floor.
	policyClient, policyInfo, policyMode, policyDiag := openPolicy(ctx, opts)
	headroom := HeadroomFraction(baseNode, recommendedNode)
	if headroom <= 0 {
		headroom = policyInfo.HeadroomFraction
	}
	if headroom <= 0 {
		headroom = DefaultHeadroom(p)
	}
	state := Features(baseNode, recommendedNode, micro,
		nodeFuture.TargetP95LatencyMS, up.ProdP95LatencyMs, headroom, p.UtilTarget)
	finalPlan, policyReport := decidePolicy(ctx, opts, policyMode, policyClient, policyInfo,
		state, baseNode, baseNowNode, recommendedNode, micro,
		nodeFuture.TargetP95LatencyMS, up.ProdP95LatencyMs, headroom, raw.InputHash())
	policyReport.Diagnostics = append(policyDiag, policyReport.Diagnostics...)
	if !finalPlan.Valid {
		return Report{}, internal("policy returned invalid plan")
	}
	if err := check("policy"); err != nil {
		return Report{}, err
	}

	finalCluster := config.ClusterResources(finalPlan.Vector, prepared)
	validation := ValidatePlan(finalCluster, base, recommended, up, micro)

	schemaSource, schemaHash, schemaTables, schemaIndexes := "legacy", "", 0, 0
	if raw.Schema != nil {
		schemaSource = "declared"
		schemaHash = raw.Schema.Hash()
		schemaTables = raw.Schema.TableCount()
		schemaIndexes = raw.Schema.IndexCount()
	}
	return Report{
		APIVersion:        raw.APIVersion,
		Kind:              raw.Kind,
		InputHash:         raw.InputHash(),
		SchemaSource:      schemaSource,
		SchemaHash:        schemaHash,
		SchemaTables:      schemaTables,
		SchemaIndexes:     schemaIndexes,
		ModelParams:       p,
		HorizonMonths:     prepared.HorizonMonths,
		QPSGrowthPerYear:  prepared.QPSGrowthPercentPerYear,
		DataGrowthPerYear: prepared.DataGrowthPercentPerYear,
		ConfidenceLevel:   prepared.ConfidenceLevel,
		EffectiveCV:       cv,
		RLEpisodes:        opts.Episodes,
		Sharding: map[string]any{
			"enabled":                      raw.Sharding.Enabled || prepared.ShardCount > 1,
			"distribution":                 raw.Sharding.Distribution,
			"shard_count":                  prepared.ShardCount,
			"hotspot_imbalance":            prepared.ShardImbalance,
			"coordinator_overhead_percent": prepared.CoordinatorOverheadPercent,
		},
		PerNodeResources: baseNode,
		ResourcesNow:     baseNow,
		ResourcesHorizon: base,
		Recommended:      recommended,
		Confidence:       confidenceMap(ciLo, ciHi),
		BaseVector:       base,
		FinalVector:      finalCluster,
		Downscale:        dp,
		MicroMetrics:     micro,
		MicroSamples:     microSamples,
		Upscaled:         up,
		Reward:           finalPlan.Reward,
		SafetyRules:      finalPlan.AppliedSafetyOverrides,
		PolicyNote:       finalPlan.PolicyNote,
		Policy:           policyReport,
		Validation:       validation,
		EvalMetrics:      evalOf(recommended, base, micro),
	}, nil
}

func confidenceMap(lo, hi model.ResourceVector) map[string]Interval {
	return map[string]Interval{
		"vcpu":                 {Lo: float64(lo.VCPU), Hi: float64(hi.VCPU)},
		"ram_mb":               {Lo: float64(lo.RAMMB), Hi: float64(hi.RAMMB)},
		"disk_gb":              {Lo: float64(lo.DiskGB), Hi: float64(hi.DiskGB)},
		"disk_iops":            {Lo: float64(lo.DiskIOPS), Hi: float64(hi.DiskIOPS)},
		"disk_throughput_mbps": {Lo: lo.DiskThroughputMBs, Hi: hi.DiskThroughputMBs},
		"wal_rate_mbs":         {Lo: lo.WALRateMBs, Hi: hi.WALRateMBs},
	}
}

// evalOf считает MAPE, OPF и RUI.
func evalOf(recommended, required model.ResourceVector, micro model.TestMetrics) map[string]any {
	opfMean, opfPer := eval.OPFVector(recommended, required)
	rui := eval.RUIOfVector(micro.CPUUtilPercent, micro.RAMUsagePercent, 0, eval.DefaultWeights())
	return map[string]any{
		"opf_mean":      opfMean,
		"opf_component": opfPer,
		"rui":           rui,
		"rui_weights":   eval.DefaultWeights(),
		"mape_vs_base":  eval.MAPEVector(required, recommended),
		"mape_measured": nil,
	}
}
