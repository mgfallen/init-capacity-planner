// capacity-planner собирает конвейер Initial Capacity Planning.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/analyzer"
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/env"
	"github.com/mgfallen/init-capacity-planner/internal/eval"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/planner"
	"github.com/mgfallen/init-capacity-planner/internal/rl"
	"github.com/mgfallen/init-capacity-planner/internal/testbench"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
	"github.com/mgfallen/init-capacity-planner/pkg/agent_client"
	"github.com/mgfallen/init-capacity-planner/pkg/capacity"
)

// runConfig — параметры запуска конвейера.
type runConfig struct {
	ConfigPath      string
	AgentAddr       string // адрес ml_service (gRPC); пусто/“local” — локальная политика
	PolicyName      string // модель в реестре сервиса: cql, heuristic, ...
	DryRun          bool   // режим валидации без реального запуска Docker-теста
	TimeIt          bool
	Runs            int // число повторных микро-прогонов на конфигурацию
	Episodes        int // число RG-эпизодов (rollout) для офлайн-датасета; 0 = legacy-путь
	MicroCPU        int // ядра микроконтейнера (стенд), не зависят от аналитического base
	MicroMeasureSec int // длительность измеряемого прогона
	MicroWarmupSec  int // прогрев перед измерением
}

const policyTimeout = 2 * time.Second

func main() {
	rc := parseFlags()
	if err := run(rc); err != nil {
		log.Fatalf("capacity-planner: %v", err)
	}
}

func parseFlags() runConfig {
	var rc runConfig
	flag.StringVar(&rc.ConfigPath, "config", "", "path to YAML workload specification")
	flag.StringVar(&rc.AgentAddr, "agent", "local", "ml_service gRPC address or \"local\"")
	flag.StringVar(&rc.PolicyName, "policy", "", "model name in the policy registry (cql, heuristic)")
	flag.BoolVar(&rc.DryRun, "dry-run", false, "validate pipeline analytically without Docker micro-test")
	flag.BoolVar(&rc.TimeIt, "time", false, "print stage timing")
	flag.IntVar(&rc.Runs, "runs", 3, "repeated micro-test runs per config (for empirical SE)")
	flag.IntVar(&rc.Episodes, "episodes", 1, "RL episodes (rollouts) per profile; 0 = legacy single Adjust")
	flag.IntVar(&rc.MicroCPU, "micro-cpu", 2, "CPU cores of the micro-test container (test bench)")
	flag.IntVar(&rc.MicroMeasureSec, "micro-measure-sec", 180, "measured micro-test duration in seconds")
	flag.IntVar(&rc.MicroWarmupSec, "micro-warmup-sec", 30, "micro-test warmup duration in seconds")
	flag.Parse()
	if rc.ConfigPath == "" {
		fmt.Fprintln(os.Stderr, "usage: capacity-planner -config <spec.yaml> [-agent addr|local] [-dry-run]")
		flag.Usage()
		os.Exit(2)
	}
	return rc
}

// run — основной конвейер (DI и исполнение Блоков 1–8).
func run(rc runConfig) error {
	// Реальный RL по микро-пробам долгий (число прогонов ~ горизонт·runs).
	tout := 30 * time.Minute
	if !rc.DryRun && rc.Episodes > 0 {
		tout = 90 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), tout)
	defer cancel()

	// Блок 1-2: приём спецификации и нормализация.
	raw, err := config.LoadFromFile(rc.ConfigPath)
	if err != nil {
		return err
	}
	log.Printf("[1] спецификация: apiVersion=%s kind=%s input_hash=%s",
		raw.APIVersion, raw.Kind, raw.InputHash())
	log.Printf("[1-2] эффективные коэффициенты модели: %+v", config.GetModelParams())
	prepared, err := config.Normalize(raw)
	if err != nil {
		return fmt.Errorf("normalize spec: %w", err)
	}
	log.Printf("[1-2] спецификация нормализована: peak_qps=%.0f write_ratio=%.2f working_set=%.1fGB total_data=%.1fGB",
		prepared.PeakQPS, prepared.WriteRatio, prepared.WorkingSetGB, prepared.TotalDataSizeGB)

	// Блок 3: аналитическое ядро.
	// При шардировании (ShardCount>1) полная спецификация декомпозируется до
	// уровня одной ноды (шарда): анализ, микро-тест, upscale и RL-агент работают
	// на single-node базе, а итоговые ресурсы агрегируются до кластера.
	// baseNow — потребность «сегодня»; base — потребность на конец горизонта
	// планирования (с учётом роста нагрузки/данных, Q5).
	future := planner.Project(prepared)
	nodeNow := config.PerShard(prepared)
	nodeFuture := config.PerShard(future)
	baseNowNode := analyzer.Analyze(nodeNow)
	baseNode := analyzer.Analyze(nodeFuture)
	baseNow := config.ClusterResources(baseNowNode, nodeFuture)
	base := config.ClusterResources(baseNode, nodeFuture)

	// Этап 3: теория очередей M/G/m (аналитическая нижняя граница).
	log.Printf("[3] теория очередей (Analyze, LOWER BOUND): base_now_node=%+v base_node[горизонт]=%+v",
		baseNowNode, baseNode)
	log.Printf("[3] кластер (шарды=%d): base_now=%+v base[горизонт]=%+v",
		nodeFuture.ShardCount, baseNow, base)

	// Блок 4: сжатие до параметров микро-теста (уровень ноды/шарда).
	dp := transformer.Downscale(nodeFuture, baseNode, 0)
	log.Printf("[4] downscale: scale_factor=%.3f micro_data=%.2fGB micro_qps=%d clients=%d micro_buffer=%dMB",
		dp.ScaleFactor, dp.MicroDataGB, dp.MicroQPS, dp.MicroConnections, dp.MicroBufferMB)

	// Блок 7: RL-агент (CQL) по gRPC или локальная политика.
	agent := agentClient(rc.AgentAddr, rc.PolicyName)
	defer agent.Close()

	var micro model.TestMetrics
	microSource := "real(docker)"
	if rc.DryRun {
		// Валидация без Docker: модельная телеметрия на уровне аналитики.
		microSource = "synthetic(dry-run)"
		micro = model.TestMetrics{
			P95LatencyMs:  nodeFuture.TargetP95LatencyMS * 0.80,
			MeanLatencyMs: nodeFuture.TargetP95LatencyMS * 0.50,
			QPS:           float64(dp.MicroQPS),
			TxThroughput:  float64(dp.MicroQPS),
		}
	} else {
		runs := rc.Runs
		if runs < 1 {
			runs = 1
		}
		samples, microErr := testbench.RunMicroTestsWithSettings(
			ctx, dp, int64(rc.MicroCPU), config.GetModelParams(), runs,
			rc.MicroWarmupSec, rc.MicroMeasureSec,
		)
		if microErr != nil {
			// Без Docker остаётся аналитическая оценка.
			microSource = "fallback(analytical)"
			log.Printf("warning: micro-test unavailable, falling back to analytical estimate: %v", microErr)
			micro = model.TestMetrics{
				P95LatencyMs:  nodeFuture.TargetP95LatencyMS * 0.80,
				MeanLatencyMs: nodeFuture.TargetP95LatencyMS * 0.50,
				QPS:           float64(dp.MicroQPS),
				TxThroughput:  float64(dp.MicroQPS),
			}
		} else {
			micro = capacity.AggregateMicro(samples)
		}
	}
	log.Printf("[5] микро-тест [%s]: p95=%.2fms mean=%.2fms tps=%.0f cpu=%.1f%% ram=%.1f%% cache_hit=%.2f errors=%.2f%%",
		microSource, micro.P95LatencyMs, micro.MeanLatencyMs, micro.TxThroughput,
		micro.CPUUtilPercent, micro.RAMUsagePercent, micro.CacheHitRatio, micro.ErrorsPct)

	// Блок 6: обратное проецирование метрик ноды/шарда на промышленные объёмы.
	up := transformer.Upscale(baseNode, nodeFuture, micro, dp)
	log.Printf("[6] upscale: prod_p95=%.2fms micro_hit=%.3f prod_hit=%.3f d_miss=%.3f sla_met=%v slack=%.2fms",
		up.ProdP95LatencyMs, up.MicroCacheHitRatio, up.ProdCacheHitRatio,
		up.ReadMissRateDelta, up.ProdSlaMet, up.ProdSlaSlackMS)

	// Эмпирическая неопределённость P95 по горизонту (цифровой двойник),
	// подставляется в доверительный интервал вместо фиксированного uncertain_cv.
	cv := prepared.UncertaintyCV
	hzP95 := env.HorizonP95(nodeFuture, baseNode, micro, dp, nodeFuture.HorizonMonths)
	if ecv := env.EmpiricalCV(hzP95); ecv > 0 {
		cv = ecv
	}
	log.Printf("[Q4] cv: configured=%.3f empirical(горизонт, n=%d)=%.3f -> используется %.3f",
		prepared.UncertaintyCV, len(hzP95), env.EmpiricalCV(hzP95), cv)

	// Доверительный интервал прогноза (Q4) на уровне ноды/шарда.
	ciLoNode, ciHiNode := planner.ConfidenceVector(baseNode, cv, prepared.ConfidenceLevel)
	// Рекомендуемый уровень резервирования на ноде — верхняя граница ДИ, но не
	// ниже текущей потребности (без недорезервирования на горизонте).
	recommendedNode := model.SafeFloor(ciHiNode, baseNode)
	recommendedNode = model.SafeFloor(recommendedNode, baseNowNode)
	// Агрегация доверительного интервала и рекомендации до кластера.
	ciLo := config.ClusterResources(ciLoNode, nodeFuture)
	ciHi := config.ClusterResources(ciHiNode, nodeFuture)
	recommended := config.ClusterResources(recommendedNode, nodeFuture)

	log.Printf("[Q4] доверительный интервал (cv=%.2f, cl=%.2f): recommended=%+v ci_hi=%+v",
		cv, prepared.ConfidenceLevel, recommended, ciHi)

	// Блок 7: сбор офлайн-датасета для многошагового CQL (эпизод = горизонт,
	// шаг = месяц роста). В dry-run — цифровой двойник; без dry-run — РЕАЛЬНАЯ
	// среда (повторные микро-прогоны Docker), т.е. «реальный RL на реальной БД».
	if rc.Episodes > 0 && rc.Runs >= 1 {
		var ev rl.Env
		if rc.DryRun {
			ev = env.NewOracleEnv(nodeFuture, micro, dp)
		} else {
			ev = env.NewMicroEnv(nodeFuture, dp, rc.Runs, testbench.RealProbe(ctx, rc.Runs, int64(rc.MicroCPU)))
			log.Printf("[7] РЕАЛЬНАЯ среда RL: микро-прогоны по месяцам=%d runs=%d (долго, ~%.0f мин)",
				nodeFuture.HorizonMonths, rc.Runs,
				float64(nodeFuture.HorizonMonths)*float64(rc.Runs)*0.7)
		}
		ds := rl.CollectDataset([]rl.Env{ev}, rc.Episodes, int64(rc.Runs)*100+7)
		if err := rl.SaveDataset(ds, "ml_service/offline_dataset.json"); err != nil {
			log.Printf("warning: save offline dataset: %v", err)
		} else {
			log.Printf("[7] офлайн-датасет CQL: %d переходов за %d эпизод(ов) -> ml_service/offline_dataset.json",
				len(ds.Transitions), rc.Episodes)
		}
	}

	// Блок 7: политика возвращает только долю доверительного запаса.
	infoCtx, cancelInfo := context.WithTimeout(ctx, policyTimeout)
	info, err := agent.Info(infoCtx)
	cancelInfo()
	if err != nil {
		log.Printf("warning: policy Info failed (%v), using local policy", err)
		agent = agent_client.LocalPolicy{}
		info, _ = agent.Info(ctx)
	}
	headroom := capacity.HeadroomFraction(baseNode, recommendedNode)
	if headroom <= 0 {
		headroom = info.HeadroomFraction
	}
	if headroom <= 0 {
		headroom = capacity.DefaultHeadroom(config.GetModelParams())
	}
	state := capacity.Features(baseNode, recommendedNode, micro,
		nodeFuture.TargetP95LatencyMS, up.ProdP95LatencyMs, headroom,
		config.GetModelParams().UtilTarget)
	decideCtx, cancelDecide := context.WithTimeout(ctx, policyTimeout)
	decision, err := agent.Decide(decideCtx, state, baseNode, micro,
		nodeFuture.TargetP95LatencyMS, up.ProdP95LatencyMs)
	cancelDecide()
	if err != nil || !decision.Valid {
		reason := "policy returned invalid decision"
		if err != nil {
			reason = err.Error()
		}
		log.Printf("warning: policy Decide failed (%s), using local fallback", reason)
		decision = agent_client.Decision{
			Valid: true, PolicyName: "local", ModelVersion: "fallback",
			Diagnostics: []string{reason},
		}
		info = agent_client.Info{Name: "local", Version: "fallback", StateSchema: "v1", Ready: true}
	}

	// Блок 8: Go применяет ratio, Safety Floor и агрегирует ресурсы.
	finalNode := capacity.RatioVector(baseNode, recommendedNode, decision.Ratio)
	finalNode = model.SafeFloor(finalNode, baseNowNode)
	overrides := []string{fmt.Sprintf("policy-headroom-%.3f", decision.Ratio*headroom)}
	if decision.Ratio == 0 {
		overrides = []string{"base-vector-pass-through"}
	}
	plan := model.FinalCapacityPlan{
		Vector:                 finalNode,
		Reward:                 capacity.Reward(baseNode, finalNode, micro, nodeFuture.TargetP95LatencyMS),
		AppliedSafetyOverrides: overrides,
		PolicyNote: fmt.Sprintf("%s/%s ratio=%.2f headroom=%.3f",
			info.Name, info.Version, decision.Ratio, decision.Ratio*headroom),
		Valid: true,
	}
	policyMode := "local"
	if info.Name != "local" && rc.AgentAddr != "" && rc.AgentAddr != "local" {
		policyMode = "remote"
	}
	policyReport := capacity.PolicyReport{
		Mode: policyMode, Name: info.Name, Version: info.Version,
		StateSchema: info.StateSchema, Ready: info.Ready, Samples: info.Samples,
		Ratio: decision.Ratio, HeadroomFraction: headroom,
		ModelHeadroomFraction: info.HeadroomFraction,
		ActionRatios:          info.ActionRatios, RemoteReward: decision.Reward,
		State: capacity.PolicyStateReport{
			Slack: state.Slack, Headroom: state.Headroom,
			GrowthIdx: state.GrowthIdx, CPUUtil: state.CPUUtil,
		},
		Diagnostics: decision.Diagnostics,
	}

	// Каждый расчёт отправляет онлайн-переход в политику.
	if policyMode == "remote" {
		observeCtx, cancelObserve := context.WithTimeout(ctx, policyTimeout)
		n, obsErr := agent.Observe(observeCtx, agent_client.Observation{
			State: state, Action: capacity.ActionIndex(info.ActionRatios, decision.Ratio),
			Reward: plan.Reward, NextState: state, Done: true, Month: 1,
			Policy: info.Name, Profile: raw.InputHash(),
		})
		cancelObserve()
		if obsErr != nil {
			log.Printf("warning: policy observe: %v", obsErr)
		} else {
			policyReport.Samples = n
			log.Printf("[7] онлайн-наблюдений у политики: %d", n)
		}
	}
	if !rc.DryRun {
		policyReport.MarkColdStart(info)
	}
	log.Printf("[7-8] RL-агент [%s/%s]: ratio=%.2f note=%q reward=%.3f final_node=%+v",
		info.Name, info.Version, decision.Ratio, plan.PolicyNote, plan.Reward, plan.Vector)
	log.Printf("[8] всего этапов пройдено; формирую итоговый отчёт.")

	return emitReport(raw, prepared, baseNow, base, baseNode, dp, micro, up, ciLo, ciHi,
		recommended, plan, policyReport, cv, rc.Episodes)
}

// agentClient возвращает gRPC-политику или локальный fallback.
func agentClient(addr, policyName string) agent_client.Policy {
	if addr == "" || addr == "local" {
		return agent_client.LocalPolicy{}
	}
	c, err := agent_client.NewGRPCNamed(addr, policyName)
	if err != nil {
		log.Printf("warning: ml_service unreachable (%v), using local policy", err)
		return agent_client.LocalPolicy{}
	}
	return c
}

// emitReport печатает JSON-отчёт по кластеру.
func emitReport(raw config.RawSpec, clusterSpec config.PreparedSpec,
	baseNow, base, perNode model.ResourceVector, dp transformer.DownscaleParams,
	micro model.TestMetrics, up transformer.UpscaledReport,
	ciLo, ciHi, recommended model.ResourceVector, plan model.FinalCapacityPlan,
	policyReport capacity.PolicyReport, cv float64, episodes int) error {

	type interval struct {
		Lo float64 `json:"lo"`
		Hi float64 `json:"hi"`
	}
	type report struct {
		APIVersion         string                      `json:"api_version"`
		Kind               string                      `json:"kind"`
		InputHash          string                      `json:"input_hash"`
		SchemaSource       string                      `json:"schema_source,omitempty"`
		SchemaHash         string                      `json:"schema_hash,omitempty"`
		SchemaTables       int                         `json:"schema_tables,omitempty"`
		SchemaIndexes      int                         `json:"schema_indexes,omitempty"`
		ModelParams        config.ModelParams          `json:"model_params"`
		HorizonMonths      int                         `json:"horizon_months"`
		QPSGrowthPerYear   float64                     `json:"qps_growth_percent_per_year"`
		DataGrowthPerYear  float64                     `json:"data_growth_percent_per_year"`
		ConfidenceLevel    float64                     `json:"confidence_level"`
		EffectiveCV        float64                     `json:"effective_cv"`
		RLEpisodes         int                         `json:"rl_episodes"`
		Sharding           map[string]any              `json:"sharding"`
		PerNodeResources   model.ResourceVector        `json:"per_node_resources"`
		ResourcesNow       model.ResourceVector        `json:"resources_now"`
		ResourcesHorizon   model.ResourceVector        `json:"resources_horizon"`
		Recommended        model.ResourceVector        `json:"recommended"`
		ConfidenceInterval map[string]interval         `json:"confidence_interval"`
		BaseVector         model.ResourceVector        `json:"base_vector"`
		FinalVector        model.ResourceVector        `json:"final_vector"`
		Downscale          transformer.DownscaleParams `json:"downscale"`
		MicroMetrics       model.TestMetrics           `json:"micro_metrics"`
		Upscaled           transformer.UpscaledReport  `json:"upscaled"`
		Reward             float64                     `json:"reward"`
		SafetyRules        []string                    `json:"safety_overrides"`
		PolicyNote         string                      `json:"policy_note"`
		Policy             capacity.PolicyReport       `json:"policy"`
		Validation         capacity.ValidationReport   `json:"validation"`
		EvalMetrics        map[string]any              `json:"eval_metrics"`
	}
	ci := map[string]interval{
		"vcpu":                 {Lo: float64(ciLo.VCPU), Hi: float64(ciHi.VCPU)},
		"ram_mb":               {Lo: float64(ciLo.RAMMB), Hi: float64(ciHi.RAMMB)},
		"disk_gb":              {Lo: float64(ciLo.DiskGB), Hi: float64(ciHi.DiskGB)},
		"disk_iops":            {Lo: float64(ciLo.DiskIOPS), Hi: float64(ciHi.DiskIOPS)},
		"disk_throughput_mbps": {Lo: ciLo.DiskThroughputMBs, Hi: ciHi.DiskThroughputMBs},
		"wal_rate_mbs":         {Lo: ciLo.WALRateMBs, Hi: ciHi.WALRateMBs},
	}
	finalCluster := config.ClusterResources(plan.Vector, clusterSpec)
	validation := capacity.ValidatePlan(finalCluster, base, recommended, up, micro)
	schemaSource, schemaHash, schemaTables, schemaIndexes := "legacy", "", 0, 0
	if raw.Schema != nil {
		schemaSource = "declared"
		schemaHash = raw.Schema.Hash()
		schemaTables = raw.Schema.TableCount()
		schemaIndexes = raw.Schema.IndexCount()
	}
	r := report{
		APIVersion:        raw.APIVersion,
		Kind:              raw.Kind,
		InputHash:         raw.InputHash(),
		SchemaSource:      schemaSource,
		SchemaHash:        schemaHash,
		SchemaTables:      schemaTables,
		SchemaIndexes:     schemaIndexes,
		ModelParams:       config.GetModelParams(),
		HorizonMonths:     clusterSpec.HorizonMonths,
		QPSGrowthPerYear:  clusterSpec.QPSGrowthPercentPerYear,
		DataGrowthPerYear: clusterSpec.DataGrowthPercentPerYear,
		ConfidenceLevel:   clusterSpec.ConfidenceLevel,
		EffectiveCV:       cv,
		RLEpisodes:        episodes,
		Sharding: map[string]any{
			"enabled":                      raw.Sharding.Enabled || clusterSpec.ShardCount > 1,
			"distribution":                 raw.Sharding.Distribution,
			"shard_count":                  clusterSpec.ShardCount,
			"hotspot_imbalance":            clusterSpec.ShardImbalance,
			"coordinator_overhead_percent": clusterSpec.CoordinatorOverheadPercent,
		},
		PerNodeResources:   perNode,
		ResourcesNow:       baseNow,
		ResourcesHorizon:   base,
		Recommended:        recommended,
		ConfidenceInterval: ci,
		BaseVector:         base,
		FinalVector:        finalCluster,
		Downscale:          dp,
		MicroMetrics:       micro,
		Upscaled:           up,
		Reward:             plan.Reward,
		SafetyRules:        plan.AppliedSafetyOverrides,
		PolicyNote:         plan.PolicyNote,
		Policy:             policyReport,
		Validation:         validation,
		EvalMetrics:        evalOf(recommended, base, micro),
	}
	out, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Println(string(out))
	return err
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
		"mape_measured": nil, // заполняется на этапе валидации по реальным замерам
	}
}
