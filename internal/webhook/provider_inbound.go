package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/webhook/webhookdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
)

// SubjectProviderEventRPC is the NATS queue-group RPC subject used by the
// webhook service to forward verified provider webhooks to the wallet/checkout service.
const SubjectProviderEventRPC = "wallet.internal.provider_events.v1"

// ErrPermanentCallback signals a non-retryable callback failure (e.g. unknown reference).
var ErrPermanentCallback = errors.New("permanent callback rejection")

// ProviderCallbackDispatcher forwards a verified inbound provider event to checkout settlement.
type ProviderCallbackDispatcher interface {
	Dispatch(ctx context.Context, evt provider.WebhookEvent) error
}

// ProviderCallbackRPCResponse is returned over NATS by wallet's checkout subscriber.
type ProviderCallbackRPCResponse struct {
	OK        bool   `json:"ok"`
	Permanent bool   `json:"permanent,omitempty"`
	Error     string `json:"error,omitempty"`
}

// NATSProviderDispatcher sends verified provider events over NATS request-reply.
type NATSProviderDispatcher struct {
	nc *nats.Conn
}

// NewNATSProviderDispatcher creates a Dispatcher over nc.
func NewNATSProviderDispatcher(nc *nats.Conn) *NATSProviderDispatcher {
	return &NATSProviderDispatcher{nc: nc}
}

// Dispatch requests synchronous settlement acknowledgment from the wallet service.
func (d *NATSProviderDispatcher) Dispatch(ctx context.Context, evt provider.WebhookEvent) error {
	if d == nil || d.nc == nil {
		return errors.New("nats connection not configured")
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPermanentCallback, err)
	}
	msg, err := d.nc.RequestWithContext(ctx, SubjectProviderEventRPC, payload)
	if err != nil {
		return fmt.Errorf("nats rpc: %w", err)
	}
	var resp ProviderCallbackRPCResponse
	if err := json.Unmarshal(msg.Data, &resp); err != nil {
		return fmt.Errorf("decode rpc response: %w", err)
	}
	if resp.OK {
		return nil
	}
	if resp.Permanent {
		return fmt.Errorf("%w: %s", ErrPermanentCallback, resp.Error)
	}
	return errors.New(resp.Error)
}

// ProviderInboundHandler receives and verifies external provider webhook payloads.
type ProviderInboundHandler struct {
	q         *webhookdb.Queries
	providers *provider.Registry
	wake      func()
	logger    *slog.Logger
}

// NewProviderInboundHandler creates an inbound provider webhook receiver.
func NewProviderInboundHandler(q *webhookdb.Queries, reg *provider.Registry, wake func(), logger *slog.Logger) *ProviderInboundHandler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &ProviderInboundHandler{q: q, providers: reg, wake: wake, logger: logger}
}

// RegisterPublic registers POST /v1/webhooks/providers/{provider} without JWT auth;
// authenticity is enforced strictly via provider webhook cryptographic signatures.
func (h *ProviderInboundHandler) RegisterPublic(mux *http.ServeMux) {
	mux.Handle("POST /v1/webhooks/providers/{provider}", httpx.HandlerFunc(h.receive))
}

// RegisterAdmin registers dead-letter/manual recovery visibility behind JWT + reviewer role.
func (h *ProviderInboundHandler) RegisterAdmin(mux *http.ServeMux) {
	mux.Handle("GET /v1/webhooks/provider-events", httpx.HandlerFunc(h.listEvents))
	mux.Handle("POST /v1/webhooks/provider-events/{id}/replay", httpx.HandlerFunc(h.replayEvent))
}

func (h *ProviderInboundHandler) receive(w http.ResponseWriter, r *http.Request) error {
	provName := r.PathValue("provider")
	prov, ok := h.providers.Get(provName)
	if !ok {
		return httpx.NewError(http.StatusNotFound, "unknown_provider", "unknown payment provider")
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		return httpx.NewError(http.StatusRequestEntityTooLarge, "body_too_large", "webhook payload too large")
	}

	evt, err := prov.VerifyWebhookSignature(r.Header, body, time.Now().UTC())
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrInvalidSignature):
			return httpx.NewError(http.StatusUnauthorized, "invalid_webhook_signature", "webhook signature verification failed")
		case errors.Is(err, provider.ErrReplayTimestamp):
			return httpx.NewError(http.StatusUnauthorized, "webhook_replay_rejected", "webhook timestamp outside tolerance window")
		default:
			return httpx.NewError(http.StatusBadRequest, "bad_webhook_payload", err.Error())
		}
	}

	normBytes, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	row, err := h.q.InsertProviderWebhookEvent(r.Context(), webhookdb.InsertProviderWebhookEventParams{
		Provider:          evt.Provider,
		ProviderEventID:   evt.EventID,
		EventType:         evt.EventType,
		ProviderReference: evt.ProviderReference,
		SignatureVerified: true,
		Payload:           normBytes,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		existing, lookupErr := h.q.GetProviderWebhookByEventKey(r.Context(), webhookdb.GetProviderWebhookByEventKeyParams{
			Provider:        evt.Provider,
			ProviderEventID: evt.EventID,
		})
		if lookupErr != nil {
			return lookupErr
		}
		httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
			"received":          true,
			"duplicate":         true,
			"event_id":          existing.ID,
			"provider_event_id": existing.ProviderEventID,
			"status":            existing.Status,
		})
		return nil
	}
	if err != nil {
		return fmt.Errorf("persist provider webhook event: %w", err)
	}

	if h.wake != nil {
		h.wake()
	}
	httpx.WriteJSON(w, r, http.StatusAccepted, map[string]any{
		"received":          true,
		"duplicate":         false,
		"event_id":          row.ID,
		"provider_event_id": row.ProviderEventID,
		"status":            row.Status,
	})
	return nil
}

func (h *ProviderInboundHandler) listEvents(w http.ResponseWriter, r *http.Request) error {
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := h.q.ListProviderWebhookEvents(r.Context(), webhookdb.ListProviderWebhookEventsParams{
		Provider: r.URL.Query().Get("provider"),
		Status:   r.URL.Query().Get("status"),
		PageSize: int32(limit),
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"events": rows})
	return nil
}

func (h *ProviderInboundHandler) replayEvent(w http.ResponseWriter, r *http.Request) error {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return httpx.NewError(http.StatusNotFound, "not_found", "provider webhook event not found")
	}
	row, err := h.q.ReplayProviderWebhookEvent(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NewError(http.StatusNotFound, "not_found", "provider webhook event not found")
	}
	if err != nil {
		return err
	}
	if h.wake != nil {
		h.wake()
	}
	httpx.WriteJSON(w, r, http.StatusAccepted, row)
	return nil
}

// ProviderWorker claims due provider_webhook_events and dispatches them cleanly with retries & DLQ.
type ProviderWorker struct {
	q          *webhookdb.Queries
	dispatcher ProviderCallbackDispatcher
	logger     *slog.Logger
	Schedule   []time.Duration
	wake       chan struct{}
}

// NewProviderWorker returns an async worker for inbound provider webhook events.
func NewProviderWorker(q *webhookdb.Queries, dispatcher ProviderCallbackDispatcher, logger *slog.Logger) *ProviderWorker {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &ProviderWorker{
		q:          q,
		dispatcher: dispatcher,
		logger:     logger,
		Schedule:   []time.Duration{2 * time.Second, 15 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute},
		wake:       make(chan struct{}, 1),
	}
}

// Wake notifies the worker immediately when a new webhook arrives or is replayed.
func (w *ProviderWorker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run processes due inbound provider webhook events until ctx is canceled.
func (w *ProviderWorker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		n, err := w.ProcessDue(ctx)
		if err != nil && ctx.Err() == nil {
			w.logger.Warn("process provider webhooks", "err", err)
		}
		if n == 20 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-tick.C:
		}
	}
}

// ProcessDue leases due provider webhook events, dispatches them, and updates retry/DLQ state.
func (w *ProviderWorker) ProcessDue(ctx context.Context) (int, error) {
	due, err := w.q.ClaimDueProviderWebhookEvents(ctx, 20)
	if err != nil {
		return 0, fmt.Errorf("claim provider webhooks: %w", err)
	}
	workCtx := context.WithoutCancel(ctx)
	var wg sync.WaitGroup
	for _, ev := range due {
		wg.Go(func() { w.processOne(workCtx, ev) })
	}
	wg.Wait()
	return len(due), nil
}

func (w *ProviderWorker) processOne(ctx context.Context, row webhookdb.ProviderWebhookEvent) {
	var evt provider.WebhookEvent
	if err := json.Unmarshal(row.Payload, &evt); err != nil {
		_ = w.q.MarkProviderWebhookDeadLetter(ctx, webhookdb.MarkProviderWebhookDeadLetterParams{
			ID:        row.ID,
			LastError: "unmarshal event: " + err.Error(),
		})
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := w.dispatcher.Dispatch(callCtx, evt)
	cancel()

	if err == nil {
		if markErr := w.q.MarkProviderWebhookProcessed(ctx, row.ID); markErr != nil {
			w.logger.Error("mark provider webhook processed", "id", row.ID, "err", markErr)
		}
		return
	}

	nextAttempt := int(row.RetryCount) + 1
	if errors.Is(err, ErrPermanentCallback) || nextAttempt >= int(row.MaxRetries) || nextAttempt > len(w.Schedule) {
		_ = w.q.MarkProviderWebhookDeadLetter(ctx, webhookdb.MarkProviderWebhookDeadLetterParams{
			ID:        row.ID,
			LastError: err.Error(),
		})
		w.logger.Error("provider webhook dead-lettered", "id", row.ID, "provider_event_id", row.ProviderEventID, "err", err)
		return
	}

	wait := w.Schedule[nextAttempt-1]
	wait += rand.N(wait/10 + 1)
	_ = w.q.ScheduleProviderWebhookRetry(ctx, webhookdb.ScheduleProviderWebhookRetryParams{
		ID:             row.ID,
		RetryInSeconds: wait.Round(time.Millisecond).Seconds(),
		LastError:      err.Error(),
	})
}
