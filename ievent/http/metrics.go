package http

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// lastEventTimestamp records when an event last walked the chain, as Unix
	// seconds. Zero means no event has been seen yet, so an alert on
	// time() - http_last_event_timestamp_seconds > N fires on a silent startup
	// rather than being masked by the process start time.
	lastEventTimestamp = promauto.NewGauge(prometheus.GaugeOpts{
		Subsystem: name,
		Name:      "last_event_timestamp_seconds",
		Help:      "Unix timestamp of the last event that walked the chain; 0 if none yet.",
	})
)
