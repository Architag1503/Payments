package checkout

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

// Domain errors mapped cleanly to HTTP status codes via platform/httpx & apperr.
var (
	ErrPaymentLinkNotFound = fmt.Errorf("payment link %w", apperr.ErrNotFound)
	ErrSessionNotFound     = fmt.Errorf("checkout session %w", apperr.ErrNotFound)
	ErrPaymentNotFound     = fmt.Errorf("payment %w", apperr.ErrNotFound)
	ErrPaymentLinkExpired  = apperr.NewRule("payment_link_expired", "payment link has expired")
	ErrPaymentLinkInactive = apperr.NewRule("payment_link_inactive", "payment link is no longer active")
	ErrSessionExpired      = apperr.NewRule("checkout_session_expired", "checkout session has expired")
	ErrSessionInactive     = apperr.NewRule("checkout_session_inactive", "checkout session is no longer open")
	ErrMethodNotAllowed    = apperr.NewRule("payment_method_not_allowed", "payment method is not enabled for this checkout")
	ErrAmountMismatch      = apperr.NewRule("amount_mismatch", "provider callback amount or currency does not match payment")
	ErrInvalidTransition   = fmt.Errorf("%w: invalid payment state transition", apperr.ErrConflict)
	ErrCheckoutConflict    = fmt.Errorf("%w: payment is already in progress or settled for this session", apperr.ErrConflict)
)

// PaymentLink is the public/merchant representation of a shareable Payment Link.
type PaymentLink struct {
	ID               uuid.UUID       `json:"id"`
	PublicID         string          `json:"public_id"`
	PublicURL        string          `json:"public_url"`
	MerchantID       uuid.UUID       `json:"merchant_id"`
	MerchantWalletID uuid.UUID       `json:"merchant_wallet_id"`
	Title            string          `json:"title"`
	Description      string          `json:"description"`
	Amount           int64           `json:"amount"`
	Currency         string          `json:"currency"`
	FormattedAmount  string          `json:"formatted_amount"`
	AllowedMethods   []string        `json:"allowed_methods"`
	Reusable         bool            `json:"reusable"`
	Status           string          `json:"status"`
	CustomerEmail    string          `json:"customer_email,omitempty"`
	CustomerName     string          `json:"customer_name,omitempty"`
	Metadata         json.RawMessage `json:"metadata,omitempty"`
	ExpiresAt        time.Time       `json:"expires_at"`
	DeactivatedAt    *time.Time      `json:"deactivated_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

// CheckoutSession represents a customer checkout session associated with a Payment Link.
type CheckoutSession struct {
	ID             uuid.UUID  `json:"id"`
	PaymentLinkID  uuid.UUID  `json:"payment_link_id"`
	MerchantID     uuid.UUID  `json:"merchant_id"`
	Status         string     `json:"status"`
	CustomerID     *uuid.UUID `json:"customer_id,omitempty"`
	CustomerEmail  string     `json:"customer_email,omitempty"`
	CustomerName   string     `json:"customer_name,omitempty"`
	SelectedMethod string     `json:"selected_method,omitempty"`
	Amount         int64      `json:"amount"`
	Currency       string     `json:"currency"`
	ExpiresAt      time.Time  `json:"expires_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// CheckoutSessionCreated returns the newly created session alongside its one-time token & URL.
type CheckoutSessionCreated struct {
	Session          CheckoutSession `json:"session"`
	SessionToken     string          `json:"session_token"`
	CheckoutURL      string          `json:"checkout_url"`
	Title            string          `json:"title,omitempty"`
	Description      string          `json:"description,omitempty"`
	AvailableMethods []string        `json:"available_methods"`
	FormattedAmount  string          `json:"formatted_amount"`
}

// HostedCheckoutView is the customer-safe payload rendered on GET /checkout/{session_token}.
type HostedCheckoutView struct {
	Session          CheckoutSession `json:"session"`
	MerchantDisplay  string          `json:"merchant_display"`
	Title            string          `json:"title"`
	Description      string          `json:"description"`
	FormattedAmount  string          `json:"formatted_amount"`
	AvailableMethods []string        `json:"available_methods"`
	LatestPayment    *Payment        `json:"latest_payment,omitempty"`
	CSRFToken        string          `json:"-"`
	RawToken         string          `json:"-"`
}

// Payment is the normalized domain/API representation of a payment execution record.
type Payment struct {
	ID                     uuid.UUID  `json:"id"`
	PaymentLinkID          uuid.UUID  `json:"payment_link_id"`
	CheckoutSessionID      uuid.UUID  `json:"checkout_session_id"`
	SubscriptionID         *uuid.UUID `json:"subscription_id,omitempty"`
	BillingCycleID         *uuid.UUID `json:"billing_cycle_id,omitempty"`
	InvoiceID              *uuid.UUID `json:"invoice_id,omitempty"`
	PaymentAuthorizationID *uuid.UUID `json:"payment_authorization_id,omitempty"`
	MerchantID             uuid.UUID  `json:"merchant_id"`
	MerchantWalletID       uuid.UUID  `json:"merchant_wallet_id"`
	CustomerID             *uuid.UUID `json:"customer_id,omitempty"`
	PayerWalletID          *uuid.UUID `json:"payer_wallet_id,omitempty"`
	Amount                 int64      `json:"amount"`
	Currency               string     `json:"currency"`
	FormattedAmount        string     `json:"formatted_amount"`
	PaymentMethod          string     `json:"payment_method"`
	Provider               string     `json:"provider"`
	ProviderReference      string     `json:"provider_reference,omitempty"`
	ProviderActionURL      string     `json:"provider_action_url,omitempty"`
	Region                 string     `json:"region,omitempty"`
	RoutingDecisionID      *uuid.UUID `json:"routing_decision_id,omitempty"`
	AttemptCount           int32      `json:"attempt_count,omitempty"`
	InternalTransactionID  *uuid.UUID `json:"internal_transaction_id,omitempty"`
	ReceiptAssetID         *uuid.UUID `json:"receipt_asset_id,omitempty"`
	Status                 string     `json:"status"`
	FailureCode            string     `json:"failure_code,omitempty"`
	FailureReason          string     `json:"failure_reason,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
	SettledAt              *time.Time `json:"settled_at,omitempty"`
}

// PaymentStateEvent is one immutable transition in a payment's audit log.
type PaymentStateEvent struct {
	ID        int64           `json:"id"`
	PaymentID uuid.UUID       `json:"payment_id"`
	FromState string          `json:"from_state"`
	ToState   string          `json:"to_state"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

// ProviderAttempt records an external provider call latency and result.
type ProviderAttempt struct {
	ID                  int64      `json:"id"`
	PaymentID           uuid.UUID  `json:"payment_id"`
	RoutingDecisionID   *uuid.UUID `json:"routing_decision_id,omitempty"`
	Provider            string     `json:"provider"`
	Operation           string     `json:"operation"`
	AttemptNumber       int32      `json:"attempt_number"`
	RequestReference    string     `json:"request_reference,omitempty"`
	ResponseReference   string     `json:"response_reference,omitempty"`
	Status              string     `json:"status"`
	ErrorCode           string     `json:"error_code,omitempty"`
	ErrorMessage        string     `json:"error_message,omitempty"`
	ErrorClassification string     `json:"error_classification,omitempty"`
	IdempotencyKey      string     `json:"idempotency_key,omitempty"`
	LatencyMs           int32      `json:"latency_ms"`
	CreatedAt           time.Time  `json:"created_at"`
}

// PaymentDetail bundles a payment record with its transition audit trail and provider attempts.
type PaymentDetail struct {
	Payment     Payment             `json:"payment"`
	StateEvents []PaymentStateEvent `json:"state_events"`
	Attempts    []ProviderAttempt   `json:"provider_attempts"`
}

// NewPublicID generates an unpredictable pl_<token> public payment-link identifier.
func NewPublicID() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return "pl_" + base64.RawURLEncoding.EncodeToString(b)
}

// NewSessionToken generates an unguessable 256-bit cs_<token> checkout session token.
func NewSessionToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "cs_" + base64.RawURLEncoding.EncodeToString(b)
}

// HashToken derives the 64-character hex SHA-256 digest stored in checkout_sessions.
func HashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawToken)))
	return hex.EncodeToString(sum[:])
}

func computeCSRF(key []byte, tokenHash string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("paynest-checkout-csrf:" + tokenHash))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func verifyCSRF(key []byte, tokenHash, candidate string) bool {
	if len(key) == 0 || tokenHash == "" || candidate == "" {
		return false
	}
	want := computeCSRF(key, tokenHash)
	return hmac.Equal([]byte(want), []byte(candidate))
}

func formatMinor(amount int64, currency string) string {
	formatted, err := fx.Format(amount, currency)
	if err != nil {
		return fmt.Sprintf("%d %s", amount, currency)
	}
	return formatted + " " + currency
}

func toPaymentLink(row walletdb.PaymentLink, baseURL string) PaymentLink {
	var deactivated *time.Time
	if row.DeactivatedAt.Valid {
		t := row.DeactivatedAt.Time
		deactivated = &t
	}
	meta := json.RawMessage(row.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return PaymentLink{
		ID:               row.ID,
		PublicID:         row.PublicID,
		PublicURL:        strings.TrimRight(baseURL, "/") + "/pay/" + row.PublicID,
		MerchantID:       row.MerchantID,
		MerchantWalletID: row.MerchantWalletID,
		Title:            row.Title,
		Description:      row.Description,
		Amount:           row.Amount,
		Currency:         row.Currency,
		FormattedAmount:  formatMinor(row.Amount, row.Currency),
		AllowedMethods:   append([]string(nil), row.AllowedMethods...),
		Reusable:         row.Reusable,
		Status:           row.Status,
		CustomerEmail:    row.CustomerEmail,
		CustomerName:     row.CustomerName,
		Metadata:         meta,
		ExpiresAt:        row.ExpiresAt,
		DeactivatedAt:    deactivated,
		CreatedAt:        row.CreatedAt,
		UpdatedAt:        row.UpdatedAt,
	}
}

func toSession(row walletdb.CheckoutSession) CheckoutSession {
	var completed *time.Time
	if row.CompletedAt.Valid {
		t := row.CompletedAt.Time
		completed = &t
	}
	return CheckoutSession{
		ID:             row.ID,
		PaymentLinkID:  row.PaymentLinkID,
		MerchantID:     row.MerchantID,
		Status:         row.Status,
		CustomerID:     row.CustomerID,
		CustomerEmail:  row.CustomerEmail,
		CustomerName:   row.CustomerName,
		SelectedMethod: row.SelectedMethod,
		Amount:         row.Amount,
		Currency:       row.Currency,
		ExpiresAt:      row.ExpiresAt,
		CompletedAt:    completed,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

func toPayment(row walletdb.Payment) Payment {
	var settled *time.Time
	if row.SettledAt.Valid {
		t := row.SettledAt.Time
		settled = &t
	}
	return Payment{
		ID:                     row.ID,
		PaymentLinkID:          derefUUID(row.PaymentLinkID),
		CheckoutSessionID:      derefUUID(row.CheckoutSessionID),
		SubscriptionID:         row.SubscriptionID,
		BillingCycleID:         row.BillingCycleID,
		InvoiceID:              row.InvoiceID,
		PaymentAuthorizationID: row.PaymentAuthorizationID,
		MerchantID:             row.MerchantID,
		MerchantWalletID:       row.MerchantWalletID,
		CustomerID:             row.CustomerID,
		PayerWalletID:          row.PayerWalletID,
		Amount:                 row.Amount,
		Currency:               row.Currency,
		FormattedAmount:        formatMinor(row.Amount, row.Currency),
		PaymentMethod:          row.PaymentMethod,
		Provider:               row.Provider,
		ProviderReference:      row.ProviderReference,
		ProviderActionURL:      row.ProviderActionUrl,
		Region:                 row.Region,
		RoutingDecisionID:      row.RoutingDecisionID,
		AttemptCount:           row.AttemptCount,
		InternalTransactionID:  row.InternalTransactionID,
		ReceiptAssetID:         row.ReceiptAssetID,
		Status:                 row.Status,
		FailureCode:            row.FailureCode,
		FailureReason:          row.FailureReason,
		CreatedAt:              row.CreatedAt,
		UpdatedAt:              row.UpdatedAt,
		SettledAt:              settled,
	}
}

func toStateEvent(row walletdb.PaymentStateEvent) PaymentStateEvent {
	meta := json.RawMessage(row.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return PaymentStateEvent{
		ID:        row.ID,
		PaymentID: row.PaymentID,
		FromState: row.FromState,
		ToState:   row.ToState,
		ActorType: row.ActorType,
		ActorID:   row.ActorID,
		Reason:    row.Reason,
		Metadata:  meta,
		CreatedAt: row.CreatedAt,
	}
}

func toProviderAttempt(row walletdb.ProviderAttempt) ProviderAttempt {
	return ProviderAttempt{
		ID:                  row.ID,
		PaymentID:           row.PaymentID,
		RoutingDecisionID:   row.RoutingDecisionID,
		Provider:            row.Provider,
		Operation:           row.Operation,
		AttemptNumber:       row.AttemptNumber,
		RequestReference:    row.RequestReference,
		ResponseReference:   row.ResponseReference,
		Status:              row.Status,
		ErrorCode:           row.ErrorCode,
		ErrorMessage:        row.ErrorMessage,
		ErrorClassification: row.ErrorClassification,
		IdempotencyKey:      row.IdempotencyKey,
		LatencyMs:           row.LatencyMs,
		CreatedAt:           row.CreatedAt,
	}
}
