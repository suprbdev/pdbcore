package metrics

import (
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// pluginBuckets fit calls of a loaded plugin, which take microseconds and
// time out after 100 ms by default.
var pluginBuckets = []float64{1e-6, 2.5e-6, 5e-6, 1e-5, 2.5e-5, 5e-5, 1e-4, 2.5e-4, 5e-4, 1e-3, 5e-3, 2.5e-2, 0.1}

// RegisterPlugins exports the calls of loaded plugins as namespace_plugin_*
// metrics and returns the function recording one, a loader.Observer. On a nil
// Metrics it returns nil and no error.
func (m *Metrics) RegisterPlugins() (func(plugin, hook, result string, took time.Duration), error) {
	if m == nil {
		return nil, nil
	}
	return RegisterPluginsOn(m.reg, m.namespace)
}

// RegisterPluginsOn is [Metrics.RegisterPlugins] on reg, without the
// ConstLabels of any Metrics: for plugins shared by several Metrics on a
// registry from [NewRegistry].
func RegisterPluginsOn(reg prometheus.Registerer, namespace string) (func(plugin, hook, result string, took time.Duration), error) {
	calls := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace, Subsystem: "plugin", Name: "calls_total",
		Help: "Calls of loaded plugins, by plugin, hook (names, request) and result (ok, rejected, error).",
	}, []string{"plugin", "hook", "result"})
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace, Subsystem: "plugin", Name: "call_duration_seconds",
		Help:    "Duration of one call of a loaded plugin, by plugin and hook.",
		Buckets: pluginBuckets,
	}, []string{"plugin", "hook"})
	for _, c := range []prometheus.Collector{calls, duration} {
		if err := reg.Register(c); err != nil {
			return nil, fmt.Errorf("metrics: plugins: %w", err)
		}
	}
	return func(plugin, hook, result string, took time.Duration) {
		calls.WithLabelValues(plugin, hook, result).Inc()
		duration.WithLabelValues(plugin, hook).Observe(took.Seconds())
	}, nil
}
