package checkout

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("github.com/fiston-user/payments/internal/checkout")

var (
	metricLinksCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_payment_links_created_total",
		Help: "Payment links created, by currency.",
	}, []string{"currency"})
	metricSessionsCreated = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_checkout_sessions_created_total",
		Help: "Checkout sessions created, by currency.",
	}, []string{"currency"})
	metricPaymentsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_payments_total",
		Help: "Checkout payments finalized by method, provider, currency, and status.",
	}, []string{"method", "provider", "currency", "status"})
	metricPaymentDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_payment_duration_seconds",
		Help:    "Duration of synchronous payment execution attempts.",
		Buckets: prometheus.DefBuckets,
	}, []string{"method", "status"})
)

// Config configures the Milestone 3/4 checkout Service.
type Config struct {
	WalletStore         *wallet.Store
	WalletService       *wallet.Service
	Keys                *idempotency.Store
	Providers           *provider.Registry
	Router              *routing.Service
	Assets              *wallet.AssetService
	Authenticator       WalletAuthenticator
	PublicBaseURL       string
	SessionTTL          time.Duration
	StalePaymentTimeout time.Duration
	ProviderPolicy      provider.Policy
	CSRFKey             []byte
	Logger              *slog.Logger
}

// WalletAuthenticator authenticates a Paynest user by credentials for optional
// hosted browser checkout wallet payments without storing raw credentials.
type WalletAuthenticator interface {
	LoginUser(ctx context.Context, email, password string) (userID uuid.UUID, accessToken string, err error)
}

// SubscriptionPaymentHook notifies the subscription engine inside the exact same
// ACID payment transaction when a subscription payment settles or fails (including webhooks).
type SubscriptionPaymentHook interface {
	OnSubscriptionPaymentSettled(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error
	OnSubscriptionPaymentFailed(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error
}

// EscrowPaymentHook bridges Checkout / Hosted Payment Link settlements and provider
// webhook events into the Escrow & Split Payments domain atomically without duplicating orchestration.
type EscrowPaymentHook interface {
	OnEscrowPaymentSettled(ctx context.Context, tx pgx.Tx, p walletdb.Payment, fundingTxID uuid.UUID, holdTxID *uuid.UUID) error
	OnEscrowPaymentFailed(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error
	HandleProviderWebhook(ctx context.Context, evt provider.WebhookEvent) error
}

// DisputeWebhookHook bridges normalized provider dispute/chargeback webhooks into internal/dispute.
type DisputeWebhookHook interface {
	HandleProviderWebhook(ctx context.Context, evt provider.WebhookEvent) error
}

// Service owns Payment Links, Checkout Sessions, and Payment execution/reconciliation.
type Service struct {
	store        *wallet.Store
	wallet       *wallet.Service
	keys         *idempotency.Store
	providers    *provider.Registry
	router       *routing.Service
	assets       *wallet.AssetService
	auth         WalletAuthenticator
	subHook      SubscriptionPaymentHook
	escrowHook   EscrowPaymentHook
	disputeHook  DisputeWebhookHook
	approvals    *approval.Service
	baseURL      string
	sessionTTL   time.Duration
	staleTimeout time.Duration
	policy       provider.Policy
	csrfKey      []byte
	logger       *slog.Logger
}

// SetSubscriptionHook registers an optional atomic callback handler for recurring subscription payments.
func (s *Service) SetSubscriptionHook(hook SubscriptionPaymentHook) {
	s.subHook = hook
}

// SetEscrowHook registers an optional atomic callback handler for escrow-funded checkout payments & webhooks.
func (s *Service) SetEscrowHook(hook EscrowPaymentHook) {
	s.escrowHook = hook
}

// SetDisputeHook registers an optional handler for inbound provider dispute & chargeback webhooks.
func (s *Service) SetDisputeHook(hook DisputeWebhookHook) {
	s.disputeHook = hook
}

// NewService constructs a checkout Service.
func NewService(cfg Config) *Service {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	ttl := cfg.SessionTTL
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	stale := cfg.StalePaymentTimeout
	if stale <= 0 {
		stale = 15 * time.Minute
	}
	csrf := cfg.CSRFKey
	if len(csrf) == 0 {
		csrf = make([]byte, 32)
		_, _ = rand.Read(csrf)
	}
	policy := cfg.ProviderPolicy
	if policy.Timeout <= 0 || policy.MaxAttempts < 1 {
		policy = provider.DefaultPolicy()
	}
	reg := cfg.Providers
	if reg == nil && cfg.Router != nil {
		reg = cfg.Router.Registry()
	}
	if reg == nil {
		reg = provider.NewRegistry()
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:        cfg.WalletStore,
		wallet:       cfg.WalletService,
		keys:         cfg.Keys,
		providers:    reg,
		router:       cfg.Router,
		assets:       cfg.Assets,
		auth:         cfg.Authenticator,
		baseURL:      baseURL,
		sessionTTL:   ttl,
		staleTimeout: stale,
		policy:       policy,
		csrfKey:      csrf,
		logger:       log,
	}
}

func (s *Service) q() *walletdb.Queries { return walletdb.New(s.store.Pool()) }

func (s *Service) reportsQ() *walletdb.Queries { return walletdb.New(s.store.Reports()) }

// CreatePaymentLinkInput defines parameters to create a merchant Payment Link.
type CreatePaymentLinkInput struct {
	Amount         int64             `json:"amount"`
	Currency       string            `json:"currency"`
	Title          string            `json:"title"`
	Description    string            `json:"description"`
	WalletID       *uuid.UUID        `json:"wallet_id,omitempty"`
	AllowedMethods []string          `json:"allowed_methods,omitempty"`
	Reusable       bool              `json:"reusable"`
	CustomerEmail  string            `json:"customer_email,omitempty"`
	CustomerName   string            `json:"customer_name,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
	ExpiresAt      *time.Time        `json:"expires_at,omitempty"`
}

// CreatePaymentLink validates input, ensures merchant wallet ownership in the
// matching currency, and inserts the payment link and outbox event atomically.
func (s *Service) CreatePaymentLink(
	ctx context.Context,
	merchantID uuid.UUID,
	idempotencyKey string,
	req CreatePaymentLinkInput,
) (PaymentLink, bool, error) {
	if merchantID == uuid.Nil {
		return PaymentLink{}, false, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, ok := fx.Currency(cur); !ok {
		v.Add("currency", "unsupported currency")
	} else if err := fx.ValidatePaymentAmount(cur, req.Amount); err != nil {
		v.Add("amount", err.Error())
	}

	title := strings.TrimSpace(req.Title)
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(title) > 120 {
		v.Add("title", "must be at most 120 characters")
	}
	if utf8.RuneCountInString(desc) > 500 {
		v.Add("description", "must be at most 500 characters")
	}
	if title == "" {
		title = desc
	}
	if email := strings.TrimSpace(req.CustomerEmail); email != "" {
		if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
			v.Add("customer_email", "must be a valid email address")
		}
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.CustomerName)) > 120 {
		v.Add("customer_name", "must be at most 120 characters")
	}

	now := time.Now().UTC()
	expiresAt := now.Add(24 * time.Hour)
	if req.ExpiresAt != nil {
		exp := req.ExpiresAt.UTC()
		if !exp.After(now.Add(1 * time.Minute)) {
			v.Add("expires_at", "must be at least 1 minute in the future")
		} else if exp.After(now.Add(365 * 24 * time.Hour)) {
			v.Add("expires_at", "must be at most 365 days in the future")
		}
		expiresAt = exp
	}

	methods, err := s.validateMethods(cur, req.AllowedMethods)
	if err != nil {
		v.Add("allowed_methods", err.Error())
	}
	if err := v.Err(); err != nil {
		return PaymentLink{}, false, err
	}

	merchantWallet, err := s.resolveMerchantWallet(ctx, merchantID, cur, req.WalletID)
	if err != nil {
		return PaymentLink{}, false, err
	}
	if merchantWallet.Frozen {
		return PaymentLink{}, false, wallet.ErrWalletFrozen
	}

	metaBytes, err := marshalMetadata(req.Metadata)
	if err != nil {
		return PaymentLink{}, false, err
	}

	run := func(tx pgx.Tx) (PaymentLink, error) {
		q := walletdb.New(tx)
		row, err := q.CreatePaymentLink(ctx, walletdb.CreatePaymentLinkParams{
			PublicID:         NewPublicID(),
			MerchantID:       merchantID,
			MerchantWalletID: merchantWallet.ID,
			Title:            title,
			Description:      desc,
			Amount:           req.Amount,
			Currency:         cur,
			AllowedMethods:   methods,
			Reusable:         req.Reusable,
			CustomerEmail:    strings.TrimSpace(req.CustomerEmail),
			CustomerName:     strings.TrimSpace(req.CustomerName),
			Metadata:         metaBytes,
			ExpiresAt:        expiresAt,
		})
		if err != nil {
			return PaymentLink{}, fmt.Errorf("create payment link: %w", err)
		}
		out := toPaymentLink(row, s.baseURL)
		if err := wallet.EnqueueOutbox(ctx, q, walletevents.PaymentLinkCreated, out.ID, walletevents.PaymentLinkEvent{
			PaymentLinkID: out.ID,
			PublicID:      out.PublicID,
			MerchantID:    out.MerchantID,
			Amount:        out.Amount,
			Currency:      out.Currency,
			Status:        out.Status,
		}); err != nil {
			return PaymentLink{}, err
		}
		return out, nil
	}

	if s.keys != nil && idempotencyKey != "" {
		fp, err := idempotency.Fingerprint("POST", "/v1/payment-links", req)
		if err != nil {
			return PaymentLink{}, false, err
		}
		resp, err := s.keys.Run(ctx, idempotency.Key{
			Scope:       "payment_link:" + merchantID.String(),
			Value:       idempotencyKey,
			Fingerprint: fp,
		}, func(tx pgx.Tx) (idempotency.Response, error) {
			created, err := run(tx)
			if err != nil {
				return idempotency.Response{}, err
			}
			return idempotency.JSON(201, created)
		})
		if err != nil {
			return PaymentLink{}, false, err
		}
		var out PaymentLink
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			return PaymentLink{}, false, err
		}
		if !resp.Replayed {
			metricLinksCreated.WithLabelValues(out.Currency).Inc()
		}
		return out, resp.Replayed, nil
	}

	var out PaymentLink
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, _ *walletdb.Queries) error {
		var err error
		out, err = run(tx)
		return err
	}); err != nil {
		return PaymentLink{}, false, err
	}
	metricLinksCreated.WithLabelValues(out.Currency).Inc()
	return out, false, nil
}

func (s *Service) resolveMerchantWallet(ctx context.Context, merchantID uuid.UUID, currency string, requested *uuid.UUID) (wallet.Account, error) {
	asMerchant := s.wallet.As(merchantID)
	if requested != nil && *requested != uuid.Nil {
		acc, err := asMerchant.Wallet(ctx, *requested)
		if err != nil {
			return wallet.Account{}, err
		}
		if acc.Currency != currency {
			return wallet.Account{}, wallet.ErrCurrencyMismatch
		}
		return acc, nil
	}
	return asMerchant.FindOwnerWallet(ctx, merchantID, currency)
}

func (s *Service) validateMethods(currency string, requested []string) ([]string, error) {
	configured := s.availableMethodsForCurrency(currency)
	if len(requested) == 0 {
		return configured, nil
	}
	var out []string
	seen := make(map[string]struct{}, len(requested))
	for _, raw := range requested {
		m := strings.ToLower(strings.TrimSpace(raw))
		if m == "" {
			continue
		}
		if !slices.Contains(configured, m) {
			return nil, fmt.Errorf("method %q is not supported for currency %s", m, currency)
		}
		if _, dup := seen[m]; !dup {
			seen[m] = struct{}{}
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("at least one supported payment method is required")
	}
	return out, nil
}

func (s *Service) availableMethodsForCurrency(currency string) []string {
	methods := []string{MethodPaynestWallet}
	methods = append(methods, s.providers.SupportedMethods(currency)...)
	return methods
}

func marshalMetadata(m map[string]string) ([]byte, error) {
	if len(m) == 0 {
		return []byte(`{}`), nil
	}
	if len(m) > 20 {
		var v apperr.ValidationError
		v.Add("metadata", "must contain at most 20 keys")
		return nil, v.Err()
	}
	for k, val := range m {
		if len(k) > 64 || len(val) > 256 {
			var v apperr.ValidationError
			v.Add("metadata", "keys <= 64 chars and values <= 256 chars")
			return nil, v.Err()
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// GetPaymentLink retrieves a single link owned by merchantID, expiring it lazily if overdue.
func (s *Service) GetPaymentLink(ctx context.Context, merchantID, linkID uuid.UUID) (PaymentLink, error) {
	row, err := s.q().GetPaymentLinkByID(ctx, linkID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.MerchantID != merchantID) {
		return PaymentLink{}, ErrPaymentLinkNotFound
	}
	if err != nil {
		return PaymentLink{}, fmt.Errorf("get payment link: %w", err)
	}
	if row.Status == string(LinkActive) && !row.ExpiresAt.After(time.Now().UTC()) {
		if updated, expErr := s.q().ExpirePaymentLinkIfDue(ctx, row.ID); expErr == nil {
			row = updated
		}
	}
	return toPaymentLink(row, s.baseURL), nil
}

// ListLinksFilter configures merchant payment link listings.
type ListLinksFilter struct {
	Status   string
	Currency string
	Cursor   string
	Limit    int
}

// LinkPage holds cursor-paginated payment links.
type LinkPage struct {
	PaymentLinks []PaymentLink `json:"payment_links"`
	NextCursor   string        `json:"next_cursor,omitempty"`
}

// ListPaymentLinks returns paginated payment links belonging to merchantID.
func (s *Service) ListPaymentLinks(ctx context.Context, merchantID uuid.UUID, f ListLinksFilter) (LinkPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	hasCursor, cursorTime, cursorID, err := decodeTimeUUIDCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return LinkPage{}, v.Err()
	}
	rows, err := s.reportsQ().ListPaymentLinksByMerchant(ctx, walletdb.ListPaymentLinksByMerchantParams{
		MerchantID:      merchantID,
		Status:          strings.ToLower(strings.TrimSpace(f.Status)),
		Currency:        strings.ToUpper(strings.TrimSpace(f.Currency)),
		HasCursor:       hasCursor,
		CursorCreatedAt: cursorTime,
		CursorID:        cursorID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return LinkPage{}, fmt.Errorf("list payment links: %w", err)
	}
	var next string
	if len(rows) > limit {
		last := rows[limit-1]
		next = encodeTimeUUIDCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	links := make([]PaymentLink, len(rows))
	now := time.Now().UTC()
	for i, r := range rows {
		if r.Status == string(LinkActive) && !r.ExpiresAt.After(now) {
			r.Status = string(LinkExpired)
		}
		links[i] = toPaymentLink(r, s.baseURL)
	}
	return LinkPage{PaymentLinks: links, NextCursor: next}, nil
}

// UpdatePaymentLinkInput allows editing permitted mutable metadata on active links.
type UpdatePaymentLinkInput struct {
	Title         *string           `json:"title,omitempty"`
	Description   *string           `json:"description,omitempty"`
	CustomerEmail *string           `json:"customer_email,omitempty"`
	CustomerName  *string           `json:"customer_name,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	ExpiresAt     *time.Time        `json:"expires_at,omitempty"`
}

// UpdatePaymentLink updates permitted metadata on an active payment link owned by merchantID.
func (s *Service) UpdatePaymentLink(
	ctx context.Context,
	merchantID, linkID uuid.UUID,
	req UpdatePaymentLinkInput,
) (PaymentLink, error) {
	var updated walletdb.PaymentLink
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		row, err := q.LockPaymentLink(ctx, linkID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.MerchantID != merchantID) {
			return ErrPaymentLinkNotFound
		}
		if err != nil {
			return err
		}
		if row.Status == string(LinkActive) && !row.ExpiresAt.After(time.Now().UTC()) {
			_, _ = q.ExpirePaymentLinkIfDue(ctx, row.ID)
			return ErrPaymentLinkExpired
		}
		if row.Status != string(LinkActive) {
			return ErrPaymentLinkInactive
		}

		title := row.Title
		desc := row.Description
		email := row.CustomerEmail
		name := row.CustomerName
		meta := row.Metadata
		exp := row.ExpiresAt

		var v apperr.ValidationError
		if req.Title != nil {
			title = strings.TrimSpace(*req.Title)
			if utf8.RuneCountInString(title) > 120 {
				v.Add("title", "must be at most 120 characters")
			}
		}
		if req.Description != nil {
			desc = strings.TrimSpace(*req.Description)
			if utf8.RuneCountInString(desc) > 500 {
				v.Add("description", "must be at most 500 characters")
			}
		}
		if req.CustomerEmail != nil {
			email = strings.TrimSpace(*req.CustomerEmail)
			if email != "" {
				if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email {
					v.Add("customer_email", "must be a valid email address")
				}
			}
		}
		if req.CustomerName != nil {
			name = strings.TrimSpace(*req.CustomerName)
			if utf8.RuneCountInString(name) > 120 {
				v.Add("customer_name", "must be at most 120 characters")
			}
		}
		if req.Metadata != nil {
			b, err := marshalMetadata(req.Metadata)
			if err != nil {
				return err
			}
			meta = b
		}
		if req.ExpiresAt != nil {
			if !req.ExpiresAt.After(time.Now().UTC().Add(time.Minute)) {
				v.Add("expires_at", "must be in the future")
			}
			exp = req.ExpiresAt.UTC()
		}
		if err := v.Err(); err != nil {
			return err
		}

		updated, err = q.UpdatePaymentLinkMetadata(ctx, walletdb.UpdatePaymentLinkMetadataParams{
			Title:         title,
			Description:   desc,
			CustomerEmail: email,
			CustomerName:  name,
			Metadata:      meta,
			ExpiresAt:     exp,
			ID:            row.ID,
			MerchantID:    merchantID,
		})
		return err
	})
	if err != nil {
		return PaymentLink{}, err
	}
	return toPaymentLink(updated, s.baseURL), nil
}

// DeactivatePaymentLink revokes an active payment link and cancels open checkout sessions.
func (s *Service) DeactivatePaymentLink(ctx context.Context, merchantID, linkID uuid.UUID) (PaymentLink, error) {
	var updated walletdb.PaymentLink
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		row, err := q.LockPaymentLink(ctx, linkID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.MerchantID != merchantID) {
			return ErrPaymentLinkNotFound
		}
		if err != nil {
			return err
		}
		if row.Status == string(LinkDeactivated) {
			updated = row
			return nil
		}
		if row.Status != string(LinkActive) {
			return ErrPaymentLinkInactive
		}
		updated, err = q.DeactivatePaymentLink(ctx, walletdb.DeactivatePaymentLinkParams{
			ID:         row.ID,
			MerchantID: merchantID,
		})
		if err != nil {
			return err
		}
		if _, err := q.CancelCheckoutSessionsByLink(ctx, row.ID); err != nil {
			return err
		}
		return wallet.EnqueueOutbox(ctx, q, walletevents.PaymentLinkDeactivated, updated.ID, walletevents.PaymentLinkEvent{
			PaymentLinkID: updated.ID,
			PublicID:      updated.PublicID,
			MerchantID:    updated.MerchantID,
			Amount:        updated.Amount,
			Currency:      updated.Currency,
			Status:        updated.Status,
		})
	})
	if err != nil {
		return PaymentLink{}, err
	}
	return toPaymentLink(updated, s.baseURL), nil
}

// ListPaymentsByLink returns payments attempted against merchantID's payment link.
func (s *Service) ListPaymentsByLink(ctx context.Context, merchantID, linkID uuid.UUID, limit int) ([]Payment, error) {
	if _, err := s.GetPaymentLink(ctx, merchantID, linkID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.reportsQ().ListPaymentsByLink(ctx, walletdb.ListPaymentsByLinkParams{
		PaymentLinkID: &linkID,
		MerchantID:    merchantID,
		PageSize:      int32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list link payments: %w", err)
	}
	out := make([]Payment, len(rows))
	for i, r := range rows {
		out[i] = toPayment(r)
	}
	return out, nil
}

// CreateSessionInput configures checkout session creation for an active payment link.
type CreateSessionInput struct {
	PaymentLinkPublicID string     `json:"payment_link_public_id,omitempty"`
	PaymentLinkID       *uuid.UUID `json:"payment_link_id,omitempty"`
	CustomerEmail       string     `json:"customer_email,omitempty"`
	CustomerName        string     `json:"customer_name,omitempty"`
}

// CreateCheckoutSession validates the payment link, creates a high-entropy token
// whose SHA-256 hash is persisted server-side, and returns the CheckoutSessionCreated view.
func (s *Service) CreateCheckoutSession(
	ctx context.Context,
	callerID *uuid.UUID,
	idempotencyKey string,
	req CreateSessionInput,
) (CheckoutSessionCreated, bool, error) {
	var link walletdb.PaymentLink
	var err error

	pubID := strings.TrimSpace(req.PaymentLinkPublicID)
	switch {
	case pubID != "":
		link, err = s.q().GetPaymentLinkByPublicID(ctx, pubID)
	case req.PaymentLinkID != nil && *req.PaymentLinkID != uuid.Nil:
		// Prevent enumerating internal payment_link UUIDs anonymously.
		if callerID == nil || *callerID == uuid.Nil {
			return CheckoutSessionCreated{}, false, ErrPaymentLinkNotFound
		}
		link, err = s.q().GetPaymentLinkByID(ctx, *req.PaymentLinkID)
		if err == nil && link.MerchantID != *callerID {
			return CheckoutSessionCreated{}, false, ErrPaymentLinkNotFound
		}
	default:
		var v apperr.ValidationError
		v.Add("payment_link_public_id", "must provide payment_link_public_id (or owned payment_link_id)")
		return CheckoutSessionCreated{}, false, v.Err()
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckoutSessionCreated{}, false, ErrPaymentLinkNotFound
	}
	if err != nil {
		return CheckoutSessionCreated{}, false, fmt.Errorf("lookup link: %w", err)
	}

	now := time.Now().UTC()
	if link.Status == string(LinkActive) && !link.ExpiresAt.After(now) {
		_, _ = s.q().ExpirePaymentLinkIfDue(ctx, link.ID)
		return CheckoutSessionCreated{}, false, ErrPaymentLinkExpired
	}
	if link.Status == string(LinkExpired) {
		return CheckoutSessionCreated{}, false, ErrPaymentLinkExpired
	}
	if link.Status != string(LinkActive) {
		return CheckoutSessionCreated{}, false, ErrPaymentLinkInactive
	}

	var v apperr.ValidationError
	custEmail := strings.TrimSpace(req.CustomerEmail)
	if custEmail == "" {
		custEmail = link.CustomerEmail
	} else if addr, err := mail.ParseAddress(custEmail); err != nil || addr.Address != custEmail || len(custEmail) > 254 {
		v.Add("customer_email", "must be a valid email address")
	}
	custName := strings.TrimSpace(req.CustomerName)
	if custName == "" {
		custName = link.CustomerName
	} else if utf8.RuneCountInString(custName) > 120 {
		v.Add("customer_name", "must be at most 120 characters")
	}
	if err := v.Err(); err != nil {
		return CheckoutSessionCreated{}, false, err
	}

	createInTx := func(tx pgx.Tx) (CheckoutSessionCreated, error) {
		q := walletdb.New(tx)
		lockedLink, err := q.LockPaymentLink(ctx, link.ID)
		if err != nil {
			return CheckoutSessionCreated{}, ErrPaymentLinkNotFound
		}
		curNow := time.Now().UTC()
		if lockedLink.Status == string(LinkActive) && !lockedLink.ExpiresAt.After(curNow) {
			_, _ = q.ExpirePaymentLinkIfDue(ctx, lockedLink.ID)
			return CheckoutSessionCreated{}, ErrPaymentLinkExpired
		}
		if lockedLink.Status == string(LinkExpired) {
			return CheckoutSessionCreated{}, ErrPaymentLinkExpired
		}
		if lockedLink.Status != string(LinkActive) {
			return CheckoutSessionCreated{}, ErrPaymentLinkInactive
		}

		sessionExp := curNow.Add(s.sessionTTL)
		if lockedLink.ExpiresAt.Before(sessionExp) {
			sessionExp = lockedLink.ExpiresAt
		}
		rawToken := NewSessionToken()
		hash := HashToken(rawToken)
		sessRow, err := q.CreateCheckoutSession(ctx, walletdb.CreateCheckoutSessionParams{
			PaymentLinkID:  lockedLink.ID,
			MerchantID:     lockedLink.MerchantID,
			TokenHash:      hash,
			CustomerID:     callerID,
			CustomerEmail:  custEmail,
			CustomerName:   custName,
			Amount:         lockedLink.Amount,
			Currency:       lockedLink.Currency,
			IdempotencyKey: idempotencyKey,
			ExpiresAt:      sessionExp,
		})
		if err != nil {
			return CheckoutSessionCreated{}, fmt.Errorf("create checkout session: %w", err)
		}
		out := CheckoutSessionCreated{
			Session:          toSession(sessRow),
			SessionToken:     rawToken,
			CheckoutURL:      s.baseURL + "/checkout/" + rawToken,
			Title:            lockedLink.Title,
			Description:      lockedLink.Description,
			AvailableMethods: s.filterConfiguredMethods(lockedLink.Currency, lockedLink.AllowedMethods),
			FormattedAmount:  formatMinor(lockedLink.Amount, lockedLink.Currency),
		}
		return out, nil
	}

	if s.keys != nil && idempotencyKey != "" {
		fp, err := idempotency.Fingerprint("POST", "/v1/checkout/sessions", req)
		if err != nil {
			return CheckoutSessionCreated{}, false, err
		}
		resp, err := s.keys.Run(ctx, idempotency.Key{
			Scope:       "checkout_session:" + link.ID.String(),
			Value:       idempotencyKey,
			Fingerprint: fp,
		}, func(tx pgx.Tx) (idempotency.Response, error) {
			created, err := createInTx(tx)
			if err != nil {
				return idempotency.Response{}, err
			}
			return idempotency.JSON(201, created)
		})
		if err != nil {
			return CheckoutSessionCreated{}, false, err
		}
		var out CheckoutSessionCreated
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			return CheckoutSessionCreated{}, false, err
		}
		if !resp.Replayed {
			metricSessionsCreated.WithLabelValues(out.Session.Currency).Inc()
		}
		return out, resp.Replayed, nil
	}

	var out CheckoutSessionCreated
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, _ *walletdb.Queries) error {
		var err error
		out, err = createInTx(tx)
		return err
	}); err != nil {
		return CheckoutSessionCreated{}, false, err
	}
	metricSessionsCreated.WithLabelValues(out.Session.Currency).Inc()
	return out, false, nil
}

func (s *Service) filterConfiguredMethods(currency string, linkMethods []string) []string {
	supported := s.availableMethodsForCurrency(currency)
	var out []string
	for _, m := range linkMethods {
		if slices.Contains(supported, m) {
			out = append(out, m)
		}
	}
	return out
}

// GetCheckoutSessionByID returns a session for an owning merchant or authenticated customer.
func (s *Service) GetCheckoutSessionByID(ctx context.Context, callerID, sessionID uuid.UUID) (CheckoutSession, *Payment, error) {
	sess, err := s.q().GetCheckoutSessionByID(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckoutSession{}, nil, ErrSessionNotFound
	}
	if err != nil {
		return CheckoutSession{}, nil, err
	}
	if sess.MerchantID != callerID && (sess.CustomerID == nil || *sess.CustomerID != callerID) {
		return CheckoutSession{}, nil, ErrSessionNotFound
	}
	var latest *Payment
	sid := sess.ID
	pRow, err := s.q().GetLatestPaymentBySession(ctx, &sid)
	if err == nil {
		p := toPayment(pRow)
		latest = &p
	}
	return toSession(sess), latest, nil
}

// GetHostedCheckoutViewByToken loads customer-safe hosted checkout metadata using the raw session token.
func (s *Service) GetHostedCheckoutViewByToken(ctx context.Context, rawToken string) (HostedCheckoutView, error) {
	if strings.TrimSpace(rawToken) == "" {
		return HostedCheckoutView{}, ErrSessionNotFound
	}
	hash := HashToken(rawToken)
	sess, err := s.q().GetCheckoutSessionByTokenHash(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return HostedCheckoutView{}, ErrSessionNotFound
	}
	if err != nil {
		return HostedCheckoutView{}, err
	}
	link, err := s.q().GetPaymentLinkByID(ctx, sess.PaymentLinkID)
	if err != nil {
		return HostedCheckoutView{}, ErrPaymentLinkNotFound
	}
	now := time.Now().UTC()
	if (sess.Status == string(SessionOpen) || sess.Status == string(SessionProcessing)) && !sess.ExpiresAt.After(now) {
		sess.Status = string(SessionExpired)
	}
	if link.Status == string(LinkDeactivated) && (sess.Status == string(SessionOpen) || sess.Status == string(SessionProcessing)) {
		sess.Status = string(SessionCancelled)
	}
	var latest *Payment
	sid := sess.ID
	if pRow, err := s.q().GetLatestPaymentBySession(ctx, &sid); err == nil {
		p := toPayment(pRow)
		latest = &p
	}
	return HostedCheckoutView{
		Session:          toSession(sess),
		MerchantDisplay:  "Merchant #" + strings.ToUpper(link.MerchantID.String()[:8]),
		Title:            link.Title,
		Description:      link.Description,
		FormattedAmount:  formatMinor(sess.Amount, sess.Currency),
		AvailableMethods: s.filterConfiguredMethods(link.Currency, link.AllowedMethods),
		LatestPayment:    latest,
		CSRFToken:        computeCSRF(s.csrfKey, hash),
		RawToken:         rawToken,
	}, nil
}

// PaySessionInput initiates payment for a Checkout Session using Paynest Wallet
// or a routed external PaymentProvider.
type PaySessionInput struct {
	PaymentMethod      string            `json:"payment_method"`
	WalletID           *uuid.UUID        `json:"wallet_id,omitempty"`
	Region             string            `json:"region,omitempty"`
	RiskClassification string            `json:"risk_classification,omitempty"`
	Scenario           string            `json:"scenario,omitempty"`           // deterministic Sandbox mode
	ProviderScenarios  map[string]string `json:"provider_scenarios,omitempty"` // per-provider Sandbox fault injection (dev/test only)
	CustomerEmail      string            `json:"customer_email,omitempty"`
	CustomerName       string            `json:"customer_name,omitempty"`
}

// PaySession executes payment against sessionID using Paynest Wallet or an external provider.
func (s *Service) PaySession(
	ctx context.Context,
	customerID *uuid.UUID,
	sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
) (Payment, bool, error) {
	ctx, span := tracer.Start(ctx, "checkout.pay_session", trace.WithAttributes(
		attribute.String("checkout.session_id", sessionID.String()),
		attribute.String("checkout.method", req.PaymentMethod),
	))
	defer span.End()

	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	var v apperr.ValidationError
	if method == "" {
		v.Add("payment_method", "is required")
	}
	if method == MethodPaynestWallet && (req.WalletID == nil || *req.WalletID == uuid.Nil) {
		v.Add("wallet_id", "wallet_id is required when paying with paynest_wallet")
	}
	if err := v.Err(); err != nil {
		return Payment{}, false, err
	}

	if method == MethodPaynestWallet {
		if customerID == nil || *customerID == uuid.Nil {
			return Payment{}, false, apperr.ErrUnauthenticated
		}
		return s.executeWalletPayment(ctx, *customerID, sessionID, idempotencyKey, req)
	}
	return s.executeProviderPayment(ctx, customerID, sessionID, idempotencyKey, req)
}

func (s *Service) executeWalletPayment(
	ctx context.Context,
	customerID, sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
) (Payment, bool, error) {
	if s.keys != nil {
		if idempotencyKey == "" || len(idempotencyKey) > 255 {
			return Payment{}, false, idempotency.ErrKeyRequired
		}
		fp, err := idempotency.Fingerprint("POST", "/v1/checkout/sessions/"+sessionID.String()+"/pay", req)
		if err != nil {
			return Payment{}, false, err
		}
		k := idempotency.Key{
			Scope:       fmt.Sprintf("checkout_pay:%s:%s", sessionID, customerID),
			Value:       idempotencyKey,
			Fingerprint: fp,
		}
		var out Payment
		resp, err := s.keys.Run(ctx, k, func(tx pgx.Tx) (idempotency.Response, error) {
			p, err := s.settleWalletPaymentTx(ctx, tx, customerID, sessionID, idempotencyKey, req)
			if err != nil {
				return idempotency.Response{}, err
			}
			out = p
			return idempotency.JSON(200, p)
		})
		if err != nil {
			// Record clean audit failure state outside the rolled-back ledger transaction
			// when rejection came from wallet balance/freeze/currency validation.
			s.recordWalletRejectionAudit(ctx, customerID, sessionID, idempotencyKey, req, err)
			return Payment{}, false, err
		}
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			return Payment{}, false, err
		}
		if !resp.Replayed {
			metricPaymentsTotal.WithLabelValues(MethodPaynestWallet, "wallet", out.Currency, out.Status).Inc()
		}
		return out, resp.Replayed, nil
	}

	var out Payment
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, _ *walletdb.Queries) error {
		var err error
		out, err = s.settleWalletPaymentTx(ctx, tx, customerID, sessionID, idempotencyKey, req)
		return err
	}); err != nil {
		s.recordWalletRejectionAudit(ctx, customerID, sessionID, idempotencyKey, req, err)
		return Payment{}, false, err
	}
	metricPaymentsTotal.WithLabelValues(MethodPaynestWallet, "wallet", out.Currency, out.Status).Inc()
	return out, false, nil
}

func (s *Service) settleWalletPaymentTx(
	ctx context.Context,
	tx pgx.Tx,
	customerID, sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
) (Payment, error) {
	start := time.Now()
	q := walletdb.New(tx)

	sess, link, err := s.lockCheckoutTargets(ctx, q, sessionID, MethodPaynestWallet)
	if err != nil {
		return Payment{}, err
	}
	if req.WalletID == nil || *req.WalletID == uuid.Nil {
		return Payment{}, wallet.ErrWalletNotFound
	}
	payerWallet := *req.WalletID
	payerAcc, err := s.wallet.WithTx(tx).As(customerID).Wallet(ctx, payerWallet)
	if err != nil {
		return Payment{}, err
	}
	if payerAcc.ID == link.MerchantWalletID {
		var v apperr.ValidationError
		v.Add("wallet_id", "payer wallet must differ from merchant wallet")
		return Payment{}, v.Err()
	}
	if payerAcc.Currency != sess.Currency {
		return Payment{}, wallet.ErrCurrencyMismatch
	}
	if payerAcc.Frozen {
		return Payment{}, wallet.ErrWalletFrozen
	}

	custID := customerID
	sess, err = q.MarkCheckoutSessionProcessing(ctx, walletdb.MarkCheckoutSessionProcessingParams{
		ID:             sess.ID,
		CustomerID:     custID,
		CustomerEmail:  strings.TrimSpace(req.CustomerEmail),
		CustomerName:   strings.TrimSpace(req.CustomerName),
		SelectedMethod: MethodPaynestWallet,
	})
	if err != nil {
		return Payment{}, ErrSessionInactive
	}

	pRow, err := q.CreatePayment(ctx, walletdb.CreatePaymentParams{
		PaymentLinkID:     &link.ID,
		CheckoutSessionID: &sess.ID,
		MerchantID:        link.MerchantID,
		MerchantWalletID:  link.MerchantWalletID,
		CustomerID:        &custID,
		PayerWalletID:     &payerWallet,
		Amount:            sess.Amount,
		Currency:          sess.Currency,
		PaymentMethod:     MethodPaynestWallet,
		Provider:          "wallet",
		IdempotencyKey:    idempotencyKey,
		Status:            string(StateCreated),
		TraceContext:      telemetry.Carry(ctx),
	})
	if err != nil {
		return Payment{}, fmt.Errorf("create payment: %w", err)
	}
	if err := s.appendStateEvent(ctx, q, pRow.ID, "", string(StateCreated), "customer", custID.String(), "wallet checkout created"); err != nil {
		return Payment{}, err
	}
	pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
	if err != nil {
		return Payment{}, err
	}
	if err := s.appendStateEvent(ctx, q, pRow.ID, string(StateCreated), string(StateProcessing), "customer", custID.String(), "executing atomic wallet ledger debit"); err != nil {
		return Payment{}, err
	}

	var escRow walletdb.EscrowArrangement
	var isEscrow bool
	if pRow.EscrowID != nil || (pRow.PaymentLinkID != nil && s.escrowHook != nil) {
		var escErr error
		escRow, isEscrow, escErr = resolveTargetEscrowTx(ctx, tx, q, &pRow)
		if escErr != nil {
			return Payment{}, escErr
		}
	}

	var ledgerTx wallet.Transaction
	var holdTx *wallet.Transaction
	if isEscrow {
		ledgerTx, holdTx, err = s.wallet.WithTx(tx).SettleEscrowFundingFromWallet(
			ctx,
			customerID,
			payerWallet,
			escRow.ID,
			pRow.ID,
			sess.Amount,
			sess.Currency,
			escRow.AutoHold,
		)
	} else {
		ledgerTx, err = s.wallet.WithTx(tx).SettleWalletCheckout(
			ctx,
			customerID,
			payerWallet,
			link.MerchantWalletID,
			pRow.ID,
			sess.Amount,
			sess.Currency,
		)
	}
	if err != nil {
		metricPaymentDuration.WithLabelValues(MethodPaynestWallet, string(StateFailed)).Observe(time.Since(start).Seconds())
		return Payment{}, err
	}

	txID := ledgerTx.ID
	settledRow, err := q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
		InternalTransactionID: &txID,
		ID:                    pRow.ID,
	})
	if err != nil {
		return Payment{}, fmt.Errorf("settle payment row: %w", err)
	}
	if isEscrow && s.escrowHook != nil {
		var holdTxID *uuid.UUID
		if holdTx != nil && holdTx.ID != uuid.Nil {
			hid := holdTx.ID
			holdTxID = &hid
		}
		if err := s.escrowHook.OnEscrowPaymentSettled(ctx, tx, settledRow, txID, holdTxID); err != nil {
			return Payment{}, err
		}
	}
	if _, err := q.CompleteCheckoutSession(ctx, sess.ID); err != nil {
		return Payment{}, err
	}
	if !link.Reusable {
		if _, err := q.MarkPaymentLinkCompleted(ctx, link.ID); err != nil {
			return Payment{}, err
		}
	}
	if err := s.appendStateEvent(ctx, q, settledRow.ID, string(StateProcessing), string(StateSucceeded), "wallet_ledger", txID.String(), "double-entry wallet settlement committed"); err != nil {
		return Payment{}, err
	}
	if err := s.enqueuePaymentEvent(ctx, q, walletevents.PaymentSucceeded, settledRow); err != nil {
		return Payment{}, err
	}
	metricPaymentDuration.WithLabelValues(MethodPaynestWallet, string(StateSucceeded)).Observe(time.Since(start).Seconds())
	return toPayment(settledRow), nil
}

func (s *Service) recordWalletRejectionAudit(
	ctx context.Context,
	customerID, sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
	cause error,
) {
	code, reason := classifyFailure(cause)
	if code == "" {
		return
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = s.store.InTx(auditCtx, func(q *walletdb.Queries) error {
		sess, err := q.LockCheckoutSession(auditCtx, sessionID)
		if err != nil {
			return err
		}
		link, err := q.GetPaymentLinkByID(auditCtx, sess.PaymentLinkID)
		if err != nil {
			return err
		}
		custID := customerID
		var payerWallet *uuid.UUID
		if req.WalletID != nil && *req.WalletID != uuid.Nil &&
			!errors.Is(cause, wallet.ErrWalletNotFound) &&
			!errors.Is(cause, wallet.ErrCurrencyMismatch) {
			w := *req.WalletID
			payerWallet = &w
		}
		pRow, err := q.CreatePayment(auditCtx, walletdb.CreatePaymentParams{
			PaymentLinkID:     &link.ID,
			CheckoutSessionID: &sess.ID,
			MerchantID:        link.MerchantID,
			MerchantWalletID:  link.MerchantWalletID,
			CustomerID:        &custID,
			PayerWalletID:     payerWallet,
			Amount:            sess.Amount,
			Currency:          sess.Currency,
			PaymentMethod:     MethodPaynestWallet,
			Provider:          "wallet",
			IdempotencyKey:    idempotencyKey,
			Status:            string(StateCreated),
			TraceContext:      telemetry.Carry(ctx),
		})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(auditCtx, q, pRow.ID, "", string(StateCreated), "customer", custID.String(), "wallet payment attempted")
		pRow, err = q.UpdatePaymentProcessing(auditCtx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(auditCtx, q, pRow.ID, string(StateCreated), string(StateProcessing), "customer", custID.String(), "checking wallet rules and balance")
		failed, err := q.MarkPaymentFailed(auditCtx, walletdb.MarkPaymentFailedParams{
			ID:            pRow.ID,
			FailureCode:   code,
			FailureReason: reason,
		})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(auditCtx, q, failed.ID, string(StateProcessing), string(StateFailed), "wallet_ledger", custID.String(), reason)
		metricPaymentsTotal.WithLabelValues(MethodPaynestWallet, "wallet", failed.Currency, string(StateFailed)).Inc()
		return s.enqueuePaymentEvent(auditCtx, q, walletevents.PaymentFailed, failed)
	})
}

func (s *Service) executeProviderPayment(
	ctx context.Context,
	customerID *uuid.UUID,
	sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
) (Payment, bool, error) {
	if s.router != nil {
		return s.executeRoutedProviderPayment(ctx, customerID, sessionID, idempotencyKey, req)
	}
	if idempotencyKey != "" {
		existing, err := s.lookupPaymentBySessionAndKey(ctx, sessionID, idempotencyKey)
		if err == nil {
			if existing.PaymentMethod != req.PaymentMethod {
				return Payment{}, false, idempotency.ErrKeyReused
			}
			return existing, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Payment{}, false, err
		}
	}

	// Step 1: Validate lock targets & persist CREATED -> PROCESSING before leaving DB.
	var pRow walletdb.Payment
	var prov provider.PaymentProvider
	var linkRow walletdb.PaymentLink
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		sess, link, err := s.lockCheckoutTargets(ctx, q, sessionID, req.PaymentMethod)
		if err != nil {
			return err
		}
		resolved, err := s.providers.ResolveMethod(req.PaymentMethod, sess.Currency)
		if err != nil {
			return ErrMethodNotAllowed
		}
		prov = resolved
		linkRow = link

		if _, err := q.MarkCheckoutSessionProcessing(ctx, walletdb.MarkCheckoutSessionProcessingParams{
			ID:             sess.ID,
			CustomerID:     derefUUID(customerID),
			CustomerEmail:  strings.TrimSpace(req.CustomerEmail),
			CustomerName:   strings.TrimSpace(req.CustomerName),
			SelectedMethod: req.PaymentMethod,
		}); err != nil {
			return ErrSessionInactive
		}

		pRow, err = q.CreatePayment(ctx, walletdb.CreatePaymentParams{
			PaymentLinkID:     &link.ID,
			CheckoutSessionID: &sess.ID,
			MerchantID:        link.MerchantID,
			MerchantWalletID:  link.MerchantWalletID,
			CustomerID:        customerID,
			Amount:            sess.Amount,
			Currency:          sess.Currency,
			PaymentMethod:     req.PaymentMethod,
			Provider:          prov.Name(),
			IdempotencyKey:    idempotencyKey,
			Status:            string(StateCreated),
			TraceContext:      telemetry.Carry(ctx),
		})
		if err != nil {
			return err
		}
		if err := s.appendStateEvent(ctx, q, pRow.ID, "", string(StateCreated), "customer", actorStr(customerID), "external checkout payment created"); err != nil {
			return err
		}
		pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		if err := s.appendStateEvent(ctx, q, pRow.ID, string(StateCreated), string(StateProcessing), "customer", actorStr(customerID), "invoking provider "+prov.Name()); err != nil {
			return err
		}
		return s.enqueuePaymentEvent(ctx, q, walletevents.PaymentCreated, pRow)
	})
	if err != nil {
		return Payment{}, false, err
	}

	// Step 2: Execute provider call with timeout & retry policy (never inside DB lock!).
	var attempts []provider.AttemptRecord
	start := time.Now()
	res, provErr := provider.ExecuteWithPolicy(
		ctx,
		s.policy,
		func(rec provider.AttemptRecord) { attempts = append(attempts, rec) },
		func(out provider.CheckoutResult) (string, string) {
			st := "pending"
			if out.Status == provider.StatusSucceeded {
				st = "succeeded"
			} else if out.Status == provider.StatusFailed {
				st = "failed"
			}
			return out.ProviderReference, st
		},
		func(callCtx context.Context) (provider.CheckoutResult, error) {
			return prov.CreateCheckoutSession(callCtx, provider.CreateCheckoutRequest{
				PaymentID:     pRow.ID,
				SessionID:     sessionID,
				PaymentLinkID: linkRow.ID,
				Amount:        pRow.Amount,
				Currency:      pRow.Currency,
				PaymentMethod: pRow.PaymentMethod,
				Description:   linkRow.Description,
				Scenario:      req.Scenario,
				Idempotency:   idempotencyKey,
			})
		},
	)

	// Step 3: Commit provider outcome + attempts + optional ledger settlement atomically.
	var final walletdb.Payment
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		for _, a := range attempts {
			if _, err := q.InsertProviderAttempt(ctx, walletdb.InsertProviderAttemptParams{
				PaymentID:         pRow.ID,
				Provider:          prov.Name(),
				Operation:         "create_checkout_session",
				AttemptNumber:     int32(a.AttemptNumber),
				RequestReference:  pRow.ID.String(),
				ResponseReference: a.ResponseReference,
				Status:            a.Status,
				ErrorCode:         a.ErrorCode,
				ErrorMessage:      a.ErrorMessage,
				LatencyMs:         int32(a.LatencyMs),
			}); err != nil {
				return err
			}
		}

		locked, err := q.LockPaymentByID(ctx, pRow.ID)
		if err != nil {
			return err
		}
		if PaymentState(locked.Status).Final() {
			final = locked
			return nil
		}

		if provErr != nil {
			code, msg := classifyProviderFailure(provErr)
			final, err = s.failPaymentTx(ctx, tx, q, locked, "", code, msg, "provider:"+prov.Name(), "provider invocation failed")
			return err
		}

		switch res.Status {
		case provider.StatusSucceeded:
			final, err = s.settleProviderPaymentTx(ctx, tx, q, locked, res.ProviderReference, "provider:"+prov.Name(), "provider synchronous confirmation")
			return err
		case provider.StatusFailed:
			final, err = s.failPaymentTx(ctx, tx, q, locked, res.ProviderReference, res.FailureCode, res.FailureReason, "provider:"+prov.Name(), "provider declined payment")
			return err
		default:
			final, err = q.UpdatePaymentPending(ctx, walletdb.UpdatePaymentPendingParams{
				ID:                locked.ID,
				ProviderReference: res.ProviderReference,
				ProviderActionUrl: res.ActionURL,
			})
			if err != nil {
				return err
			}
			return s.appendStateEvent(ctx, q, final.ID, locked.Status, string(StatePending), "provider:"+prov.Name(), res.ProviderReference, "awaiting customer authorization or webhook")
		}
	})
	if err != nil {
		return Payment{}, false, err
	}
	metricPaymentDuration.WithLabelValues(final.PaymentMethod, final.Status).Observe(time.Since(start).Seconds())
	metricPaymentsTotal.WithLabelValues(final.PaymentMethod, final.Provider, final.Currency, final.Status).Inc()
	return toPayment(final), false, nil
}

// VerifyPayment verifies a PENDING or PROCESSING external provider payment server-side
// using provider.VerifyPayment — never trusting unverified browser return URLs.
func (s *Service) VerifyPayment(ctx context.Context, paymentID uuid.UUID, scenarioOverride, actorType, actorID string) (Payment, error) {
	row, err := s.q().GetPaymentByID(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrPaymentNotFound
	}
	if err != nil {
		return Payment{}, err
	}
	if PaymentState(row.Status).Final() || row.PaymentMethod == MethodPaynestWallet {
		return toPayment(row), nil
	}
	prov, ok := s.providers.Get(row.Provider)
	if !ok {
		return Payment{}, provider.ErrProviderNotFound
	}

	var attempts []provider.AttemptRecord
	res, verifyErr := provider.ExecuteWithPolicy(
		ctx,
		s.policy,
		func(rec provider.AttemptRecord) { attempts = append(attempts, rec) },
		func(st provider.PaymentStatusResult) (string, string) {
			if st.Status == provider.StatusSucceeded {
				return st.ProviderReference, "succeeded"
			}
			if st.Status == provider.StatusFailed {
				return st.ProviderReference, "failed"
			}
			return st.ProviderReference, "pending"
		},
		func(callCtx context.Context) (provider.PaymentStatusResult, error) {
			return prov.VerifyPayment(callCtx, provider.VerifyRequest{
				PaymentID:         row.ID,
				ProviderReference: row.ProviderReference,
				ScenarioOverride:  scenarioOverride,
			})
		},
	)

	var out walletdb.Payment
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		for _, a := range attempts {
			var completed pgtype.Timestamptz
			if !a.CompletedAt.IsZero() {
				completed = pgtype.Timestamptz{Time: a.CompletedAt, Valid: true}
			}
			started := a.StartedAt
			if started.IsZero() {
				started = time.Now().UTC()
			}
			if _, err := q.InsertRoutingProviderAttempt(ctx, walletdb.InsertRoutingProviderAttemptParams{
				PaymentID:           row.ID,
				RoutingDecisionID:   row.RoutingDecisionID,
				Provider:            prov.Name(),
				Operation:           "verify_payment",
				AttemptNumber:       row.AttemptCount + int32(a.AttemptNumber),
				RequestReference:    row.ProviderReference,
				ResponseReference:   a.ResponseReference,
				Status:              a.Status,
				ErrorCode:           a.ErrorCode,
				ErrorMessage:        provider.RedactSensitive(a.ErrorMessage),
				ErrorClassification: string(a.FailureClass),
				IdempotencyKey:      fmt.Sprintf("%s:%s:verify:%d", row.ID, prov.Name(), row.AttemptCount+int32(a.AttemptNumber)),
				RequestFingerprint:  row.ID.String() + ":verify",
				ResponseMetadata:    []byte(`{}`),
				LatencyMs:           int32(a.LatencyMs),
				StartedAt:           started,
				CompletedAt:         completed,
			}); err != nil {
				return err
			}
			if s.router != nil {
				s.router.RecordOutcome(ctx, prov.Name(), row.PaymentMethod, row.Currency, a, verifyErr)
			}
		}
		if len(attempts) > 0 {
			if _, uErr := tx.Exec(ctx, `UPDATE payments SET attempt_count = attempt_count + $2, updated_at = now() WHERE id = $1`, row.ID, int32(len(attempts))); uErr != nil {
				return uErr
			}
		}
		if verifyErr != nil {
			out = row
			return verifyErr
		}
		locked, err := q.LockPaymentByID(ctx, row.ID)
		if err != nil {
			return err
		}
		if PaymentState(locked.Status).Final() {
			out = locked
			return nil
		}
		switch res.Status {
		case provider.StatusSucceeded:
			if res.Amount > 0 && (res.Amount != locked.Amount || (res.Currency != "" && res.Currency != locked.Currency)) {
				return ErrAmountMismatch
			}
			out, err = s.settleProviderPaymentTx(ctx, tx, q, locked, res.ProviderReference, actorType, actorID)
			return err
		case provider.StatusFailed:
			out, err = s.failPaymentTx(ctx, tx, q, locked, res.ProviderReference, res.FailureCode, res.FailureReason, actorType, actorID)
			return err
		default:
			if locked.Status == string(StateProcessing) && res.ProviderReference != "" {
				pendingRow, pErr := q.UpdatePaymentPending(ctx, walletdb.UpdatePaymentPendingParams{
					ID:                locked.ID,
					ProviderReference: res.ProviderReference,
				})
				if pErr != nil {
					return pErr
				}
				if _, cErr := tx.Exec(ctx, `UPDATE payments SET failure_code = '', failure_reason = '' WHERE id = $1`, locked.ID); cErr != nil {
					return cErr
				}
				pendingRow.FailureCode = ""
				pendingRow.FailureReason = ""
				_ = s.appendStateEvent(ctx, q, locked.ID, locked.Status, string(StatePending), actorType, actorID, "ambiguous outcome resolved to pending")
				out = pendingRow
				return nil
			}
			out = locked
			return nil
		}
	})
	if err != nil {
		return Payment{}, err
	}
	return toPayment(out), nil
}

// HandleProviderEvent applies a verified inbound provider webhook callback idempotently
// and atomically within the wallet ledger transaction, preserving terminal state immutability.
func (s *Service) HandleProviderEvent(ctx context.Context, evt provider.WebhookEvent) error {
	if evt.ObjectType == "dispute" {
		if s.disputeHook != nil {
			return s.disputeHook.HandleProviderWebhook(ctx, evt)
		}
		return nil
	}
	if evt.ObjectType == "payout" || evt.ObjectType == "refund" {
		if s.escrowHook != nil {
			return s.escrowHook.HandleProviderWebhook(ctx, evt)
		}
		return nil
	}
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPaymentByProviderRef(ctx, walletdb.LockPaymentByProviderRefParams{
			Provider:          evt.Provider,
			ProviderReference: evt.ProviderReference,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			if pid, ok := extractTrailingUUID(evt.ProviderReference); ok {
				ambRow, ambErr := lockAmbiguousProcessingPaymentTx(ctx, tx, pid, evt.Provider)
				if ambErr == nil {
					locked = ambRow
					err = nil
				}
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPaymentNotFound
		}
		if err != nil {
			return err
		}

		if PaymentState(locked.Status).Final() {
			// Terminal states must never be overwritten by delayed/duplicate/conflicting callbacks.
			if locked.Status == string(StateSucceeded) && evt.Status != provider.StatusSucceeded {
				_ = s.appendStateEvent(ctx, q, locked.ID, locked.Status, locked.Status, "provider_webhook", evt.EventID,
					fmt.Sprintf("ignored late non-succeeded callback (%s) on settled payment", evt.Status))
			}
			return nil
		}

		switch evt.Status {
		case provider.StatusSucceeded:
			if evt.Amount > 0 && evt.Amount != locked.Amount {
				return ErrAmountMismatch
			}
			if evt.Currency != "" && evt.Currency != locked.Currency {
				return ErrAmountMismatch
			}
			if s.router != nil {
				s.router.Circuits().RecordSuccess(ctx, evt.Provider)
			}
			_, err = s.settleProviderPaymentTx(ctx, tx, q, locked, evt.ProviderReference, "provider_webhook", evt.EventID)
			return err
		case provider.StatusFailed:
			_, err = s.failPaymentTx(ctx, tx, q, locked, evt.ProviderReference, evt.FailureCode, evt.FailureReason, "provider_webhook", evt.EventID)
			return err
		default:
			return nil
		}
	})
}

func (s *Service) settleProviderPaymentTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	locked walletdb.Payment,
	providerRef, actorType, actorID string,
) (walletdb.Payment, error) {
	var hasSession bool
	var link walletdb.PaymentLink
	var sess walletdb.CheckoutSession
	if locked.PaymentLinkID != nil && locked.CheckoutSessionID != nil {
		hasSession = true
		var err error
		link, err = q.LockPaymentLink(ctx, *locked.PaymentLinkID)
		if err != nil {
			return walletdb.Payment{}, err
		}
		sess, err = q.LockCheckoutSession(ctx, *locked.CheckoutSessionID)
		if err != nil {
			return walletdb.Payment{}, err
		}
		if link.Status != string(LinkActive) && !link.Reusable {
			return s.failPaymentTx(ctx, tx, q, locked, providerRef, "link_inactive", "payment link already completed or inactive before settlement", actorType, actorID)
		}
	}

	var escRow walletdb.EscrowArrangement
	var isEscrow bool
	if locked.EscrowID != nil || (locked.PaymentLinkID != nil && s.escrowHook != nil) {
		var escErr error
		escRow, isEscrow, escErr = resolveTargetEscrowTx(ctx, tx, q, &locked)
		if escErr != nil {
			return walletdb.Payment{}, escErr
		}
	}

	var ledgerTx wallet.Transaction
	var holdTx *wallet.Transaction
	var err error
	if isEscrow {
		ledgerTx, holdTx, err = s.wallet.WithTx(tx).SettleEscrowFundingFromProvider(
			ctx, escRow.ID, locked.ID, locked.Provider, locked.Amount, locked.Currency, escRow.AutoHold,
		)
	} else {
		ledgerTx, err = s.wallet.WithTx(tx).SettleProviderCheckout(ctx, locked.MerchantWalletID, locked.ID, locked.Provider, locked.Amount, locked.Currency)
	}
	if err != nil {
		return walletdb.Payment{}, err
	}

	txID := ledgerTx.ID
	settled, err := q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
		ProviderReference:     providerRef,
		InternalTransactionID: &txID,
		ID:                    locked.ID,
	})
	if err != nil {
		return walletdb.Payment{}, err
	}
	if hasSession {
		if _, err := q.CompleteCheckoutSession(ctx, sess.ID); err != nil {
			return walletdb.Payment{}, err
		}
		if !link.Reusable {
			if _, err := q.MarkPaymentLinkCompleted(ctx, link.ID); err != nil {
				return walletdb.Payment{}, err
			}
		}
	}
	if isEscrow && s.escrowHook != nil {
		var holdTxID *uuid.UUID
		if holdTx != nil && holdTx.ID != uuid.Nil {
			hid := holdTx.ID
			holdTxID = &hid
		}
		if err := s.escrowHook.OnEscrowPaymentSettled(ctx, tx, settled, txID, holdTxID); err != nil {
			return walletdb.Payment{}, err
		}
	}
	if settled.BillingCycleID != nil && s.subHook != nil {
		if err := s.subHook.OnSubscriptionPaymentSettled(ctx, tx, settled); err != nil {
			return walletdb.Payment{}, err
		}
	}
	settleDesc := "settled into merchant wallet ledger"
	if isEscrow {
		settleDesc = "settled into escrow ledger clearing/hold"
	}
	if err := s.appendStateEvent(ctx, q, settled.ID, locked.Status, string(StateSucceeded), actorType, actorID, settleDesc); err != nil {
		return walletdb.Payment{}, err
	}
	if err := s.enqueuePaymentEvent(ctx, q, walletevents.PaymentSucceeded, settled); err != nil {
		return walletdb.Payment{}, err
	}
	return settled, nil
}

func (s *Service) failPaymentTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	locked walletdb.Payment,
	providerRef, code, reason, actorType, actorID string,
) (walletdb.Payment, error) {
	if code == "" {
		code = "payment_failed"
	}
	if reason == "" {
		reason = "payment failed"
	}
	failed, err := q.MarkPaymentFailed(ctx, walletdb.MarkPaymentFailedParams{
		ID:                locked.ID,
		ProviderReference: providerRef,
		FailureCode:       code,
		FailureReason:     reason,
	})
	if err != nil {
		return walletdb.Payment{}, err
	}
	if locked.CheckoutSessionID != nil {
		_, _ = q.ReopenCheckoutSession(ctx, *locked.CheckoutSessionID)
	}
	if failed.BillingCycleID != nil && s.subHook != nil {
		if err := s.subHook.OnSubscriptionPaymentFailed(ctx, tx, failed); err != nil {
			return walletdb.Payment{}, err
		}
	}
	if s.escrowHook != nil {
		if _, isEsc, escErr := resolveTargetEscrowTx(ctx, tx, q, &failed); escErr == nil && isEsc {
			if err := s.escrowHook.OnEscrowPaymentFailed(ctx, tx, failed); err != nil {
				return walletdb.Payment{}, err
			}
		}
	}
	if err := s.appendStateEvent(ctx, q, failed.ID, locked.Status, string(StateFailed), actorType, actorID, reason); err != nil {
		return walletdb.Payment{}, err
	}
	if err := s.enqueuePaymentEvent(ctx, q, walletevents.PaymentFailed, failed); err != nil {
		return walletdb.Payment{}, err
	}
	return failed, nil
}

func (s *Service) lockCheckoutTargets(
	ctx context.Context,
	q *walletdb.Queries,
	sessionID uuid.UUID,
	method string,
) (walletdb.CheckoutSession, walletdb.PaymentLink, error) {
	sess, err := q.GetCheckoutSessionByID(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrSessionNotFound
	}
	if err != nil {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, err
	}

	// Lock payment link BEFORE session consistently across all codepaths to avoid deadlocks.
	link, err := q.LockPaymentLink(ctx, sess.PaymentLinkID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrPaymentLinkNotFound
	}
	if err != nil {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, err
	}
	sess, err = q.LockCheckoutSession(ctx, sessionID)
	if err != nil {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrSessionNotFound
	}

	now := time.Now().UTC()
	if link.Status == string(LinkActive) && !link.ExpiresAt.After(now) {
		_, _ = q.ExpirePaymentLinkIfDue(ctx, link.ID)
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrPaymentLinkExpired
	}
	if link.Status == string(LinkExpired) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrPaymentLinkExpired
	}
	if link.Status != string(LinkActive) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrPaymentLinkInactive
	}
	if sess.Status == string(SessionCompleted) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrCheckoutConflict
	}
	if sess.Status != string(SessionOpen) {
		if sess.Status == string(SessionProcessing) {
			return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrCheckoutConflict
		}
		if sess.Status == string(SessionExpired) {
			return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrSessionExpired
		}
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrSessionInactive
	}
	if !sess.ExpiresAt.After(now) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrSessionExpired
	}
	if !slices.Contains(link.AllowedMethods, method) {
		return walletdb.CheckoutSession{}, walletdb.PaymentLink{}, ErrMethodNotAllowed
	}
	return sess, link, nil
}

// GetPaymentDetail returns a payment alongside its immutable audit events and provider attempts.
func (s *Service) GetPaymentDetail(ctx context.Context, callerID, paymentID uuid.UUID) (PaymentDetail, error) {
	p, err := s.q().GetPaymentByID(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PaymentDetail{}, ErrPaymentNotFound
	}
	if err != nil {
		return PaymentDetail{}, err
	}
	if p.MerchantID != callerID && (p.CustomerID == nil || *p.CustomerID != callerID) {
		return PaymentDetail{}, ErrPaymentNotFound
	}
	evRows, err := s.q().ListPaymentStateEvents(ctx, p.ID)
	if err != nil {
		return PaymentDetail{}, err
	}
	attRows, err := s.q().ListProviderAttempts(ctx, p.ID)
	if err != nil {
		return PaymentDetail{}, err
	}
	events := make([]PaymentStateEvent, len(evRows))
	for i, e := range evRows {
		events[i] = toStateEvent(e)
	}
	attempts := make([]ProviderAttempt, len(attRows))
	for i, a := range attRows {
		attempts[i] = toProviderAttempt(a)
	}
	return PaymentDetail{
		Payment:     toPayment(p),
		StateEvents: events,
		Attempts:    attempts,
	}, nil
}

// OpenOrReuseSessionByPublicID creates a customer checkout session from a public payment link URL.
func (s *Service) OpenSessionByPublicID(ctx context.Context, publicID string) (CheckoutSessionCreated, error) {
	out, _, err := s.CreateCheckoutSession(ctx, nil, "", CreateSessionInput{PaymentLinkPublicID: publicID})
	return out, err
}

// CancelSessionByToken marks an uncompleted session cancelled cleanly.
func (s *Service) CancelSessionByToken(ctx context.Context, rawToken string) error {
	hash := HashToken(rawToken)
	return s.store.InTx(ctx, func(q *walletdb.Queries) error {
		sess, err := q.LockCheckoutSessionByTokenHash(ctx, hash)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSessionNotFound
		}
		if err != nil {
			return err
		}
		if sess.Status == string(SessionCompleted) {
			return ErrCheckoutConflict
		}
		sid := sess.ID
		p, pErr := q.GetLatestPaymentBySession(ctx, &sid)
		if pErr == nil && (p.Status == string(StateCreated) || p.Status == string(StatePending)) {
			cancelled, cErr := q.MarkPaymentCancelled(ctx, walletdb.MarkPaymentCancelledParams{
				ID:            p.ID,
				FailureReason: "cancelled by customer at checkout",
			})
			if cErr == nil {
				_ = s.appendStateEvent(ctx, q, cancelled.ID, p.Status, string(StateCancelled), "customer", actorStr(sess.CustomerID), "cancelled on checkout page")
				_ = s.enqueuePaymentEvent(ctx, q, walletevents.PaymentCancelled, cancelled)
			}
		}
		_, err = q.ReopenCheckoutSession(ctx, sess.ID)
		return err
	})
}

func (s *Service) appendStateEvent(
	ctx context.Context,
	q *walletdb.Queries,
	paymentID uuid.UUID,
	fromState, toState, actorType, actorID, reason string,
) error {
	_, err := q.InsertPaymentStateEvent(ctx, walletdb.InsertPaymentStateEventParams{
		PaymentID: paymentID,
		FromState: fromState,
		ToState:   toState,
		ActorType: actorType,
		ActorID:   actorID,
		Reason:    reason,
		Metadata:  []byte(`{}`),
	})
	return err
}

func (s *Service) enqueuePaymentEvent(ctx context.Context, q *walletdb.Queries, typ string, p walletdb.Payment) error {
	return wallet.EnqueueOutbox(ctx, q, typ, p.ID, walletevents.PaymentEvent{
		PaymentID:             p.ID,
		PaymentLinkID:         derefUUID(p.PaymentLinkID),
		CheckoutSessionID:     derefUUID(p.CheckoutSessionID),
		MerchantID:            p.MerchantID,
		CustomerID:            p.CustomerID,
		InternalTransactionID: p.InternalTransactionID,
		Amount:                p.Amount,
		Currency:              p.Currency,
		PaymentMethod:         p.PaymentMethod,
		Provider:              p.Provider,
		ProviderReference:     p.ProviderReference,
		Status:                p.Status,
		FailureCode:           p.FailureCode,
		FailureReason:         p.FailureReason,
	})
}

func resolveTargetEscrowTx(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, p *walletdb.Payment) (walletdb.EscrowArrangement, bool, error) {
	if p.EscrowID != nil {
		e, err := q.LockEscrowByID(ctx, *p.EscrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return walletdb.EscrowArrangement{}, false, nil
		}
		if err != nil {
			return walletdb.EscrowArrangement{}, false, err
		}
		return e, true, nil
	}
	if p.PaymentLinkID != nil {
		e, err := q.GetEscrowByPaymentLinkID(ctx, p.PaymentLinkID)
		if errors.Is(err, pgx.ErrNoRows) {
			return walletdb.EscrowArrangement{}, false, nil
		}
		if err != nil {
			return walletdb.EscrowArrangement{}, false, err
		}
		locked, err := q.LockEscrowByID(ctx, e.ID)
		if err != nil {
			return walletdb.EscrowArrangement{}, false, err
		}
		if locked.FundedAmount == 0 && (locked.Status == "CREATED" || locked.Status == "AWAITING_PAYMENT") {
			if _, err := tx.Exec(ctx, `UPDATE payments SET escrow_id = $2 WHERE id = $1 AND escrow_id IS NULL`, p.ID, locked.ID); err != nil {
				return walletdb.EscrowArrangement{}, false, err
			}
			eid := locked.ID
			p.EscrowID = &eid
			return locked, true, nil
		}
	}
	return walletdb.EscrowArrangement{}, false, nil
}

func (s *Service) lookupPaymentBySessionAndKey(ctx context.Context, sessionID uuid.UUID, key string) (Payment, error) {
	var row walletdb.Payment
	err := s.store.Pool().QueryRow(ctx, `
		SELECT id, payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id,
		       customer_id, payer_wallet_id, amount, currency, payment_method, provider,
		       provider_reference, provider_action_url, internal_transaction_id, receipt_asset_id,
		       status, failure_code, failure_reason, idempotency_key, trace_context,
		       created_at, updated_at, settled_at, region, routing_decision_id, attempt_count, escrow_id
		FROM payments
		WHERE checkout_session_id = $1 AND idempotency_key = $2
		ORDER BY created_at DESC LIMIT 1`,
		sessionID, key,
	).Scan(
		&row.ID, &row.PaymentLinkID, &row.CheckoutSessionID, &row.MerchantID, &row.MerchantWalletID,
		&row.CustomerID, &row.PayerWalletID, &row.Amount, &row.Currency, &row.PaymentMethod, &row.Provider,
		&row.ProviderReference, &row.ProviderActionUrl, &row.InternalTransactionID, &row.ReceiptAssetID,
		&row.Status, &row.FailureCode, &row.FailureReason, &row.IdempotencyKey, &row.TraceContext,
		&row.CreatedAt, &row.UpdatedAt, &row.SettledAt, &row.Region, &row.RoutingDecisionID, &row.AttemptCount, &row.EscrowID,
	)
	if err != nil {
		return Payment{}, err
	}
	return toPayment(row), nil
}

// GetPaymentByProviderRef looks up a payment using provider + provider_reference (used by sandbox simulator).
func (s *Service) GetPaymentByProviderRef(ctx context.Context, providerName, ref string) (Payment, error) {
	var row walletdb.Payment
	err := s.store.Pool().QueryRow(ctx, `
		SELECT id, payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id,
		       customer_id, payer_wallet_id, amount, currency, payment_method, provider,
		       provider_reference, provider_action_url, internal_transaction_id, receipt_asset_id,
		       status, failure_code, failure_reason, idempotency_key, trace_context,
		       created_at, updated_at, settled_at, region, routing_decision_id, attempt_count, escrow_id
		FROM payments
		WHERE provider = $1 AND provider_reference = $2`,
		providerName, ref,
	).Scan(
		&row.ID, &row.PaymentLinkID, &row.CheckoutSessionID, &row.MerchantID, &row.MerchantWalletID,
		&row.CustomerID, &row.PayerWalletID, &row.Amount, &row.Currency, &row.PaymentMethod, &row.Provider,
		&row.ProviderReference, &row.ProviderActionUrl, &row.InternalTransactionID, &row.ReceiptAssetID,
		&row.Status, &row.FailureCode, &row.FailureReason, &row.IdempotencyKey, &row.TraceContext,
		&row.CreatedAt, &row.UpdatedAt, &row.SettledAt, &row.Region, &row.RoutingDecisionID, &row.AttemptCount, &row.EscrowID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrPaymentNotFound
	}
	if err != nil {
		return Payment{}, err
	}
	return toPayment(row), nil
}

// GetPaymentByAnyProviderRef looks up a payment across providers by provider_reference
// (used by the hosted sandbox confirmation UI for multi-provider sandboxes).
func (s *Service) GetPaymentByAnyProviderRef(ctx context.Context, ref string) (Payment, error) {
	var row walletdb.Payment
	err := s.store.Pool().QueryRow(ctx, `
		SELECT id, payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id,
		       customer_id, payer_wallet_id, amount, currency, payment_method, provider,
		       provider_reference, provider_action_url, internal_transaction_id, receipt_asset_id,
		       status, failure_code, failure_reason, idempotency_key, trace_context,
		       created_at, updated_at, settled_at, region, routing_decision_id, attempt_count, escrow_id
		FROM payments
		WHERE provider_reference = $1
		ORDER BY created_at DESC LIMIT 1`,
		ref,
	).Scan(
		&row.ID, &row.PaymentLinkID, &row.CheckoutSessionID, &row.MerchantID, &row.MerchantWalletID,
		&row.CustomerID, &row.PayerWalletID, &row.Amount, &row.Currency, &row.PaymentMethod, &row.Provider,
		&row.ProviderReference, &row.ProviderActionUrl, &row.InternalTransactionID, &row.ReceiptAssetID,
		&row.Status, &row.FailureCode, &row.FailureReason, &row.IdempotencyKey, &row.TraceContext,
		&row.CreatedAt, &row.UpdatedAt, &row.SettledAt, &row.Region, &row.RoutingDecisionID, &row.AttemptCount, &row.EscrowID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, ErrPaymentNotFound
	}
	if err != nil {
		return Payment{}, err
	}
	return toPayment(row), nil
}

func extractTrailingUUID(ref string) (uuid.UUID, bool) {
	idx := strings.LastIndex(ref, "_")
	if idx < 0 || idx+1 >= len(ref) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(ref[idx+1:])
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

func lockAmbiguousProcessingPaymentTx(ctx context.Context, tx pgx.Tx, paymentID uuid.UUID, prov string) (walletdb.Payment, error) {
	var row walletdb.Payment
	err := tx.QueryRow(ctx, `
		SELECT id, payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id,
		       customer_id, payer_wallet_id, amount, currency, payment_method, provider,
		       provider_reference, provider_action_url, internal_transaction_id, receipt_asset_id,
		       status, failure_code, failure_reason, idempotency_key, trace_context,
		       created_at, updated_at, settled_at, region, routing_decision_id, attempt_count, escrow_id
		FROM payments
		WHERE id = $1 AND provider = $2 AND status = 'PROCESSING' AND provider_reference = ''
		FOR UPDATE`,
		paymentID, prov,
	).Scan(
		&row.ID, &row.PaymentLinkID, &row.CheckoutSessionID, &row.MerchantID, &row.MerchantWalletID,
		&row.CustomerID, &row.PayerWalletID, &row.Amount, &row.Currency, &row.PaymentMethod, &row.Provider,
		&row.ProviderReference, &row.ProviderActionUrl, &row.InternalTransactionID, &row.ReceiptAssetID,
		&row.Status, &row.FailureCode, &row.FailureReason, &row.IdempotencyKey, &row.TraceContext,
		&row.CreatedAt, &row.UpdatedAt, &row.SettledAt, &row.Region, &row.RoutingDecisionID, &row.AttemptCount, &row.EscrowID,
	)
	return row, err
}

// RawTokenForSession re-validates whether a token matches sessionID when needed by sandbox return URL.
func (s *Service) CheckCSRF(tokenHash, candidate string) bool {
	return verifyCSRF(s.csrfKey, tokenHash, candidate)
}

func classifyFailure(err error) (string, string) {
	switch {
	case errors.Is(err, wallet.ErrInsufficientFunds):
		return "insufficient_funds", "insufficient wallet balance"
	case errors.Is(err, wallet.ErrWalletFrozen):
		return "wallet_frozen", "wallet is frozen"
	case errors.Is(err, wallet.ErrCurrencyMismatch):
		return "currency_mismatch", "wallet currency mismatch"
	case errors.Is(err, wallet.ErrWalletNotFound):
		return "wallet_not_found", "wallet not found or unauthorized"
	default:
		return "", ""
	}
}

func classifyProviderFailure(err error) (string, string) {
	var pe *provider.ProviderError
	if errors.As(err, &pe) {
		return pe.Code, pe.Message
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, provider.ErrProviderTimeout) {
		return "provider_timeout", "payment provider timed out"
	}
	return "provider_error", err.Error()
}

func actorStr(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

func derefUUID(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func encodeTimeUUIDCursor(t time.Time, id uuid.UUID) string {
	raw := fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id.String())
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeTimeUUIDCursor(cursor string) (bool, time.Time, uuid.UUID, error) {
	if strings.TrimSpace(cursor) == "" {
		return false, time.Time{}, uuid.Nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return false, time.Time{}, uuid.Nil, errors.New("bad cursor format")
	}
	var ns int64
	if _, err := fmt.Sscan(parts[0], &ns); err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	return true, time.Unix(0, ns).UTC(), id, nil
}
