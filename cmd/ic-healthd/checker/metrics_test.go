package checker

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"

	"github.com/lxc/incus-compose/shared"
)

func TestMetricsInstanceHealth(t *testing.T) {
	// Reset the series tracker so this test starts clean.
	healthSeries = map[string]struct{}{}

	instances := map[string]*instance{
		"p/web-1": {name: "web-1", project: "p", status: shared.HealthStatusHealthy},
		"p/web-2": {name: "web-2", project: "p", status: shared.HealthStatusUnhealthy},
		"p/web-3": {name: "web-3", project: "p", status: shared.HealthStatusStarting},
		"p/web-4": {name: "web-4", project: "p", status: shared.HealthStatusStopped},
		"p/web-5": {name: "web-5", project: "p", status: ""},
	}

	updateInstanceMetrics(instances)

	assert.Equal(t, float64(1), testutil.ToFloat64(instancesGauge.WithLabelValues(shared.HealthStatusHealthy)))
	assert.Equal(t, float64(1), testutil.ToFloat64(instancesGauge.WithLabelValues(shared.HealthStatusUnhealthy)))
	assert.Equal(t, float64(1), testutil.ToFloat64(instancesGauge.WithLabelValues(shared.HealthStatusStarting)))
	assert.Equal(t, float64(1), testutil.ToFloat64(instancesGauge.WithLabelValues(shared.HealthStatusStopped)))
	assert.Equal(t, float64(1), testutil.ToFloat64(instancesGauge.WithLabelValues(shared.HealthStatusUnknown)))

	// Per-instance health enum values.
	assert.Equal(t, float64(2), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-1")), "healthy")
	assert.Equal(t, float64(3), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-2")), "unhealthy")
	assert.Equal(t, float64(1), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-3")), "starting")
	assert.Equal(t, float64(4), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-4")), "stopped")
	assert.Equal(t, float64(0), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-5")), "unknown")
}

func TestMetricsInstanceRemovalDeletesSeries(t *testing.T) {
	healthSeries = map[string]struct{}{}

	instances := map[string]*instance{
		"p/web-1": {name: "web-1", project: "p", status: shared.HealthStatusHealthy},
		"p/web-2": {name: "web-2", project: "p", status: shared.HealthStatusUnhealthy},
	}

	updateInstanceMetrics(instances)

	assert.Equal(t, float64(2), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-1")))
	assert.Equal(t, float64(3), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-2")))

	// Remove web-2 and update: its series must be gone.
	delete(instances, "p/web-2")
	updateInstanceMetrics(instances)

	assert.Equal(t, float64(2), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-1")))
	assert.Equal(t, float64(0), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-2")), "deleted series reads 0")
}

func TestMetricsStatusTransitionSameSeries(t *testing.T) {
	healthSeries = map[string]struct{}{}

	instances := map[string]*instance{
		"p/web-1": {name: "web-1", project: "p", status: shared.HealthStatusHealthy},
	}

	updateInstanceMetrics(instances)
	assert.Equal(t, float64(2), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-1")))

	// Transition healthy -> unhealthy: same series, new value, no stale label set.
	instances["p/web-1"].status = shared.HealthStatusUnhealthy
	updateInstanceMetrics(instances)
	assert.Equal(t, float64(3), testutil.ToFloat64(instanceHealth.WithLabelValues("p", "web-1")))
}

func TestMetricsRecordState(t *testing.T) {
	s := newScheduler(t)
	inst := s.add("web-1", testConfig())

	checksBefore := testutil.ToFloat64(checksTotal.WithLabelValues("passed"))

	// When metrics are disabled:
	s.metrics = false
	res := s.checked(t, inst, nil)
	s.result(res)
	assert.Equal(t, checksBefore, testutil.ToFloat64(checksTotal.WithLabelValues("passed")))

	// When metrics are enabled:
	s.metrics = true
	res = s.checked(t, inst, nil)
	s.result(res)
	assert.Equal(t, checksBefore+1, testutil.ToFloat64(checksTotal.WithLabelValues("passed")))
}

func TestMetricsCheckDurationAndTimestamp(t *testing.T) {
	s := newScheduler(t)
	s.metrics = true
	inst := s.add("web-1", testConfig())

	// Simulate a completed check with a known duration.
	res := s.checked(t, inst, nil)
	res.duration = 1500 * time.Millisecond
	s.result(res)

	// Duration was observed into the histogram.
	count := testutil.CollectAndCount(checkDuration)
	assert.Equal(t, 1, count, "one duration observation recorded")

	// Timestamp was set.
	ts := testutil.ToFloat64(lastCheckTimestamp.WithLabelValues(inst.project, inst.name))
	assert.Greater(t, ts, float64(0))
	assert.LessOrEqual(t, ts, float64(time.Now().Unix()))
}
