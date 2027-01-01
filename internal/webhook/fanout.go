package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/platform/natsx"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/transfer/transferevents"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/fiston-user/payments/internal/webhook/webhookdb"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("github.com/fiston-user/payments/internal/webhook")

// A Payload is what a receiver gets: the event, in an envelope of our own,
// which stays the same whatever changes inside our system.
type Payload struct {
	ID        uuid.UUID       `json:"id"`
	Type      string          `json:"type"`
	CreatedAt time.Time       `json:"created_at"`
	Data      json.RawMessage `json:"data"`
}

var errUndecodable = errors.New("undecodable event")

// FanOut turns transfer events into deliveries, one for each endpoint that
// wants them. It's a durable consumer, like the notification service's.
type FanOut struct {
	q      *webhookdb.Queries
	wake   func()
	logger *slog.Logger
}

// NewFanOut returns a FanOut that wakes the worker when there's work.
func NewFanOut(q *webhookdb.Queries, wake func(), logger *slog.Logger) *FanOut {
	return &FanOut{q: q, wake: wake, logger: logger}
}

// Consume starts the durable consumer on the TRANSFER stream.
func (f *FanOut) Consume(ctx context.Context, js jetstream.JetStream) (jetstream.ConsumeContext, error) {
	if err := natsx.WaitForStream(ctx, js, transferevents.Stream); err != nil {
		return nil, err
	}
	consumer, err := js.CreateOrUpdateConsumer(ctx, transferevents.Stream, jetstream.ConsumerConfig{
		Durable:        "webhook",
		Description:    "turns transfer events into webhook deliveries",
		FilterSubjects: []string{"transfer.events.>"},
		DeliverPolicy:  jetstream.DeliverNewPolicy,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        30 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("consumer on %s: %w", transferevents.Stream, err)
	}
	return consumer.Consume(f.handle)
}

// ConsumeWallet starts the durable consumer on the WALLET stream for payment
// and payment-link events.
func (f *FanOut) ConsumeWallet(ctx context.Context, js jetstream.JetStream) (jetstream.ConsumeContext, error) {
	if err := natsx.WaitForStream(ctx, js, walletevents.Stream); err != nil {
		return nil, err
	}
	consumer, err := js.CreateOrUpdateConsumer(ctx, walletevents.Stream, jetstream.ConsumerConfig{
		Durable:        "webhook-wallet",
		Description:    "turns wallet payment, subscription, invoice, escrow, split, and payout events into webhook deliveries",
		FilterSubjects: []string{"wallet.events.payment.>", "wallet.events.payment_link.>", "wallet.events.subscription.>", "wallet.events.invoice.>", "wallet.events.billing_cycle.>", "wallet.events.escrow.>", "wallet.events.split.>", "wallet.events.payout.>", "wallet.events.approval.>", "wallet.events.dispute.>", "wallet.events.budget.>", "wallet.events.savings_goal.>"},
		DeliverPolicy:  jetstream.DeliverNewPolicy,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        30 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("consumer on %s: %w", walletevents.Stream, err)
	}
	return consumer.Consume(f.handle)
}

func (f *FanOut) handle(msg jetstream.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ctx, span := tracer.Start(telemetry.Extract(ctx, natsx.HeaderCarrier{Header: msg.Headers()}),
		"fan out "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	n, err := f.fanOut(ctx, msg.Data())
	switch {
	case errors.Is(err, errUndecodable):
		f.logger.ErrorContext(ctx, "dropping event", "subject", msg.Subject(), "err", err)
		msg.Term() // retrying can't fix it
	case err != nil:
		f.logger.WarnContext(ctx, "fan out failed, retrying", "err", err)
		msg.NakWithDelay(5 * time.Second)
	default:
		if n > 0 {
			f.wake()
		}
		msg.Ack()
	}
}

// fanOut writes the deliveries for one event. The same event, delivered again
// by NATS, finds its deliveries already there, and writes nothing.
func (f *FanOut) fanOut(ctx context.Context, data []byte) (int64, error) {
	var evt events.Event
	if err := json.Unmarshal(data, &evt); err != nil {
		return 0, fmt.Errorf("%w: %w", errUndecodable, err)
	}
	var targetUser uuid.UUID
	switch {
	case strings.HasPrefix(evt.Type, "transfer."):
		var t transferevents.Transfer
		if err := json.Unmarshal(evt.Data, &t); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = t.UserID
	case strings.HasPrefix(evt.Type, "wallet.payment_link."):
		var l walletevents.PaymentLinkEvent
		if err := json.Unmarshal(evt.Data, &l); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = l.MerchantID
	case evt.Type == walletevents.PaymentRetryScheduled || evt.Type == walletevents.PaymentRecovered || strings.HasPrefix(evt.Type, "wallet.subscription."):
		var s walletevents.SubscriptionEvent
		if err := json.Unmarshal(evt.Data, &s); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = s.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.invoice."):
		var inv walletevents.InvoiceEvent
		if err := json.Unmarshal(evt.Data, &inv); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = inv.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.billing_cycle."):
		var cyc walletevents.BillingCycleEvent
		if err := json.Unmarshal(evt.Data, &cyc); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = cyc.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.escrow."):
		var esc walletevents.EscrowEvent
		if err := json.Unmarshal(evt.Data, &esc); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = esc.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.split."):
		var sp walletevents.SplitAllocationEvent
		if err := json.Unmarshal(evt.Data, &sp); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = sp.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.payout."):
		var po walletevents.PayoutEvent
		if err := json.Unmarshal(evt.Data, &po); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = po.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.approval."):
		var ap walletevents.ApprovalEvent
		if err := json.Unmarshal(evt.Data, &ap); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = ap.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.dispute."):
		var dp walletevents.DisputeEvent
		if err := json.Unmarshal(evt.Data, &dp); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = dp.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.budget."):
		var bt walletevents.BudgetThresholdEvent
		if err := json.Unmarshal(evt.Data, &bt); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = bt.TenantID
	case strings.HasPrefix(evt.Type, "wallet.savings_goal."):
		var sg walletevents.SavingsGoalEvent
		if err := json.Unmarshal(evt.Data, &sg); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = sg.TenantID
	case evt.Type == walletevents.PaymentRefunded:
		var rf walletevents.PaymentRefundEvent
		if err := json.Unmarshal(evt.Data, &rf); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = rf.MerchantID
	case strings.HasPrefix(evt.Type, "wallet.payment."):
		var p walletevents.PaymentEvent
		if err := json.Unmarshal(evt.Data, &p); err != nil {
			return 0, fmt.Errorf("%w: %s: %w", errUndecodable, evt.Type, err)
		}
		targetUser = p.MerchantID
	default:
		return 0, nil
	}
	if targetUser == uuid.Nil {
		return 0, nil
	}
	payload, err := json.Marshal(Payload{ID: evt.ID, Type: evt.Type, CreatedAt: evt.OccurredAt, Data: evt.Data})
	if err != nil {
		return 0, err
	}
	return f.q.FanOut(ctx, webhookdb.FanOutParams{
		UserID: targetUser, EventID: evt.ID, EventType: evt.Type, Payload: payload,
	})
}
