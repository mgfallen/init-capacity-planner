package capacity

import (
	"github.com/mgfallen/init-capacity-planner/internal/config"
	"github.com/mgfallen/init-capacity-planner/internal/model"
	"github.com/mgfallen/init-capacity-planner/internal/transformer"
)

// Interval — доверительный интервал компонента ресурсного вектора.
type Interval struct {
	Lo float64 `json:"lo"`
	Hi float64 `json:"hi"`
}

// Report — итоговый отчёт конвейера; схема общая с CLI.
type Report struct {
	APIVersion        string                      `json:"api_version"`
	Kind              string                      `json:"kind"`
	InputHash         string                      `json:"input_hash"`
	SchemaSource      string                      `json:"schema_source,omitempty"`
	SchemaHash        string                      `json:"schema_hash,omitempty"`
	SchemaTables      int                         `json:"schema_tables,omitempty"`
	SchemaIndexes     int                         `json:"schema_indexes,omitempty"`
	ModelParams       config.ModelParams          `json:"model_params"`
	HorizonMonths     int                         `json:"horizon_months"`
	QPSGrowthPerYear  float64                     `json:"qps_growth_percent_per_year"`
	DataGrowthPerYear float64                     `json:"data_growth_percent_per_year"`
	ConfidenceLevel   float64                     `json:"confidence_level"`
	EffectiveCV       float64                     `json:"effective_cv"`
	RLEpisodes        int                         `json:"rl_episodes"`
	Sharding          map[string]any              `json:"sharding"`
	PerNodeResources  model.ResourceVector        `json:"per_node_resources"`
	ResourcesNow      model.ResourceVector        `json:"resources_now"`
	ResourcesHorizon  model.ResourceVector        `json:"resources_horizon"`
	Recommended       model.ResourceVector        `json:"recommended"`
	Confidence        map[string]Interval         `json:"confidence_interval"`
	BaseVector        model.ResourceVector        `json:"base_vector"`
	FinalVector       model.ResourceVector        `json:"final_vector"`
	Downscale         transformer.DownscaleParams `json:"downscale"`
	MicroMetrics      model.TestMetrics           `json:"micro_metrics"`
	MicroSamples      []model.TestMetrics         `json:"micro_samples,omitempty"`
	Upscaled          transformer.UpscaledReport  `json:"upscaled"`
	Reward            float64                     `json:"reward"`
	SafetyRules       []string                    `json:"safety_overrides"`
	PolicyNote        string                      `json:"policy_note"`
	Policy            PolicyReport                `json:"policy"`
	Validation        ValidationReport            `json:"validation"`
	EvalMetrics       map[string]any              `json:"eval_metrics"`
}
