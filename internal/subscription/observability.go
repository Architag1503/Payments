package subscription

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// All subscription/billing metrics strictly use bounded low-cardinality labels
// (never merchant_id, customer_id, subscription_id, or invoice_id).
var (
	metricSubscriptionsCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_subscriptions_created_total",
		Help: "Total customer subscriptions created by billing interval and currency.",
	}, []string{"interval", "currency", "has_trial"})

	metricSubscriptionTransitions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_subscription_transitions_total",
		Help: "Total subscription state transitions.",
	}, []string{"from", "to"})

	metricBillingCyclesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_billing_cycles_total",
		Help: "Total canonical billing cycles created or finalized by billing type and outcome.",
	}, []string{"billing_type", "outcome"})

	metricBillingDuplicatePrevented = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_billing_duplicate_prevented_total",
		Help: "Total duplicate billing cycle, job claim, or charge attempts blocked safely.",
	}, []string{"layer"})

	metricBillingJobDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_billing_job_duration_seconds",
		Help:    "Processing duration of durable subscription billing jobs.",
		Buckets: prometheus.DefBuckets,
	}, []string{"outcome"})

	metricInvoicesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_invoices_total",
		Help: "Total subscription invoices created or settled by status and currency.",
	}, []string{"status", "currency"})

	metricPaymentRetries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_subscription_payment_retries_total",
		Help: "Total dunning retry and recovery transitions by failure class and result.",
	}, []string{"failure_class", "result"})

	metricLeaseRecoveries = promauto.NewCounter(prometheus.CounterOpts{
		Name: "paynest_billing_lease_recoveries_total",
		Help: "Total expired worker job leases recovered for retry.",
	})

	metricSchedulerLagSeconds = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "paynest_billing_scheduler_lag_seconds",
		Help: "Seconds between earliest due billing job and current clock time.",
	})

	metricAmbiguousOutcomes = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_subscription_ambiguous_outcomes_total",
		Help: "Total recurring charges paused in AMBIGUOUS_PENDING pending reconciliation.",
	}, []string{"provider"})
)
