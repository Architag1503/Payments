package intelligence

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	metricEventsProcessed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_events_processed_total",
		Help: "Total domain events processed by financial intelligence consumers by stream, status, and event type.",
	}, []string{"stream", "status"})

	metricFactsInserted = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_facts_inserted_total",
		Help: "Total normalized financial transaction facts inserted by source_type and status.",
	}, []string{"source_type", "status"})

	metricCategorizations = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_categorizations_total",
		Help: "Total transaction categorization decisions by source precedence tier.",
	}, []string{"source"})

	metricBudgetAlerts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_budget_alerts_total",
		Help: "Total budget threshold alert events emitted by threshold percentage.",
	}, []string{"threshold"})

	metricSavingsContributions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_savings_contributions_total",
		Help: "Total savings goal contributions recorded by mode (tracking_only vs wallet_transfer).",
	}, []string{"mode"})

	metricBackfillFacts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_backfill_facts_total",
		Help: "Total historical facts processed by backfill by outcome.",
	}, []string{"outcome"})

	metricReconExceptions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_analytics_reconciliation_exceptions_total",
		Help: "Total analytics reconciliation exceptions detected by mismatch_type and severity.",
	}, []string{"mismatch_type", "severity"})

	metricQueryDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_analytics_query_duration_seconds",
		Help:    "Latency distribution of financial intelligence analytics queries.",
		Buckets: []float64{0.002, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5},
	}, []string{"endpoint"})

	metricConsumerLagSeconds = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "paynest_analytics_consumer_lag_seconds",
		Help: "Age in seconds of the most recently processed event in each analytics JetStream consumer.",
	}, []string{"stream"})
)
