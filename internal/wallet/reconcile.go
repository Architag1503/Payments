package wallet

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// A Discrepancy is something in the ledger that shouldn't be: what a check
// expected, and what it found, in minor units of the currency.
type Discrepancy struct {
	Check    string `json:"check"`
	Ref      string `json:"ref"` // the transaction or account that's off
	Currency string `json:"currency"`
	Expected int64  `json:"expected"`
	Actual   int64  `json:"actual"`
}

// A Reconciliation is what one run of every check found.
type Reconciliation struct {
	Checks        int           `json:"checks"`
	Discrepancies []Discrepancy `json:"discrepancies"`
}

// signed is an entry's amount, as debits minus credits.
const signed = `CASE direction WHEN 'debit' THEN amount ELSE -amount END`

// checks are the ledger's invariants. Each query returns whatever breaks
// one: a reference, the currency, what we expected, and what we found.
var checks = []struct{ name, query string }{
	// Debits equal credits in each currency, over every entry: the trial balance.
	{"trial_balance", `SELECT 'all entries', currency, 0, sum(` + signed + `)::bigint
		FROM entries GROUP BY currency HAVING sum(` + signed + `) <> 0`},
	// And in each transaction.
	{"unbalanced_transaction", `SELECT transaction_id::text, currency, 0, sum(` + signed + `)::bigint
		FROM entries GROUP BY transaction_id, currency HAVING sum(` + signed + `) <> 0`},
	// No customer's wallet is below zero.
	{"overdrawn_wallet", `SELECT b.account_id::text, b.currency, 0, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		WHERE a.kind = 'wallet' AND b.balance < 0`},
	// The holds account has exactly the money of the open holds.
	{"holds_account", `SELECT b.account_id::text, b.currency, coalesce(h.held, 0)::bigint, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		LEFT JOIN (SELECT currency, sum(amount) AS held FROM holds WHERE status = 'held'
			GROUP BY currency) h ON h.currency = b.currency
		WHERE a.kind = 'system' AND a.name = 'holds' AND b.balance <> coalesce(h.held, 0)`},
	// Events leave within five minutes: in seconds, the oldest one waiting.
	{"outbox_lag", `SELECT 'outbox', '', 300, extract(epoch FROM now() - min(created_at))::bigint
		FROM outbox WHERE published_at IS NULL HAVING min(created_at) < now() - interval '5 minutes'`},
	// Every SUCCEEDED checkout payment matches its ledger settlement credit exactly
	// (merchant_wallet_id for standard checkout/subscriptions; escrow_clearing for escrow payments).
	{"payment_ledger_mismatch", `SELECT p.id::text, p.currency, p.amount,
		coalesce((SELECT sum(e.amount) FROM entries e
			JOIN accounts a ON a.id = e.account_id
			WHERE e.transaction_id = p.internal_transaction_id
			  AND e.direction = 'credit'
			  AND (
				(p.escrow_id IS NULL AND e.account_id = p.merchant_wallet_id)
				OR (p.escrow_id IS NOT NULL AND a.kind = 'system' AND a.name = 'escrow_clearing')
			  )), 0)::bigint
		FROM payments p
		WHERE p.status = 'SUCCEEDED' AND (
			p.internal_transaction_id IS NULL OR
			coalesce((SELECT sum(e.amount) FROM entries e
				JOIN accounts a ON a.id = e.account_id
				WHERE e.transaction_id = p.internal_transaction_id
				  AND e.direction = 'credit'
				  AND (
					(p.escrow_id IS NULL AND e.account_id = p.merchant_wallet_id)
					OR (p.escrow_id IS NOT NULL AND a.kind = 'system' AND a.name = 'escrow_clearing')
				  )), 0) <> p.amount
		)`},
	// Non-SUCCEEDED payments never point to a ledger settlement transaction.
	{"payment_non_succeeded_settled", `SELECT p.id::text, p.currency, 0, 1
		FROM payments p
		WHERE p.status <> 'SUCCEEDED' AND p.internal_transaction_id IS NOT NULL`},
	// Payments stuck in PROCESSING beyond 15 minutes require operator/worker recovery.
	{"stale_processing_payment", `SELECT p.id::text, p.currency, 900,
		extract(epoch FROM now() - p.updated_at)::bigint
		FROM payments p
		WHERE p.status = 'PROCESSING' AND p.updated_at < now() - interval '15 minutes'`},
	// Milestone 6: escrow_clearing matches funded-but-unheld escrow balances across all states (including DISPUTED / REFUND_PENDING).
	{"escrow_clearing_balance", `SELECT b.account_id::text, b.currency, coalesce(e.clearing, 0)::bigint, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		LEFT JOIN (
			SELECT currency,
			       sum(CASE WHEN held_amount = 0 THEN funded_amount - released_amount - refunded_amount - pending_release_amount - pending_refund_amount ELSE 0 END) AS clearing
			FROM escrow_arrangements
			GROUP BY currency
		) e ON e.currency = b.currency
		WHERE a.kind = 'system' AND a.name = 'escrow_clearing' AND b.balance <> coalesce(e.clearing, 0)`},
	// Milestone 6: escrow_holds ledger account matches remaining open escrow_holds rows.
	{"escrow_holds_balance", `SELECT b.account_id::text, b.currency, coalesce(h.held, 0)::bigint, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		LEFT JOIN (
			SELECT currency, sum(remaining_amount) AS held
			FROM escrow_holds WHERE remaining_amount > 0
			GROUP BY currency
		) h ON h.currency = b.currency
		WHERE a.kind = 'system' AND a.name = 'escrow_holds' AND b.balance <> coalesce(h.held, 0)`},
	// Milestone 6 + 7: refund_liability matches pending/unknown external escrow AND payment refunds.
	{"refund_liability_balance", `SELECT b.account_id::text, b.currency, coalesce(r.pending, 0)::bigint, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		LEFT JOIN (
			SELECT currency, sum(amount)::bigint AS pending
			FROM (
				SELECT currency, amount FROM escrow_refunds
				WHERE destination_type = 'provider_refund'
				  AND status IN ('PENDING', 'PROCESSING', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
				UNION ALL
				SELECT currency, amount FROM payment_refunds
				WHERE destination_type = 'provider'
				  AND status IN ('PENDING', 'PROCESSING', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
			) all_rf
			GROUP BY currency
		) r ON r.currency = b.currency
		WHERE a.kind = 'system' AND a.name = 'refund_liability' AND b.balance <> coalesce(r.pending, 0)`},
	// Milestone 6: beneficiary_payable matches unsettled/reversed external payout instructions.
	{"beneficiary_payable_balance", `SELECT b.account_id::text, b.currency, coalesce(p.payable, 0)::bigint, b.balance
		FROM account_balances b JOIN accounts a ON a.id = b.account_id
		LEFT JOIN (
			SELECT currency, sum(amount) AS payable
			FROM payout_instructions
			WHERE settlement_mode = 'provider_payout'
			  AND status IN ('NOT_STARTED', 'QUEUED', 'PROCESSING', 'PENDING', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION', 'REVERSED')
			GROUP BY currency
		) p ON p.currency = b.currency
		WHERE a.kind = 'system' AND a.name = 'beneficiary_payable' AND b.balance <> coalesce(p.payable, 0)`},
	// Milestone 6: escrow balance conservation check.
	{"escrow_conservation_invariant", `SELECT id::text, currency, funded_amount,
		(released_amount + refunded_amount + pending_release_amount + pending_refund_amount)::bigint
		FROM escrow_arrangements
		WHERE released_amount + refunded_amount + pending_release_amount + pending_refund_amount > funded_amount`},
	// Milestone 6: split allocation total equals release distributable amount.
	{"split_allocation_release_mismatch", `SELECT r.id::text, r.currency, r.distributable_amount,
		coalesce((SELECT sum(sa.amount) FROM split_allocations sa
			WHERE sa.escrow_release_id = r.id AND sa.settlement_mode <> 'platform_fee'), 0)::bigint
		FROM escrow_releases r
		WHERE r.status = 'SUCCEEDED' AND EXISTS (
			SELECT 1 FROM split_allocations sa WHERE sa.escrow_release_id = r.id
		) AND r.distributable_amount <> coalesce((
			SELECT sum(sa.amount) FROM split_allocations sa
			WHERE sa.escrow_release_id = r.id AND sa.settlement_mode <> 'platform_fee'
		), 0)`},
	// Milestone 6: payouts stuck in PROCESSING / UNKNOWN / REQUIRES_RECONCILIATION beyond 15m.
	{"stale_unknown_payout", `SELECT p.id::text, p.currency, 900,
		extract(epoch FROM now() - p.updated_at)::bigint
		FROM payout_instructions p
		WHERE p.status IN ('PROCESSING', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
		  AND p.updated_at < now() - interval '15 minutes'`},
	// Milestone 7: payment_refunds conservation check (total active/settled refunds cannot exceed payment amount).
	{"payment_refund_over_limit", `SELECT p.id::text, p.currency, p.amount, coalesce(sum(r.amount), 0)::bigint
		FROM payments p
		JOIN payment_refunds r ON r.payment_id = p.id
		WHERE r.status IN ('PENDING', 'PROCESSING', 'SUCCEEDED', 'UNKNOWN', 'REQUIRES_RECONCILIATION')
		GROUP BY p.id, p.currency, p.amount
		HAVING sum(r.amount) > p.amount`},
	// Milestone 7: approved execution instructions stuck beyond 15 minutes require operator attention.
	{"stale_approval_execution", `SELECT er.id::text, coalesce(ar.currency, ''), 900,
		extract(epoch FROM now() - er.updated_at)::bigint
		FROM approval_execution_records er
		JOIN approval_requests ar ON ar.id = er.approval_request_id
		WHERE er.status IN ('QUEUED', 'EXECUTING', 'REQUIRES_REVIEW')
		  AND er.updated_at < now() - interval '15 minutes'`},
}

// snapshot is a read-only transaction that sees the database as it was when
// it began: every query in it sees the same moment.
var snapshot = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

// Reconcile runs every check in one snapshot: a transfer that commits halfway
// through can't look like a discrepancy. A Store from WithTx runs them in its
// caller's transaction instead.
func (s *Store) Reconcile(ctx context.Context) (Reconciliation, error) {
	tx := s.tx
	if tx == nil {
		var err error
		if tx, err = s.reports.BeginTx(ctx, snapshot); err != nil {
			return Reconciliation{}, fmt.Errorf("reconcile: %w", err)
		}
		defer tx.Rollback(ctx)
	}
	r := Reconciliation{Checks: len(checks), Discrepancies: []Discrepancy{}}
	checks = append(checks, []struct {
		name, query string
	}{
		{"dispute_withheld_negative", `SELECT b.account_id::text, b.currency, 0, b.balance
			FROM account_balances b JOIN accounts a ON a.id = b.account_id
			WHERE a.kind = 'system' AND a.name = 'dispute_withheld' AND b.balance < 0`},
		{"dispute_withheld_balance", `SELECT b.account_id::text, b.currency, coalesce(adj.expected, 0)::bigint, b.balance
			FROM account_balances b JOIN accounts a ON a.id = b.account_id
			LEFT JOIN (
				SELECT a1.currency,
				       sum(
				           CASE
				               WHEN a1.adjustment_type = 'WITHHOLD' AND a1.status IN ('POSTED', 'REVERSED') THEN a1.amount
				               WHEN a1.adjustment_type IN ('WON_RETURN', 'LOSS_DEBIT') AND a1.status IN ('POSTED', 'REVERSED') AND a1.uses_withheld THEN -a1.amount
				               WHEN a1.adjustment_type = 'COMPENSATING_REVERSAL' AND a1.status = 'POSTED' AND a1.uses_withheld THEN
				                   CASE WHEN orig.adjustment_type = 'WITHHOLD' THEN -a1.amount ELSE a1.amount END
				               ELSE 0
				           END
				       ) AS expected
				FROM dispute_financial_adjustments a1
				LEFT JOIN dispute_financial_adjustments orig ON orig.id = a1.reverses_adjustment_id
				GROUP BY a1.currency
			) adj ON adj.currency = b.currency
			WHERE a.kind = 'system' AND a.name = 'dispute_withheld' AND b.balance <> coalesce(adj.expected, 0)`},
		{"dispute_duplicate_loss_debit", `SELECT d.id::text, d.currency, d.amount, l.total_loss
			FROM disputes d
			JOIN (
				SELECT dispute_id, sum(amount)::bigint AS total_loss
				FROM dispute_financial_adjustments
				WHERE adjustment_type = 'LOSS_DEBIT' AND status = 'POSTED'
				GROUP BY dispute_id
			) l ON l.dispute_id = d.id
			WHERE l.total_loss > d.amount`},
		{"stale_dispute_submission", `SELECT ds.id::text, d.currency, 900,
			extract(epoch FROM now() - ds.updated_at)::bigint
			FROM dispute_submissions ds
			JOIN disputes d ON d.id = ds.dispute_id
			WHERE ds.status = 'SUBMITTING' AND ds.updated_at < now() - interval '15 minutes'`},
	}...)
	for _, c := range checks {
		rows, _ := tx.Query(ctx, c.query)
		found, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Discrepancy, error) {
			d := Discrepancy{Check: c.name}
			return d, row.Scan(&d.Ref, &d.Currency, &d.Expected, &d.Actual)
		})
		if err != nil {
			return Reconciliation{}, fmt.Errorf("reconcile: %s: %w", c.name, err)
		}
		r.Discrepancies = append(r.Discrepancies, found...)
	}
	return r, nil
}

// ReconcileJob is the reconciliation as a job: every discrepancy it finds is
// also logged, as an error, for whoever reads the logs first.
func ReconcileJob(s *Store, logger *slog.Logger) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		r, err := s.Reconcile(ctx)
		for _, d := range r.Discrepancies {
			logger.ErrorContext(ctx, "ledger discrepancy", "check", d.Check, "ref", d.Ref,
				"currency", d.Currency, "expected", d.Expected, "actual", d.Actual)
		}
		return r, err
	}
}

// RegisterMetrics reports what the last reconciliation found, read from the
// database at every scrape: every replica says the same, whichever one ran it.
func RegisterMetrics(pool *pgxpool.Pool) {
	promauto.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "reconciliation_discrepancies",
		Help: "What the last reconciliation found. Anything but 0 needs a person.",
	}, func() float64 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var n float64
		err := pool.QueryRow(ctx, `SELECT jsonb_array_length(summary->'discrepancies')::float8
			FROM job_runs WHERE job = 'reconcile' AND status = 'succeeded'
			ORDER BY slot DESC LIMIT 1`).Scan(&n)
		if err != nil {
			return math.NaN() // unknown, which isn't zero
		}
		return n
	})
}
