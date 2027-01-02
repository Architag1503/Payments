// Package intelligence implements Milestone 9 Financial Intelligence:
// event-driven analytics read models, multi-currency financial metrics,
// explainable transaction categorization, budgets with deduplicated alerts,
// savings goals, resumable historical backfill, and ledger reconciliation.
package intelligence

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Domain errors mapped consistently by httpx.Error.
var (
	ErrCategoryNotFound   = fmt.Errorf("category %w", apperr.ErrNotFound)
	ErrRuleNotFound       = fmt.Errorf("categorization rule %w", apperr.ErrNotFound)
	ErrBudgetNotFound     = fmt.Errorf("budget %w", apperr.ErrNotFound)
	ErrGoalNotFound       = fmt.Errorf("savings goal %w", apperr.ErrNotFound)
	ErrFactNotFound       = fmt.Errorf("transaction analytics record %w", apperr.ErrNotFound)
	ErrBackfillNotFound   = fmt.Errorf("backfill job %w", apperr.ErrNotFound)
	ErrReconRunNotFound   = fmt.Errorf("reconciliation run %w", apperr.ErrNotFound)
	ErrReconExcNotFound   = fmt.Errorf("reconciliation exception %w", apperr.ErrNotFound)
	ErrPermissionDenied   = fmt.Errorf("%w: caller lacks required analytics permission for this tenant", apperr.ErrForbidden)
	ErrCrossTenantDenied  = fmt.Errorf("%w: cross-tenant analytics access denied", apperr.ErrForbidden)
	ErrConflict           = fmt.Errorf("%w: resource state conflict", apperr.ErrConflict)
	ErrInvalidTimezone    = apperr.NewRule("invalid_timezone", "reporting timezone must be a valid IANA timezone identifier")
	ErrInvalidDateRange   = apperr.NewRule("invalid_date_range", "date range is invalid or exceeds maximum allowed window")
	ErrUnsupportedCurr    = apperr.NewRule("unsupported_currency", "currency is not supported")
	ErrSystemImmutable    = apperr.NewRule("system_category_immutable", "system default categories cannot be modified or deleted")
	ErrCredentialsRefused = apperr.NewRule("sensitive_data_prohibited", "sensitive card numbers, CVVs, banking credentials, or secrets are prohibited")
	ErrGoalTerminal       = apperr.NewRule("goal_terminal", "savings goal cannot accept modifications in its current terminal state")
	ErrLinkedWalletNeeded = apperr.NewRule("linked_wallet_required", "wallet_transfer contribution requires source_wallet_id and goal linked_wallet_id")
)

// System category deterministic UUIDs (seeded by migration 000020).
var (
	CatShopping        = uuid.MustParse("00000000-0000-7000-9000-000000000001")
	CatFoodAndDining   = uuid.MustParse("00000000-0000-7000-9000-000000000002")
	CatGroceries       = uuid.MustParse("00000000-0000-7000-9000-000000000003")
	CatTransportation  = uuid.MustParse("00000000-0000-7000-9000-000000000004")
	CatTravel          = uuid.MustParse("00000000-0000-7000-9000-000000000005")
	CatHealthcare      = uuid.MustParse("00000000-0000-7000-9000-000000000006")
	CatEducation       = uuid.MustParse("00000000-0000-7000-9000-000000000007")
	CatEntertainment   = uuid.MustParse("00000000-0000-7000-9000-000000000008")
	CatUtilities       = uuid.MustParse("00000000-0000-7000-9000-000000000009")
	CatHousing         = uuid.MustParse("00000000-0000-7000-9000-000000000010")
	CatInsurance       = uuid.MustParse("00000000-0000-7000-9000-000000000011")
	CatSubscriptions   = uuid.MustParse("00000000-0000-7000-9000-000000000012")
	CatBusinessExpense = uuid.MustParse("00000000-0000-7000-9000-000000000013")
	CatSalaryAndIncome = uuid.MustParse("00000000-0000-7000-9000-000000000014")
	CatInvestments     = uuid.MustParse("00000000-0000-7000-9000-000000000015")
	CatTransfers       = uuid.MustParse("00000000-0000-7000-9000-000000000016")
	CatFeesAndCharges  = uuid.MustParse("00000000-0000-7000-9000-000000000017")
	CatRefunds         = uuid.MustParse("00000000-0000-7000-9000-000000000018")
	CatOther           = uuid.MustParse("00000000-0000-7000-9000-000000000019")
)

const (
	MaxRangeDays       = 366
	DefaultPageLimit   = 50
	MaxPageLimit       = 500
	OverBudgetAlertPct = 101 // sentinel recorded in budget_alert_history when spending exceeds 100%
)

var validCurrencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

// Config configures the Milestone 9 Financial Intelligence domain service.
type Config struct {
	WalletStore   *wallet.Store
	WalletService *wallet.Service
	Keys          *idempotency.Store
	Rates         fx.Provider
	AICategorizer AICategorizer
	Logger        *slog.Logger
}

// Service owns Financial Intelligence read models, categorization, budgets,
// savings goals, backfill, and reconciliation.
type Service struct {
	store  *wallet.Store
	wallet *wallet.Service
	keys   *idempotency.Store
	rates  fx.Provider
	ai     AICategorizer
	logger *slog.Logger
}

// NewService constructs a Service instance.
func NewService(cfg Config) *Service {
	l := cfg.Logger
	if l == nil {
		l = slog.Default()
	}
	ai := cfg.AICategorizer
	if ai == nil {
		ai = DisabledAICategorizer{}
	}
	return &Service{
		store:  cfg.WalletStore,
		wallet: cfg.WalletService,
		keys:   cfg.Keys,
		rates:  cfg.Rates,
		ai:     ai,
		logger: l,
	}
}

func normalizeCurrency(raw string) (string, error) {
	c := strings.ToUpper(strings.TrimSpace(raw))
	if c == "" {
		return "", nil
	}
	if !validCurrencyRe.MatchString(c) {
		return "", ErrUnsupportedCurr
	}
	switch c {
	case "USD", "EUR", "GBP", "JPY", "INR", "KWD":
		return c, nil
	default:
		return "", ErrUnsupportedCurr
	}
}

func isValidActorRole(role string) bool {
	switch role {
	case "", "merchant", "customer", "wallet_owner", "platform":
		return true
	default:
		return false
	}
}

func pgTS(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func pgTSVal(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func pgDate(t time.Time) pgtype.Date {
	u := t.UTC()
	return pgtype.Date{Time: time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC), Valid: true}
}

func pgText(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func pgInt8(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func pgInt4(v *int32) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: *v, Valid: true}
}

func pgBool(v *bool) pgtype.Bool {
	if v == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *v, Valid: true}
}
