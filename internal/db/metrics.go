package db

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type metrics struct {
	duration       prometheus.Histogram
	errors         prometheus.Counter
	completed      *prometheus.CounterVec
	purged         prometheus.Counter
	undecryptable  prometheus.Counter
	emergencyTexts *prometheus.CounterVec
	bounceBacks    *prometheus.CounterVec
	failovers      *prometheus.CounterVec
	acknowledged   *prometheus.HistogramVec
}

var finalStatuses = map[MessageKind][]MessageStatus{
	KindMessage:      {StatusDelivered, StatusFailed, StatusExpired, StatusReplaced},
	KindStatusReport: {StatusDelivered, StatusFailed, StatusExpired},
}

func newMetrics() metrics {
	return metrics{
		completed: newCompleted(),
		emergencyTexts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellasmsc_emergency_texts_total",
			Help: "Emergency texts that reached an outcome, by service and outcome (delivered, bounced, failed).",
		}, []string{"service", "outcome"}),
		bounceBacks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellasmsc_emergency_bounce_backs_total",
			Help: "Emergency texts that could not be routed, by service and reason (no_esme, suspended, refused, timeout).",
		}, []string{"service", "reason"}),
		failovers: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ellasmsc_emergency_failovers_total",
			Help: "Emergency texts moved to the next ESME of their service.",
		}, []string{"service"}),
		acknowledged: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "ellasmsc_emergency_text_ack_duration_seconds",
			Help:    "Time from the intake of an emergency text to its acknowledgement by an ESME.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 300},
		}, []string{"service"}),
		undecryptable: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ellasmsc_encryption_undecryptable_reads_total",
			Help: "Reads of stored message content that failed decryption for good. The content is left out.",
		}),
		purged: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ellasmsc_messages_purged_total",
			Help: "Short messages deleted once their retention period passed, with their status reports and delivery attempts.",
		}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:                            "ellasmsc_database_query_duration_seconds",
			Help:                            "Duration of database calls, the wait for the connection, statements, transaction and row scanning included.",
			Buckets:                         []float64{.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 5},
			NativeHistogramBucketFactor:     1.1,
			NativeHistogramMaxBucketNumber:  100,
			NativeHistogramMinResetDuration: time.Hour,
		}),
		errors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ellasmsc_database_query_errors_total",
			Help: "Database calls that failed. A record not found or a duplicate message is a result, not a failure.",
		}),
	}
}

func newCompleted() *prometheus.CounterVec {
	completed := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "ellasmsc_messages_completed_total",
		Help: "Short messages and status reports that reached a final status, by type (message, status_report) and " +
			"status (delivered, failed, expired, and replaced for a message).",
	}, []string{"type", "status"})

	for kind, statuses := range finalStatuses {
		for _, status := range statuses {
			completed.WithLabelValues(string(kind), string(status))
		}
	}

	return completed
}

type completion struct {
	kind   MessageKind
	status MessageStatus
}

func (m metrics) count(completed []completion) {
	for _, done := range completed {
		m.completed.WithLabelValues(string(done.kind), string(done.status)).Inc()
	}
}

func completions(kind MessageKind, status MessageStatus, n int) []completion {
	out := make([]completion, n)
	for i := range out {
		out[i] = completion{kind, status}
	}

	return out
}

func (d *DB) observe(err *error) func() {
	start := time.Now()

	return func() {
		d.metrics.duration.Observe(time.Since(start).Seconds())

		if failed(*err) {
			d.metrics.errors.Inc()
		}
	}
}

func failed(err error) bool {
	return err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrDuplicate) &&
		!errors.Is(err, ErrAlreadyExists) && !errors.Is(err, ErrNoRoute) && !errors.Is(err, ErrRouteOverlap) &&
		!errors.Is(err, ErrEmergencyNumber) && !errors.Is(err, ErrInUse) && !errors.Is(err, ErrMobileOTA)
}

func (d *DB) Collectors() []prometheus.Collector {
	return []prometheus.Collector{
		d.metrics.duration, d.metrics.errors,
		storageCollector{path: d.path},
		d.metrics.completed,
		d.metrics.purged,
		d.metrics.undecryptable,
		d.metrics.emergencyTexts,
		d.metrics.bounceBacks,
		d.metrics.failovers,
		d.metrics.acknowledged,
		emergencyCollector{d: d},
	}
}

func (m metrics) emergency(r EmergencyResult) {
	if r.Service == "" {
		return
	}

	if r.FailedOver {
		m.failovers.WithLabelValues(r.Service).Inc()
	}

	if r.Outcome == "" {
		return
	}

	m.emergencyTexts.WithLabelValues(r.Service, string(r.Outcome)).Inc()

	if r.Reason != "" {
		m.bounceBacks.WithLabelValues(r.Service, string(r.Reason)).Inc()
	}

	if r.Outcome == EmergencyDelivered {
		m.acknowledged.WithLabelValues(r.Service).Observe(r.Acknowledged.Seconds())
	}
}

var (
	emergencyAvailableDesc = prometheus.NewDesc("ellasmsc_emergency_service_available",
		"1 when the emergency service is not suspended and at least one of its ESMEs is bound as a receiver on a node.",
		[]string{"service"}, nil)
	emergencySuspendedDesc = prometheus.NewDesc("ellasmsc_emergency_service_suspended",
		"1 when the emergency service is suspended.", []string{"service"}, nil)
)

type emergencyCollector struct {
	d *DB
}

func (c emergencyCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{emergencyAvailableDesc, emergencySuspendedDesc} {
		ch <- d
	}
}

func (c emergencyCollector) Collect(ch chan<- prometheus.Metric) {
	services, err := c.d.EmergencyAvailability(context.Background())
	if err != nil {
		ch <- prometheus.NewInvalidMetric(emergencyAvailableDesc, err)
		return
	}

	for _, s := range services {
		for desc, v := range map[*prometheus.Desc]bool{emergencyAvailableDesc: s.Available, emergencySuspendedDesc: s.Suspended} {
			ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, boolValue(v), s.Name)
		}
	}
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}

	return 0
}

var storageDesc = prometheus.NewDesc(
	"ellasmsc_database_storage_bytes",
	"Size of the database on disk, by file: the main file and its write-ahead log.",
	[]string{"file"}, nil,
)

type storageCollector struct {
	path string
}

func (c storageCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- storageDesc
}

func (c storageCollector) Collect(ch chan<- prometheus.Metric) {
	for _, f := range []struct{ label, path string }{{"main", c.path}, {"wal", c.path + "-wal"}} {
		size, err := fileSize(f.path)
		if err != nil {
			ch <- prometheus.NewInvalidMetric(storageDesc, err)
			continue
		}

		ch <- prometheus.MustNewConstMetric(storageDesc, prometheus.GaugeValue, float64(size), f.label)
	}
}

func fileSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	if err != nil {
		return 0, err
	}

	return fi.Size(), nil
}
