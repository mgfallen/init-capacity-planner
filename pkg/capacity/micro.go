package capacity

import "github.com/mgfallen/init-capacity-planner/internal/model"

// AggregateMicro усредняет реальные сэмплы микро-теста.
func AggregateMicro(samples []model.TestMetrics) model.TestMetrics {
	if len(samples) == 0 {
		return model.TestMetrics{}
	}
	var out model.TestMetrics
	for _, s := range samples {
		out.P95LatencyMs += s.P95LatencyMs
		out.CPUUtilPercent += s.CPUUtilPercent
		out.RAMUsagePercent += s.RAMUsagePercent
		out.CacheHitRatio += s.CacheHitRatio
		out.QPS += s.QPS
		out.TxThroughput += s.TxThroughput
		out.MeanLatencyMs += s.MeanLatencyMs
		out.ErrorsPct += s.ErrorsPct
		out.P95Samples += s.P95Samples
		out.P95Estimated = out.P95Estimated || s.P95Estimated
		if out.CacheHitSource == "" {
			out.CacheHitSource = s.CacheHitSource
		} else if s.CacheHitSource != "" && out.CacheHitSource != s.CacheHitSource {
			out.CacheHitSource = "mixed"
		}
	}
	n := float64(len(samples))
	out.P95LatencyMs /= n
	out.CPUUtilPercent /= n
	out.RAMUsagePercent /= n
	out.CacheHitRatio /= n
	out.QPS /= n
	out.TxThroughput /= n
	out.MeanLatencyMs /= n
	out.ErrorsPct /= n
	return out
}
