package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/platform/logging"
	"github.com/fiston-user/payments/internal/platform/natsx"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/transfer/transferevents"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("github.com/fiston-user/payments/internal/intelligence")

// ErrMalformedEvent marks undecodable payloads as permanent so NATS sends them to dead_letter without infinite loops.
var ErrMalformedEvent = errors.New("malformed analytics event")

const (
	consumerMaxAttempts = 5
	consumerAckWait     = 30 * time.Second
)

// StartConsumers attaches durable JetStream consumers on WALLET and TRANSFER streams
// using DeliverAllPolicy (first run) and DB idempotency + checkpoints so historical
// events and new events converge with effectively-once financial aggregations.
func (s *Service) StartConsumers(ctx context.Context, js jetstream.JetStream) ([]jetstream.ConsumeContext, error) {
	var stops []jetstream.ConsumeContext

	if err := natsx.WaitForStream(ctx, js, walletevents.Stream); err != nil {
		return nil, err
	}
	wConsumer, err := js.CreateOrUpdateConsumer(ctx, walletevents.Stream, jetstream.ConsumerConfig{
		Durable:       "financial-intelligence-wallet",
		Description:   "Projects wallet, payment, refund, escrow, payout, and dispute events into analytics read models",
		FilterSubject: "wallet.events.>",
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       consumerAckWait,
		MaxDeliver:    consumerMaxAttempts,
		MaxAckPending: 128,
	})
	if err != nil {
		return nil, fmt.Errorf("create wallet analytics consumer: %w", err)
	}
	wStop, err := wConsumer.Consume(func(msg jetstream.Msg) {
		s.handleJetStreamMsg(walletevents.Stream, msg)
	})
	if err != nil {
		return nil, fmt.Errorf("start wallet analytics consumer: %w", err)
	}
	stops = append(stops, wStop)

	if err := natsx.WaitForStream(ctx, js, transferevents.Stream); err != nil {
		s.logger.WarnContext(ctx, "transfer stream not ready yet; starting transfer analytics consumer on retry loop", "err", err)
		return stops, nil
	}
	tConsumer, err := js.CreateOrUpdateConsumer(ctx, transferevents.Stream, jetstream.ConsumerConfig{
		Durable:       "financial-intelligence-transfer",
		Description:   "Projects saga transfer events into analytics read models",
		FilterSubject: "transfer.events.>",
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       consumerAckWait,
		MaxDeliver:    consumerMaxAttempts,
		MaxAckPending: 128,
	})
	if err != nil {
		wStop.Stop()
		return nil, fmt.Errorf("create transfer analytics consumer: %w", err)
	}
	tStop, err := tConsumer.Consume(func(msg jetstream.Msg) {
		s.handleJetStreamMsg(transferevents.Stream, msg)
	})
	if err != nil {
		wStop.Stop()
		return nil, fmt.Errorf("start transfer analytics consumer: %w", err)
	}
	stops = append(stops, tStop)

	s.logger.Info("financial intelligence JetStream consumers active", "streams", []string{walletevents.Stream, transferevents.Stream})
	return stops, nil
}

func (s *Service) handleJetStreamMsg(streamName string, msg jetstream.Msg) {
	meta, err := msg.Metadata()
	if err != nil {
		s.logger.Error("analytics non-jetstream message", "subject", msg.Subject(), "err", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ctx = logging.With(ctx,
		slog.String("stream", streamName),
		slog.Uint64("seq", meta.Sequence.Stream),
		slog.Uint64("delivery", meta.NumDelivered),
	)
	ctx, span := tracer.Start(telemetry.Extract(ctx, natsx.HeaderCarrier{Header: msg.Headers()}),
		"analytics.consume "+msg.Subject(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()

	err = s.ProcessEventBytes(ctx, streamName, int64(meta.Sequence.Stream), msg.Data())
	if err == nil {
		_ = msg.Ack()
		return
	}
	span.SetStatus(codes.Error, err.Error())
	if errors.Is(err, ErrMalformedEvent) || meta.NumDelivered >= consumerMaxAttempts {
		s.recordDeadLetter(ctx, streamName, int64(meta.Sequence.Stream), msg.Subject(), msg.Data(), err)
		_ = msg.Term()
		return
	}
	delay := time.Duration(meta.NumDelivered*meta.NumDelivered) * time.Second
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	s.logger.WarnContext(ctx, "analytics projection failed, retrying with backoff", "delay", delay, "err", err)
	_ = msg.NakWithDelay(delay)
}

// ProcessEventBytes processes a single canonical events.Event envelope idempotently.
// Exposed cleanly for synchronous tests, dead-letter replays, and JetStream handlers.
func (s *Service) ProcessEventBytes(ctx context.Context, streamName string, streamSeq int64, raw []byte) error {
	var evt events.Event
	if err := json.Unmarshal(raw, &evt); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformedEvent, err)
	}
	return s.ProcessEvent(ctx, streamName, streamSeq, evt)
}

// ProcessEvent commits idempotency dedup, normalized facts, rollups, category assignment,
// budget threshold check, and durable stream checkpoint inside a single transaction.
func (s *Service) ProcessEvent(ctx context.Context, streamName string, streamSeq int64, evt events.Event) error {
	if streamName != walletevents.Stream && streamName != transferevents.Stream {
		return fmt.Errorf("%w: unknown stream %q", ErrMalformedEvent, streamName)
	}

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		n, err := q.TryInsertProcessedEvent(ctx, walletdb.TryInsertProcessedEventParams{
			SourceStream: streamName,
			EventID:      evt.ID,
			EventType:    evt.Type,
			AggregateID:  evt.AggregateID,
			StreamSeq:    streamSeq,
			Status:       "processed",
			ErrorMessage: "",
		})
		if err != nil {
			return err
		}
		if n == 0 {
			// Duplicate NATS delivery or redelivered event: already processed cleanly.
			metricEventsProcessed.WithLabelValues(streamName, "duplicate_skipped").Inc()
			return nil
		}

		var specs []factSpec
		if streamName == walletevents.Stream {
			specs, err = s.buildFactSpecsFromWalletEvent(ctx, tx, evt.ID, evt.Type, evt.OccurredAt, evt.Data)
		} else {
			specs, err = s.buildFactSpecsFromTransferEvent(ctx, tx, evt.ID, evt.Type, evt.OccurredAt, evt.Data)
		}
		if err != nil {
			return err
		}

		if len(specs) == 0 {
			_ = q.MarkProcessedEventStatus(ctx, walletdb.MarkProcessedEventStatusParams{
				Status:       "ignored",
				ErrorMessage: "",
				SourceStream: streamName,
				EventID:      evt.ID,
			})
			metricEventsProcessed.WithLabelValues(streamName, "ignored").Inc()
		} else {
			if _, _, err := s.projectFactsFromSpecs(ctx, tx, q, specs, false); err != nil {
				return err
			}
			metricEventsProcessed.WithLabelValues(streamName, "processed").Inc()
		}

		occ := evt.OccurredAt.UTC()
		eid := evt.ID
		if err := q.UpsertAnalyticsCheckpoint(ctx, walletdb.UpsertAnalyticsCheckpointParams{
			ConsumerName:   "consumer:" + streamName,
			SourceStream:   streamName,
			LastSeq:        streamSeq,
			LastEventID:    &eid,
			LastOccurredAt: pgTSVal(occ),
			CursorMetadata: json.RawMessage(`{}`),
		}); err != nil {
			return err
		}
		lag := time.Since(occ).Seconds()
		if lag < 0 {
			lag = 0
		}
		metricConsumerLagSeconds.WithLabelValues(streamName).Set(lag)
		return nil
	})
	return err
}

func (s *Service) recordDeadLetter(ctx context.Context, streamName string, streamSeq int64, subject string, payload []byte, cause error) {
	var evt events.Event
	_ = json.Unmarshal(payload, &evt)
	_ = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		n, err := q.TryInsertProcessedEvent(ctx, walletdb.TryInsertProcessedEventParams{
			SourceStream: streamName,
			EventID:      evt.ID,
			EventType:    subject,
			AggregateID:  evt.AggregateID,
			StreamSeq:    streamSeq,
			Status:       "dead_letter",
			ErrorMessage: truncateStr(cause.Error(), 500),
		})
		if err == nil && n == 0 {
			_ = q.MarkProcessedEventStatus(ctx, walletdb.MarkProcessedEventStatusParams{
				Status:       "dead_letter",
				ErrorMessage: truncateStr(cause.Error(), 500),
				SourceStream: streamName,
				EventID:      evt.ID,
			})
		}
		metricEventsProcessed.WithLabelValues(streamName, "dead_letter").Inc()
		return nil
	})
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
