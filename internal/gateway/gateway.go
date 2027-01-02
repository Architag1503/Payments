// Package gateway is the payments API's front door. It routes requests to
// our services, and holds no business rules: the services decide everything.
package gateway

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/wallet/walletclient"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Config is what the gateway needs: services, token checks and limits.
type Config struct {
	AuthURL   *url.URL             // the auth service, over HTTP
	Transfers *url.URL             // the transfer service, over HTTP
	Webhooks  *url.URL             // the webhook service, over HTTP
	WalletAPI *url.URL             // the wallet's REST API, for conversions
	Wallet    *walletclient.Client // the wallet service, over gRPC
	Verifier  *authn.Verifier
	Redis     *redis.Client // the rate limiters' buckets
	IPLimit   int           // requests per minute from one IP address, to public routes
	UserLimit int           // requests per minute from one user
	Origins   []string      // browser apps that may call us
	Logger    *slog.Logger
}

// How long each service gets to answer. Auth hashes passwords, slowly.
const (
	authTimeout     = 5 * time.Second
	walletTimeout   = 3 * time.Second
	checkoutTimeout = 10 * time.Second
	transferTimeout = 3 * time.Second
	webhookTimeout  = 3 * time.Second
	reportTimeout   = time.Minute // a year of entries
)

// New returns the gateway's handler.
func New(cfg Config) http.Handler {
	byIP := NewLimiter(cfg.Redis, cfg.IPLimit, time.Minute).Middleware(clientIP)
	byUser := NewLimiter(cfg.Redis, cfg.UserLimit, time.Minute).Middleware(userID)
	// Public routes are limited per IP. Private ones need a token first.
	public := func(d time.Duration, h http.Handler) http.Handler {
		return httpx.Chain(h, byIP, timeout(d))
	}
	private := func(d time.Duration, h http.Handler) http.Handler {
		return httpx.Chain(h, cfg.Verifier.Require, byUser, timeout(d))
	}

	mux := http.NewServeMux()

	auth := newProxy(cfg.AuthURL)
	mux.Handle("POST /v1/auth/register", public(authTimeout, auth))
	mux.Handle("POST /v1/auth/login", public(authTimeout, auth))
	mux.Handle("POST /v1/auth/refresh", public(authTimeout, auth))
	mux.Handle("/v1/auth/", private(authTimeout, auth))

	wallet := &walletAPI{client: cfg.Wallet}
	mux.Handle("POST /v1/wallets", private(walletTimeout, rpc(wallet.create)))
	mux.Handle("GET /v1/wallets/{id}", private(walletTimeout, rpc(wallet.get)))
	mux.Handle("GET /v1/wallets/{id}/balance", private(walletTimeout, rpc(wallet.balance)))
	mux.Handle("GET /v1/wallets/{id}/escrow-balance", private(walletTimeout, newProxy(cfg.WalletAPI)))
	mux.Handle("POST /v1/wallets/{id}/deposits", private(walletTimeout, rpc(wallet.deposit)))
	// Statements are files, not messages: the wallet's REST API streams them.
	mux.Handle("GET /v1/wallets/{id}/statement.csv", private(reportTimeout, newProxy(cfg.WalletAPI)))
	// Quotes and conversions: only our users call them, so they stay REST.
	mux.Handle("/v1/fx/", private(walletTimeout, newProxy(cfg.WalletAPI)))
	// Private payment assets backed by Neon Object Storage.
	walletProxy := newProxy(cfg.WalletAPI)
	mux.Handle("/v1/assets", private(reportTimeout, walletProxy))
	mux.Handle("/v1/assets/", private(reportTimeout, walletProxy))

	// Milestone 3: Payment Links, Hosted Checkout & Reporting.
	mux.Handle("POST /v1/payment-links", private(checkoutTimeout, walletProxy))
	mux.Handle("GET /v1/payment-links", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/payment-links/{id}", private(walletTimeout, walletProxy))
	mux.Handle("PATCH /v1/payment-links/{id}", private(walletTimeout, walletProxy))
	mux.Handle("POST /v1/payment-links/{id}/deactivate", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/payment-links/{id}/payments", private(walletTimeout, walletProxy))

	mux.Handle("POST /v1/checkout/sessions", public(checkoutTimeout, walletProxy))
	mux.Handle("GET /v1/checkout/sessions/{id}", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/checkout/tokens/{token}", public(walletTimeout, walletProxy))
	mux.Handle("POST /v1/checkout/sessions/{id}/pay", public(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/checkout/tokens/{token}/pay", public(checkoutTimeout, walletProxy))

	mux.Handle("GET /v1/payments", private(reportTimeout, walletProxy))
	mux.Handle("GET /v1/payments/report.csv", private(reportTimeout, walletProxy))
	mux.Handle("GET /v1/payments/{id}", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/payments/{id}/receipt", private(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/payments/{id}/verify", private(checkoutTimeout, walletProxy))
	mux.Handle("GET /v1/payments/{id}/routing", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/analytics/payments", private(reportTimeout, walletProxy))

	// Milestone 4: Smart Payment Routing, Provider Health & Policy Administration.
	mux.Handle("GET /v1/providers", private(walletTimeout, walletProxy))
	mux.Handle("/v1/providers/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/routing/", private(walletTimeout, walletProxy))

	// Milestone 5: Subscriptions, Recurring Billing, Invoices & Admin Operations.
	mux.Handle("/v1/payment-authorizations", private(walletTimeout, walletProxy))
	mux.Handle("/v1/payment-authorizations/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/retry-policies", private(walletTimeout, walletProxy))
	mux.Handle("/v1/retry-policies/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/subscription-plans", private(walletTimeout, walletProxy))
	mux.Handle("/v1/subscription-plans/", private(walletTimeout, walletProxy))
	mux.Handle("POST /v1/subscriptions", private(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/subscriptions/{id}/change-plan", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/subscriptions", private(walletTimeout, walletProxy))
	mux.Handle("/v1/subscriptions/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/invoices", private(reportTimeout, walletProxy))
	mux.Handle("/v1/invoices/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/billing/", private(reportTimeout, walletProxy))
	mux.Handle("/v1/admin/billing/", private(checkoutTimeout, walletProxy))

	// Milestone 6: Escrow, Split Payments, Beneficiaries, Payouts & Reconciliation.
	mux.Handle("POST /v1/payment-links/{id}/split-config", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/payments/{id}/allocations", private(walletTimeout, walletProxy))
	mux.Handle("POST /v1/escrows", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/escrows", private(reportTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/pay", private(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/capture", private(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/confirm-funding", private(walletTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/hold", private(walletTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/release", private(checkoutTimeout, walletProxy))
	mux.Handle("POST /v1/escrows/{id}/refund", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/escrows/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/split-configs", private(walletTimeout, walletProxy))
	mux.Handle("/v1/split-configs/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/beneficiaries", private(walletTimeout, walletProxy))
	mux.Handle("/v1/beneficiaries/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/payouts", private(walletTimeout, walletProxy))
	mux.Handle("/v1/payouts/", private(checkoutTimeout, walletProxy))
	mux.Handle("GET /v1/escrow/summary", private(reportTimeout, walletProxy))
	mux.Handle("/v1/admin/escrow/", private(checkoutTimeout, walletProxy))

	// Milestone 7: Enterprise Approval Workflow, Maker-Checker Policies, RBAC & Payment Refunds.
	mux.Handle("POST /v1/payments/{id}/refund", private(checkoutTimeout, walletProxy))
	mux.Handle("GET /v1/payments/{id}/refunds", private(walletTimeout, walletProxy))
	mux.Handle("/v1/approval-policies", private(walletTimeout, walletProxy))
	mux.Handle("/v1/approval-policies/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/approval-requests", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/approval-requests/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/approval-delegations", private(walletTimeout, walletProxy))
	mux.Handle("/v1/approval-delegations/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/merchants/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/approvals/", private(reportTimeout, walletProxy))
	mux.Handle("/v1/admin/approval-requests/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/admin/approval-worker/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/admin/merchants/", private(walletTimeout, walletProxy))

	// Milestone 8: Disputes & Chargeback Management.
	mux.Handle("/v1/disputes", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/disputes/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/admin/disputes/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/admin/dispute-worker/", private(checkoutTimeout, walletProxy))

	// Milestone 9: Financial Intelligence, Categorization, Budgets & Savings Goals.
	mux.Handle("/v1/analytics/", private(reportTimeout, walletProxy))
	mux.Handle("/v1/categories", private(walletTimeout, walletProxy))
	mux.Handle("/v1/categories/", private(walletTimeout, walletProxy))
	mux.Handle("GET /v1/transactions/{id}/category", private(walletTimeout, walletProxy))
	mux.Handle("PUT /v1/transactions/{id}/category", private(walletTimeout, walletProxy))
	mux.Handle("/v1/categorization/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/budgets", private(walletTimeout, walletProxy))
	mux.Handle("/v1/budgets/", private(walletTimeout, walletProxy))
	mux.Handle("/v1/savings-goals", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/savings-goals/", private(checkoutTimeout, walletProxy))
	mux.Handle("/v1/admin/analytics/", private(reportTimeout, walletProxy))

	mux.Handle("/pay/", public(checkoutTimeout, walletProxy))
	mux.Handle("/checkout/", public(checkoutTimeout, walletProxy))

	// Transfers are sagas now: the transfer service runs them.
	transfers := newProxy(cfg.Transfers)
	mux.Handle("POST /v1/transfers", private(transferTimeout, transfers))
	mux.Handle("GET /v1/transfers/{id}", private(transferTimeout, transfers))

	// Inbound provider webhooks (authenticated strictly via cryptographic signature)
	// and merchant webhook endpoints / deliveries.
	webhookProxy := newProxy(cfg.Webhooks)
	mux.Handle("POST /v1/webhooks/providers/{provider}", public(webhookTimeout, webhookProxy))
	mux.Handle("/v1/webhooks/", private(webhookTimeout, webhookProxy))
	mux.HandleFunc("/", httpx.NotFound)

	// Observe goes first. We face the internet, so a client's trace context
	// is only linked, never continued: nobody outside decides what we sample.
	edge := otelhttp.WithPublicEndpointFn(func(*http.Request) bool { return true })
	return httpx.Chain(httpx.Routes(mux),
		httpx.Observe(edge),
		httpx.RequestID,
		httpx.AccessLog(cfg.Logger),
		httpx.Recover(cfg.Logger),
		secureHeaders,
		cors(cfg.Origins),
		limitBody(64<<10),
	)
}

// secureHeaders asks browsers to be strict with our answers: never sniff JSON
// into HTML, never frame it, run nothing in it, keep our URLs to ourselves,
// and only ever talk to us over HTTPS.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/checkout/") || strings.HasPrefix(r.URL.Path, "/pay/") {
			h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		} else {
			h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		}
		h.Set("Referrer-Policy", "no-referrer")
		// Browsers only heed it over HTTPS, which our load balancer serves.
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}

// timeout gives each request a deadline, which its context carries upstream.
func timeout(d time.Duration) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

const maxAssetUploadBody = 6 << 20 // 5 MiB file limit + multipart header overhead

// limitBody caps request bodies at n bytes, allowing larger multipart payloads
// exclusively on the authenticated asset upload route.
func limitBody(n int64) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := n
			pTrim := strings.TrimSuffix(r.URL.Path, "/")
			if r.Method == http.MethodPost && (pTrim == "/v1/assets" || (strings.HasPrefix(pTrim, "/v1/disputes/") && strings.HasSuffix(pTrim, "/evidence"))) {
				limit = maxAssetUploadBody
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}
