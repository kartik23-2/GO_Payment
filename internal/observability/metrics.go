package observability

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds Prometheus collectors for HTTP, ledger transfers, risk, outbox, and reconciliation.
type Metrics struct {
	Registry                    *prometheus.Registry
	HTTPRequestDurationSeconds  *prometheus.HistogramVec
	TransfersCreatedTotal       prometheus.Counter
	TransfersPostedTotal        prometheus.Counter
	TransfersFailedTotal        prometheus.Counter
	IdempotencyReplaysTotal     prometheus.Counter
	DBTransactionRetryTotal     prometheus.Counter
	RiskDecisionsTotal          *prometheus.CounterVec
	OutboxPendingTotal          prometheus.Gauge
	QueueFailuresTotal          prometheus.Counter
	ReconciliationDiscrepancies *prometheus.CounterVec
}

// NewMetrics initializes and registers all application metrics in a dedicated registry.
func NewMetrics() *Metrics {
	reg := prometheus.NewRegistry()

	m := &Metrics{
		Registry: reg,
		HTTPRequestDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "Duration of HTTP requests in seconds.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "path", "status"}),
		TransfersCreatedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "transfers_created_total",
			Help: "Total number of transfers created.",
		}),
		TransfersPostedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "transfers_posted_total",
			Help: "Total number of transfers posted to the ledger.",
		}),
		TransfersFailedTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "transfers_failed_total",
			Help: "Total number of transfers marked failed.",
		}),
		IdempotencyReplaysTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "idempotency_replays_total",
			Help: "Total number of replayed idempotent responses.",
		}),
		DBTransactionRetryTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "db_transaction_retry_total",
			Help: "Total number of database transaction retries.",
		}),
		RiskDecisionsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "risk_decisions_total",
			Help: "Total number of risk assessments by decision.",
		}, []string{"decision"}),
		OutboxPendingTotal: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "outbox_pending_total",
			Help: "Current number of unpublished outbox events.",
		}),
		QueueFailuresTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "queue_failures_total",
			Help: "Total number of background queue task failures.",
		}),
		ReconciliationDiscrepancies: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "reconciliation_discrepancies_total",
			Help: "Total reconciliation discrepancies detected by type.",
		}, []string{"type"}),
	}

	reg.MustRegister(
		m.HTTPRequestDurationSeconds,
		m.TransfersCreatedTotal,
		m.TransfersPostedTotal,
		m.TransfersFailedTotal,
		m.IdempotencyReplaysTotal,
		m.DBTransactionRetryTotal,
		m.RiskDecisionsTotal,
		m.OutboxPendingTotal,
		m.QueueFailuresTotal,
		m.ReconciliationDiscrepancies,
	)

	return m
}

// Handler returns an HTTP handler exposing registered Prometheus metrics.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}
