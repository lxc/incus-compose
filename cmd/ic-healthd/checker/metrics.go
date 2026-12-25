package checker

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/lxc/incus-compose/shared"
)

var (
	instancesGauge = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Subsystem: name,
		Name:      "instances",
		Help:      "Number of watched instances by health status.",
	}, []string{"status"})

	// instanceHealth is one series per watched instance, valued by status
	// enum rather than a status label: a transition is a Set on the same
	// series, so no stale label set is left behind. The series is deleted
	// when the instance leaves the map.
	instanceHealth = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Subsystem: name,
		Name:      "instance_health",
		Help:      "Health status of each watched instance: 0=unknown, 1=starting, 2=healthy, 3=unhealthy, 4=stopped.",
	}, []string{"project", "instance"})

	checksTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Subsystem: name,
		Name:      "checks_total",
		Help:      "Number of health check executions, by result.",
	}, []string{"result"})

	// checkDuration measures how long one check exec took. No result label:
	// the duration of a failed check is as valid a data point as a passed
	// one, and checks_total{result} already counts outcomes. Buckets run
	// from 100ms to ~51s, covering sub-second probes through the default 30s
	// timeout.
	checkDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Subsystem: name,
		Name:      "check_duration_seconds",
		Help:      "Duration of health check execs.",
		Buckets:   prometheus.ExponentialBuckets(0.1, 2, 10),
	}, []string{"project", "instance"})

	// lastCheckTimestamp is when a check last completed for an instance, as
	// Unix seconds. Zero means no check has completed yet.
	lastCheckTimestamp = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Subsystem: name,
		Name:      "last_check_timestamp_seconds",
		Help:      "Unix timestamp of the last completed health check per instance; 0 if none yet.",
	}, []string{"project", "instance"})

	restartsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Subsystem: name,
		Name:      "restarts_total",
		Help:      "Number of instance restarts attempted, by result.",
	}, []string{"result"})

	poolRefusals = promauto.NewCounterVec(prometheus.CounterOpts{
		Subsystem: name,
		Name:      "pool_refusals_total",
		Help:      "Number of actions deferred because worker pools were saturated, by pool.",
	}, []string{"pool"})
)

// healthValue maps a status string to its instance_health enum value.
func healthValue(status string) float64 {
	switch status {
	case shared.HealthStatusStarting:
		return 1
	case shared.HealthStatusHealthy:
		return 2
	case shared.HealthStatusUnhealthy:
		return 3
	case shared.HealthStatusStopped:
		return 4
	default:
		return 0
	}
}
