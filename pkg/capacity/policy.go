package capacity

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
	"github.com/mgfallen/init-capacity-planner/pkg/agent_client"
)

// PolicyStateReport — признаки состояния, отправленные политике.
type PolicyStateReport struct {
	Slack     float64 `json:"slack"`
	Headroom  float64 `json:"headroom"`
	GrowthIdx float64 `json:"growth_idx"`
	CPUUtil   float64 `json:"cpu_util"`
}

// PolicyReport — метаданные модели и её решение; Go применяет ratio.
type PolicyReport struct {
	Mode                  string            `json:"mode"`
	Name                  string            `json:"name"`
	Version               string            `json:"version"`
	StateSchema           string            `json:"state_schema"`
	Ready                 bool              `json:"ready"`
	Samples               int64             `json:"samples"`
	Ratio                 float64           `json:"ratio"`
	HeadroomFraction      float64           `json:"headroom_fraction"`
	ModelHeadroomFraction float64           `json:"model_headroom_fraction"`
	ActionRatios          []float64         `json:"action_ratios,omitempty"`
	RemoteReward          float64           `json:"remote_reward"`
	State                 PolicyStateReport `json:"state"`
	Diagnostics           []string          `json:"diagnostics,omitempty"`
	ColdStart             bool              `json:"cold_start"`
	HistorySamples        int64             `json:"history_samples"`
	SyntheticSamples      int64             `json:"synthetic_samples"`
}

// ValidationReport — сверка заказа с базой и рекомендацией.
type ValidationReport struct {
	Verdict            string             `json:"verdict"`
	SLACompliant       bool               `json:"sla_compliant"`
	FinalVsBase        map[string]float64 `json:"final_vs_base_pct"`
	FinalVsRecommended map[string]float64 `json:"final_vs_recommended_pct"`
	Overprovisioned    []string           `json:"overprovisioned,omitempty"`
	Underprovisioned   []string           `json:"underprovisioned,omitempty"`
	Notes              []string           `json:"notes,omitempty"`
}

// openPolicy выбирает внешнюю политику или локальный fallback.
func openPolicy(ctx context.Context, opts Options) (agent_client.Policy, agent_client.Info, string, []string) {
	timeout := opts.PolicyTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	infoCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if opts.Policy != nil {
		info, err := opts.Policy.Info(infoCtx)
		if err != nil {
			return opts.Policy, agent_client.Info{Name: "custom", Ready: true}, "custom",
				[]string{fmt.Sprintf("custom policy Info failed: %v", err)}
		}
		return opts.Policy, info, "custom", nil
	}
	if opts.PolicyAddr == "" || opts.PolicyAddr == "local" {
		info, _ := agent_client.LocalPolicy{}.Info(infoCtx)
		return agent_client.LocalPolicy{}, info, "local", nil
	}
	client, err := agent_client.SharedNamed(opts.PolicyAddr, opts.PolicyName)
	if err != nil {
		info, _ := agent_client.LocalPolicy{}.Info(infoCtx)
		return agent_client.LocalPolicy{}, info, "local",
			[]string{fmt.Sprintf("policy %s unavailable: %v; using local fallback", opts.PolicyAddr, err)}
	}
	info, err := client.Info(infoCtx)
	if err != nil {
		info, _ = agent_client.LocalPolicy{}.Info(infoCtx)
		return agent_client.LocalPolicy{}, info, "local",
			[]string{fmt.Sprintf("policy Info failed: %v; using local fallback", err)}
	}
	return client, info, "remote", nil
}

// Features собирает состояние v1 для политики.
func Features(base, recommended model.ResourceVector, micro model.TestMetrics,
	targetP95, upscaledP95, headroomFraction, utilTarget float64) agent_client.State {
	slack := 0.0
	if targetP95 > 0 {
		slack = clamp01((targetP95 - upscaledP95) / targetP95)
	}
	headroom := headroomFraction
	if headroom <= 0 {
		headroom = HeadroomFraction(base, recommended)
	}
	cpu := micro.CPUUtilPercent / 100.0
	if cpu <= 0 {
		cpu = utilTarget
	}
	return agent_client.State{
		Slack:     clamp01(slack),
		Headroom:  clamp01(headroom),
		GrowthIdx: 1.0,
		CPUUtil:   clamp01(cpu),
	}
}

// RatioVector интерполирует базу и рекомендацию по ratio.
func RatioVector(base, recommended model.ResourceVector, ratio float64) model.ResourceVector {
	ratio = clamp01(ratio)
	out := base
	out.VCPU = lerpInt(base.VCPU, recommended.VCPU, ratio)
	out.RAMMB = lerpInt(base.RAMMB, recommended.RAMMB, ratio)
	out.DiskGB = lerpInt(base.DiskGB, recommended.DiskGB, ratio)
	out.DiskIOPS = lerpInt(base.DiskIOPS, recommended.DiskIOPS, ratio)
	out.DiskThroughputMBs = lerpFloat(base.DiskThroughputMBs, recommended.DiskThroughputMBs, ratio)
	out.WALRateMBs = lerpFloat(base.WALRateMBs, recommended.WALRateMBs, ratio)
	return model.SafeFloor(out, base)
}

func lerpInt(base, target int64, ratio float64) int64 {
	if target <= base {
		return base
	}
	return base + int64(math.Ceil(float64(target-base)*ratio))
}

func lerpFloat(base, target, ratio float64) float64 {
	if target <= base {
		return base
	}
	return base + (target-base)*ratio
}

// HeadroomVector применяет запас к базе; диск не масштабируется.
func HeadroomVector(base model.ResourceVector, ratio, headroomFraction float64) model.ResourceVector {
	ratio = clamp01(ratio)
	if headroomFraction < 0 {
		headroomFraction = 0
	}
	scale := 1 + ratio*headroomFraction
	out := base
	out.VCPU = scaleComponent(base.VCPU, scale)
	out.RAMMB = scaleComponent(base.RAMMB, scale)
	out.DiskIOPS = scaleComponent(base.DiskIOPS, scale)
	out.DiskThroughputMBs = base.DiskThroughputMBs * scale
	out.WALRateMBs = base.WALRateMBs * scale
	return model.SafeFloor(out, base)
}

func scaleComponent(v int64, scale float64) int64 {
	if v <= 0 {
		return v
	}
	return int64(math.Ceil(float64(v) * scale))
}

// HeadroomFraction — запас рекомендации поверх базы.
func HeadroomFraction(base, target model.ResourceVector) float64 {
	sum, n := 0.0, 0
	add := func(b, t int64) {
		if b > 0 {
			sum += float64(t)/float64(b) - 1
			n++
		}
	}
	add(base.VCPU, target.VCPU)
	add(base.RAMMB, target.RAMMB)
	add(base.DiskIOPS, target.DiskIOPS)
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

// decidePolicy спрашивает модель и пересчитывает награду в Go.
func decidePolicy(ctx context.Context, opts Options, mode string, client agent_client.Policy,
	info agent_client.Info, state agent_client.State, base, baseNow, recommended model.ResourceVector,
	micro model.TestMetrics, targetP95, upscaledP95, defaultHeadroom float64,
	profile string) (model.FinalCapacityPlan, PolicyReport) {
	report := PolicyReport{
		Mode:                  mode,
		Name:                  info.Name,
		Version:               info.Version,
		StateSchema:           info.StateSchema,
		Ready:                 info.Ready,
		Samples:               info.Samples,
		HeadroomFraction:      defaultHeadroom,
		ModelHeadroomFraction: info.HeadroomFraction,
		ActionRatios:          append([]float64(nil), info.ActionRatios...),
		State: PolicyStateReport{
			Slack: state.Slack, Headroom: state.Headroom,
			GrowthIdx: state.GrowthIdx, CPUUtil: state.CPUUtil,
		},
	}
	if report.Name == "" {
		report.Name = "unknown"
	}
	if report.StateSchema == "" {
		report.StateSchema = "v1"
	}

	timeout := opts.PolicyTimeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	decideCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	decision, err := client.Decide(decideCtx, state, base, micro, targetP95, upscaledP95)
	decisionOK := err == nil && decision.Valid
	if err != nil {
		report.Diagnostics = append(report.Diagnostics, fmt.Sprintf("policy Decide failed: %v", err))
		decision = agent_client.Decision{Valid: true}
	}
	ratio := clamp01(decision.Ratio)
	if !decision.Valid {
		report.Diagnostics = append(report.Diagnostics, "policy marked the decision invalid; using base vector")
		ratio = 0
	}
	if decision.PolicyName != "" {
		report.Name = decision.PolicyName
	}
	if decision.ModelVersion != "" {
		report.Version = decision.ModelVersion
	}
	report.Ratio = ratio
	report.RemoteReward = decision.Reward
	report.Diagnostics = append(report.Diagnostics, decision.Diagnostics...)

	// Запас берём из рекомендации Go; headroom модели — только fallback.
	headroom := defaultHeadroom
	if headroom <= 0 {
		headroom = info.HeadroomFraction
	}
	if headroom < 0 {
		headroom = 0
	}
	report.HeadroomFraction = headroom

	vector := RatioVector(base, recommended, ratio)
	// Не опускаемся ниже текущей потребности.
	vector = model.SafeFloor(vector, baseNow)

	overrides := []string{}
	if ratio == 0 {
		overrides = append(overrides, "base-vector-pass-through")
	} else {
		overrides = append(overrides, fmt.Sprintf("policy-headroom-%.3f", ratio*headroom))
	}

	plan := model.FinalCapacityPlan{
		Vector:                 vector,
		Reward:                 Reward(base, vector, micro, targetP95),
		AppliedSafetyOverrides: overrides,
		PolicyNote: fmt.Sprintf("%s/%s ratio=%.2f headroom=%.3f",
			report.Name, report.Version, ratio, ratio*headroom),
		Valid: true,
	}

	// Каждый расчёт отправляет переход (s, a, r, s', done) в буфер.
	if !opts.DisableObserve && decisionOK && mode != "local" {
		observeCtx, cancelObs := context.WithTimeout(ctx, timeout)
		obs := agent_client.Observation{
			State: state, Action: ActionIndex(info.ActionRatios, ratio),
			Reward: plan.Reward, NextState: state, Done: true,
			Month: 1, Policy: report.Name, Profile: profile,
		}
		if n, obsErr := client.Observe(observeCtx, obs); obsErr != nil {
			report.Diagnostics = append(report.Diagnostics, fmt.Sprintf("policy Observe failed: %v", obsErr))
		} else {
			report.Samples = n
		}
		cancelObs()
	}
	if opts.Mode == ModeFull && !opts.DryRun {
		report.MarkColdStart(info)
	}
	return plan, report
}

// MarkColdStart помечает отчёт как старт без production-истории.
func (r *PolicyReport) MarkColdStart(info agent_client.Info) {
	r.ColdStart = info.Metadata["cold_start"] != "disabled"
	r.HistorySamples = 0
	r.SyntheticSamples = r.Samples
}

// ActionIndex отображает ratio на дискретное действие модели.
func ActionIndex(ratios []float64, ratio float64) int32 {
	if len(ratios) == 0 {
		return 0
	}
	best, bestDist := 0, math.Inf(1)
	for i, r := range ratios {
		if d := math.Abs(r - ratio); d < bestDist {
			best, bestDist = i, d
		}
	}
	return int32(best)
}

// Reward — награда Блока 7: SLA-штраф минус избыточный запас.
func Reward(base, final model.ResourceVector, metrics model.TestMetrics,
	targetP95 float64) float64 {
	reward := 0.0
	switch {
	case metrics.ErrorsPct > 5.0:
		reward -= 50.0
	case metrics.ErrorsPct > 1.0:
		reward -= 20.0
	}
	if targetP95 > 0 && metrics.P95LatencyMs > targetP95 {
		reward -= 15.0
	}
	ratio := 0.0
	n := 0
	add := func(f, b float64) {
		if b > 0 {
			ratio += f / b
			n++
		}
	}
	add(float64(final.VCPU), float64(base.VCPU))
	add(float64(final.RAMMB), float64(base.RAMMB))
	add(float64(final.DiskIOPS), float64(base.DiskIOPS))
	if n > 0 {
		ratio /= float64(n)
	}
	excess := (ratio - 1.0) * 100.0
	reward += 10.0 - 0.5*excess
	return reward
}

// ValidatePlan ставит balanced, overprovisioned или underprovisioned.
func ValidatePlan(final, base, recommended model.ResourceVector,
	up transformer.UpscaledReport, micro model.TestMetrics) ValidationReport {
	type component struct {
		name    string
		f, b, r int64
	}
	components := []component{
		{"vcpu", final.VCPU, base.VCPU, recommended.VCPU},
		{"ram_mb", final.RAMMB, base.RAMMB, recommended.RAMMB},
		{"disk_gb", final.DiskGB, base.DiskGB, recommended.DiskGB},
		{"disk_iops", final.DiskIOPS, base.DiskIOPS, recommended.DiskIOPS},
	}
	report := ValidationReport{
		SLACompliant:       up.ProdSlaMet && micro.ErrorsPct <= 1.0,
		FinalVsBase:        map[string]float64{},
		FinalVsRecommended: map[string]float64{},
	}
	for _, c := range components {
		if c.b <= 0 {
			continue
		}
		vsBase := (float64(c.f)/float64(c.b) - 1) * 100
		report.FinalVsBase[c.name] = round2(vsBase)
		if c.f < c.b {
			report.Underprovisioned = append(report.Underprovisioned, c.name)
		}
		if c.r > 0 {
			vsRec := (float64(c.f)/float64(c.r) - 1) * 100
			report.FinalVsRecommended[c.name] = round2(vsRec)
			if float64(c.f) > float64(c.r)*1.05 {
				report.Overprovisioned = append(report.Overprovisioned, c.name)
			}
		}
	}
	switch {
	case len(report.Underprovisioned) > 0 || !report.SLACompliant:
		report.Verdict = "underprovisioned"
		report.Notes = append(report.Notes, "заказ ниже аналитической базы или нарушает SLA")
	case len(report.Overprovisioned) > 0:
		report.Verdict = "overprovisioned"
		report.Notes = append(report.Notes, "заказ выше рекомендации более чем на 5%")
	default:
		report.Verdict = "balanced"
		report.Notes = append(report.Notes, "заказ в пределах базы и рекомендации")
	}
	if !up.ProdSlaMet {
		report.Notes = append(report.Notes, "upscaled P95 не укладывается в целевой SLA")
	}
	if micro.ErrorsPct > 1.0 {
		report.Notes = append(report.Notes, fmt.Sprintf("доля ошибок микро-теста %.2f%%", micro.ErrorsPct))
	}
	return report
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// DefaultHeadroom возвращает согласованный с моделью запас поверх базы.
func DefaultHeadroom(p config.ModelParams) float64 {
	if p.HeadroomFraction() > 0 {
		return p.HeadroomFraction()
	}
	return 0.1645
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
