package neone2e_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/jobs"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func requireEnv(t *testing.T, key string) string {
	t.Helper()
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		t.Fatalf("required environment variable %s is not set", key)
	}
	return v
}

func assertSQLDenied(t *testing.T, ctx context.Context, conn *pgx.Conn, label, sql string) {
	t.Helper()
	_, err := conn.Exec(ctx, sql)
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	if !ok || pgErr.Code != "42501" {
		t.Fatalf("%s: got %v, want SQLSTATE 42501 (insufficient_privilege)", label, err)
	}
	t.Logf("[PASS] %s denied (SQLSTATE %s)", label, pgErr.Code)
}

// TestNeonIntegration verifies live Neon Lakebase Postgres connectivity,
// migration versions, least-privilege roles, advisory locks, and private Object
// Storage end-to-end when NEON_E2E=1 is explicitly set.
func TestNeonIntegration(t *testing.T) {
	if testing.Short() || os.Getenv("NEON_E2E") != "1" {
		t.Skip("set NEON_E2E=1 (without -short) to run live Neon end-to-end integration tests")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	services := []struct {
		name        string
		envKey      string
		wantRole    string
		wantVersion int
	}{
		{"wallet", "WALLET_DATABASE_URL", "wallet_app", 20},
		{"auth", "AUTH_DATABASE_URL", "auth_app", 4},
		{"transfer", "TRANSFER_DATABASE_URL", "transfer_app", 5},
		{"notification", "NOTIFICATION_DATABASE_URL", "notification_app", 1},
		{"webhook", "WEBHOOK_DATABASE_URL", "webhook_app", 2},
	}

	pools := make(map[string]*pgxpool.Pool, len(services))
	for _, svc := range services {
		dsn := requireEnv(t, svc.envKey)
		verifyRes, err := postgres.VerifyConnection(ctx, postgres.Config{
			URL:            dsn,
			MaxConns:       2,
			MinConns:       0,
			ConnectTimeout: 10 * time.Second,
		}, svc.name)
		if err != nil {
			t.Fatalf("%s VerifyConnection: %v", svc.name, err)
		}
		if verifyRes.User != svc.wantRole || verifyRes.Database != svc.name || !verifyRes.SSLInUse {
			t.Fatalf("%s unexpected VerifyResult: %+v", svc.name, verifyRes)
		}

		pool, err := postgres.NewPool(ctx, dsn, 2)
		if err != nil {
			t.Fatalf("%s NewPool: %v", svc.name, err)
		}
		pools[svc.name] = pool
		defer pool.Close()

		var version int
		var dirty bool
		if err := pool.QueryRow(ctx, "SELECT version, dirty FROM schema_migrations").Scan(&version, &dirty); err != nil {
			t.Fatalf("%s schema_migrations: %v", svc.name, err)
		}
		if version != svc.wantVersion || dirty {
			t.Fatalf("%s schema_migrations = (%d, %v), want (%d, false)",
				svc.name, version, dirty, svc.wantVersion)
		}

		// Perform an isolated transactional write/read/delete probe on each DB
		// without mutating application tables or schema.
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("%s begin temp probe tx: %v", svc.name, err)
		}
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE e2e_probe (id uuid PRIMARY KEY, note text NOT NULL) ON COMMIT DROP`); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("%s create temp table: %v", svc.name, err)
		}
		probeID := uuid.New()
		if _, err := tx.Exec(ctx, `INSERT INTO e2e_probe (id, note) VALUES ($1, $2)`, probeID, "neon-e2e"); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("%s insert temp table: %v", svc.name, err)
		}
		var gotNote string
		if err := tx.QueryRow(ctx, `SELECT note FROM e2e_probe WHERE id = $1`, probeID).Scan(&gotNote); err != nil || gotNote != "neon-e2e" {
			_ = tx.Rollback(ctx)
			t.Fatalf("%s select temp table: note=%q err=%v", svc.name, gotNote, err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM e2e_probe WHERE id = $1`, probeID); err != nil {
			_ = tx.Rollback(ctx)
			t.Fatalf("%s delete temp table: %v", svc.name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("%s commit temp probe tx: %v", svc.name, err)
		}

		t.Logf("[PASS] %-12s role=%s db=%s ssl=%v(%s) recovery=%v schema_version=%d dirty=%v temp_crud=ok",
			svc.name, verifyRes.User, verifyRes.Database, verifyRes.SSLInUse, verifyRes.SSLProtocol,
			verifyRes.InRecovery, version, dirty)
	}

	// Verify cross-database isolation: wallet_app must not connect to auth.
	walletU, err := url.Parse(postgres.DirectDSN(requireEnv(t, "WALLET_DATABASE_URL")))
	if err != nil {
		t.Fatal(err)
	}
	crossU := *walletU
	crossU.Path = "/auth"
	if c, err := pgx.Connect(ctx, crossU.String()); err == nil {
		c.Close(ctx)
		t.Fatal("wallet_app unexpectedly connected to auth database")
	} else {
		t.Logf("[PASS] cross-database connect wallet_app -> auth refused: %v", err)
	}

	// Verify least-privilege SQL enforcement on wallet_app.
	walletDirect, err := pgx.Connect(ctx, postgres.DirectDSN(requireEnv(t, "WALLET_DATABASE_URL")))
	if err != nil {
		t.Fatalf("wallet direct connect: %v", err)
	}
	defer walletDirect.Close(ctx)
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE entries", "UPDATE entries SET amount = amount + 1")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE transactions", "DELETE FROM transactions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE payment_state_events", "UPDATE payment_state_events SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE provider_attempts", "DELETE FROM provider_attempts")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE routing_decisions", "UPDATE routing_decisions SET selection_reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE routing_decisions", "DELETE FROM routing_decisions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE routing_policy_versions", "UPDATE routing_policy_versions SET change_reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE circuit_breaker_events", "DELETE FROM circuit_breaker_events")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE audit_log", "UPDATE audit_log SET action = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE invoice_line_items", "UPDATE invoice_line_items SET description = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE invoice_line_items", "DELETE FROM invoice_line_items")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE billing_attempts", "UPDATE billing_attempts SET failure_code = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE subscription_events", "DELETE FROM subscription_events")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE split_configuration_versions", "UPDATE split_configuration_versions SET platform_fee_bps = 1")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE split_configuration_versions", "DELETE FROM split_configuration_versions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE split_allocations", "UPDATE split_allocations SET amount = 1")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE split_allocations", "DELETE FROM split_allocations")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE payout_attempts", "UPDATE payout_attempts SET status = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE payout_attempts", "DELETE FROM payout_attempts")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE escrow_events", "UPDATE escrow_events SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE escrow_events", "DELETE FROM escrow_events")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE approval_policy_versions", "UPDATE approval_policy_versions SET change_reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE approval_policy_versions", "DELETE FROM approval_policy_versions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE approval_policy_stages", "UPDATE approval_policy_stages SET name = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE approval_request_snapshots", "DELETE FROM approval_request_snapshots")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE approval_decisions", "UPDATE approval_decisions SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE approval_decisions", "DELETE FROM approval_decisions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE approval_audit_events", "UPDATE approval_audit_events SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE approval_audit_events", "DELETE FROM approval_audit_events")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE dispute_references", "UPDATE dispute_references SET snapshot = '{}'::jsonb")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE dispute_references", "DELETE FROM dispute_references")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE dispute_history", "UPDATE dispute_history SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE dispute_history", "DELETE FROM dispute_history")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE dispute_evidence_versions", "UPDATE dispute_evidence_versions SET original_filename = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE dispute_evidence_versions", "DELETE FROM dispute_evidence_versions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE dispute_evidence_access_log", "UPDATE dispute_evidence_access_log SET reason = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE dispute_evidence_access_log", "DELETE FROM dispute_evidence_access_log")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE dispute_notes", "UPDATE dispute_notes SET body = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE dispute_notes", "DELETE FROM dispute_notes")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE budget_alert_history", "UPDATE budget_alert_history SET delivery_status = 'SENT'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE budget_alert_history", "DELETE FROM budget_alert_history")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app UPDATE savings_goal_contributions", "UPDATE savings_goal_contributions SET note = 'x'")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app DELETE savings_goal_contributions", "DELETE FROM savings_goal_contributions")
	assertSQLDenied(t, ctx, walletDirect, "wallet_app CREATE TABLE", "CREATE TABLE neon_e2e_forbidden (id int)")

	// Verify INR & provider_clearing system accounts plus Milestone 3-8 table schemas exist on Neon.
	var sysCount int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM accounts
		WHERE kind = 'system' AND (
			(currency = 'INR' AND name IN ('settlement', 'holds', 'fx', 'fx_fees', 'provider_clearing'))
			OR (name = 'provider_clearing' AND currency IN ('USD', 'EUR', 'GBP', 'JPY'))
			OR (name IN ('escrow_clearing', 'escrow_holds', 'refund_liability', 'beneficiary_payable', 'escrow_fees', 'dispute_withheld', 'chargeback_loss', 'dispute_fee_expense', 'dispute_recovered') AND currency IN ('USD', 'EUR', 'GBP', 'JPY', 'INR'))
		)`).Scan(&sysCount); err != nil || sysCount != 54 {
		t.Fatalf("wallet system accounts = %d, want 54 (err=%v)", sysCount, err)
	}
	var m3Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('payment_links', 'checkout_sessions', 'payments', 'payment_state_events', 'provider_attempts')`,
	).Scan(&m3Count); err != nil || m3Count != 5 {
		t.Fatalf("wallet Milestone 3 tables = %d, want 5 (err=%v)", m3Count, err)
	}
	var m4Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('providers', 'provider_accounts', 'provider_fee_schedules', 'routing_policies', 'routing_policy_versions', 'routing_decisions', 'provider_circuit_states', 'circuit_breaker_events', 'provider_health_snapshots', 'audit_log')`,
	).Scan(&m4Count); err != nil || m4Count != 10 {
		t.Fatalf("wallet Milestone 4 tables = %d, want 10 (err=%v)", m4Count, err)
	}
	var m5Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('subscription_plans', 'subscription_prices', 'payment_authorizations', 'retry_policies', 'subscriptions', 'billing_cycles', 'billing_jobs', 'invoice_sequences', 'invoices', 'invoice_line_items', 'billing_attempts', 'subscription_events')`,
	).Scan(&m5Count); err != nil || m5Count != 12 {
		t.Fatalf("wallet Milestone 5 tables = %d, want 12 (err=%v)", m5Count, err)
	}
	var m6Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('beneficiaries', 'split_configurations', 'split_configuration_versions', 'split_configuration_rules', 'escrow_arrangements', 'escrow_holds', 'escrow_releases', 'escrow_refunds', 'split_allocations', 'payout_instructions', 'payout_attempts', 'escrow_events')`,
	).Scan(&m6Count); err != nil || m6Count != 12 {
		t.Fatalf("wallet Milestone 6 tables = %d, want 12 (err=%v)", m6Count, err)
	}
	t.Log("[PASS] Milestone 5 & 6 Neon escrow/split/payout tables & append-only grants verified")
	var m7Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('merchant_controls', 'merchant_memberships', 'payment_refunds', 'approval_policies', 'approval_policy_versions', 'approval_policy_stages', 'approval_requests', 'approval_request_snapshots', 'approval_stages', 'approval_decisions', 'approval_execution_records', 'approval_delegations', 'approval_audit_events')`,
	).Scan(&m7Count); err != nil || m7Count != 13 {
		t.Fatalf("wallet Milestone 7 tables = %d, want 13 (err=%v)", m7Count, err)
	}
	t.Log("[PASS] Milestone 7 Neon approval workflow, RBAC & payment refund tables + immutable grants verified")
	var m8Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN ('dispute_reason_mappings', 'disputes', 'dispute_references', 'dispute_history', 'dispute_assignments', 'dispute_evidence', 'dispute_evidence_versions', 'dispute_evidence_access_log', 'dispute_submission_packages', 'dispute_submissions', 'dispute_deadlines', 'dispute_provider_events', 'dispute_financial_adjustments', 'dispute_notes', 'dispute_reconciliation_records')`,
	).Scan(&m8Count); err != nil || m8Count != 15 {
		t.Fatalf("wallet Milestone 8 tables = %d, want 15 (err=%v)", m8Count, err)
	}
	t.Log("[PASS] Milestone 8 Neon dispute, chargeback, evidence, deadline & reconciliation tables + immutable grants verified")
	var m9Count int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public'
		  AND table_name IN (
			'tenant_analytics_preferences', 'financial_categories', 'verified_merchant_classifications',
			'categorization_rules', 'transaction_categories', 'analytics_processed_events',
			'analytics_processing_checkpoints', 'analytics_transaction_facts', 'analytics_daily_metrics',
			'analytics_monthly_metrics', 'analytics_category_spending', 'analytics_fx_rates',
			'budget_profiles', 'budget_periods', 'budget_alert_history', 'savings_goals',
			'savings_goal_contributions', 'analytics_backfill_jobs', 'analytics_reconciliation_runs',
			'analytics_reconciliation_exceptions'
		  )`,
	).Scan(&m9Count); err != nil || m9Count != 20 {
		t.Fatalf("wallet Milestone 9 tables = %d, want 20 (err=%v)", m9Count, err)
	}
	var sysCatCount int
	if err := pools["wallet"].QueryRow(ctx, `
		SELECT count(*)::int FROM financial_categories WHERE is_system = true AND is_active = true`,
	).Scan(&sysCatCount); err != nil || sysCatCount != 19 {
		t.Fatalf("seeded system financial categories = %d, want 19 (err=%v)", sysCatCount, err)
	}
	t.Log("[PASS] Milestone 9 Neon financial intelligence tables, 19 default categories & append-only grants verified")
	var whInCount int
	if err := pools["webhook"].QueryRow(ctx, `
		SELECT count(*)::int FROM information_schema.tables
		WHERE table_schema = 'public' AND table_name = 'provider_webhook_events'`,
	).Scan(&whInCount); err != nil || whInCount != 1 {
		t.Fatalf("webhook provider_webhook_events table missing: %d err=%v", whInCount, err)
	}
	t.Log("[PASS] Milestone 3 Neon tables, INR & clearing accounts, and append-only grants verified")

	// Real write, read, and cleanup through wallet pooled runtime connection.
	walletPool := pools["wallet"]
	testScope := "neon-e2e"
	testKey := uuid.NewString()
	if _, err := walletPool.Exec(ctx, `
		INSERT INTO idempotency_keys (scope, key, fingerprint, status, response_code, response_body, expires_at)
		VALUES ($1, $2, $3, 'completed', 200, $4, now() + interval '5 minutes')`,
		testScope, testKey, []byte("e2e-fp"), []byte(`{"ok":true}`),
	); err != nil {
		t.Fatalf("wallet pooled insert: %v", err)
	}
	var gotStatus string
	if err := walletPool.QueryRow(ctx, `
		SELECT status FROM idempotency_keys WHERE scope = $1 AND key = $2`,
		testScope, testKey,
	).Scan(&gotStatus); err != nil || gotStatus != "completed" {
		t.Fatalf("wallet pooled select: status=%q err=%v", gotStatus, err)
	}
	if _, err := walletPool.Exec(ctx, `DELETE FROM idempotency_keys WHERE scope = $1 AND key = $2`, testScope, testKey); err != nil {
		t.Fatalf("wallet pooled cleanup: %v", err)
	}
	t.Log("[PASS] wallet pooled write, read, and cleanup succeeded")

	// Verify advisory lock leader election over Neon direct connection.
	electCtx, electCancel := context.WithTimeout(ctx, 15*time.Second)
	led := make(chan struct{})
	elector := jobs.NewElector(
		postgres.DirectDSN(requireEnv(t, "WALLET_DATABASE_URL")),
		"neon-e2e-lock-"+uuid.NewString(),
		slog.New(slog.DiscardHandler),
	)
	go elector.Run(electCtx, func(c context.Context) {
		close(led)
		<-c.Done()
	})
	select {
	case <-led:
		t.Log("[PASS] jobs.Elector acquired pg_advisory_lock over Neon direct connection")
		electCancel()
	case <-time.After(10 * time.Second):
		electCancel()
		t.Fatal("jobs.Elector failed to acquire pg_advisory_lock")
	}

	// End-to-end Neon Private Object Storage validation (bucket: payment-assets).
	s3Cfg := storage.Config{
		Endpoint:        requireEnv(t, "AWS_ENDPOINT_URL_S3"),
		Region:          requireEnv(t, "AWS_REGION"),
		AccessKeyID:     requireEnv(t, "AWS_ACCESS_KEY_ID"),
		SecretAccessKey: requireEnv(t, "AWS_SECRET_ACCESS_KEY"),
		Bucket:          storage.DefaultBucket,
		MaxBytes:        storage.DefaultMaxBytes,
		PresignTTL:      5 * time.Minute,
	}
	s3Store, err := storage.NewS3Client(s3Cfg)
	if err != nil {
		t.Fatalf("NewS3Client: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer := auth.NewSigner(priv, 5*time.Minute)
	aliceToken, _ := signer.Issue(uuid.New(), time.Now())
	bobToken, _ := signer.Issue(uuid.New(), time.Now())

	mux := http.NewServeMux()
	wallet.NewAssetHandler(wallet.NewAssetService(walletPool, s3Store)).Register(mux)
	srv := httptest.NewServer(authn.NewVerifier(pub).Require(mux))
	defer srv.Close()

	// 1. Upload synthetic PDF via authenticated backend endpoint.
	pdfData := []byte("%PDF-1.7\n% Neon E2E synthetic test file\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
	sum := sha256.Sum256(pdfData)
	wantSHA := hex.EncodeToString(sum[:])

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("category", storage.CategoryReceipts)
	_ = mw.WriteField("resource_id", "e2e-"+uuid.NewString())
	partHdr := make(textproto.MIMEHeader)
	partHdr.Set("Content-Disposition", `form-data; name="file"; filename="test-receipt.pdf"`)
	partHdr.Set("Content-Type", "application/pdf")
	fw, err := mw.CreatePart(partHdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pdfData)
	_ = mw.Close()

	upReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/assets", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+aliceToken)
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("upload request: %v", err)
	}
	upBody, _ := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d, want 201: %s", upResp.StatusCode, upBody)
	}
	var uploaded wallet.Asset
	if err := json.Unmarshal(upBody, &uploaded); err != nil {
		t.Fatalf("decode uploaded asset: %v", err)
	}
	if uploaded.SHA256 != wantSHA || uploaded.Status != "ready" || uploaded.Bucket != storage.DefaultBucket {
		t.Fatalf("unexpected uploaded asset: %+v", uploaded)
	}
	t.Logf("[PASS] uploaded object to Neon bucket=%s key=%s", uploaded.Bucket, uploaded.ObjectKey)

	// 2. Verify object exists in Neon S3 via HeadObject.
	headInfo, err := s3Store.Head(ctx, uploaded.ObjectKey)
	if err != nil || headInfo.ContentLength != int64(len(pdfData)) {
		t.Fatalf("HeadObject: info=%+v err=%v", headInfo, err)
	}
	t.Logf("[PASS] verified object exists in Neon Object Storage (size=%d)", headInfo.ContentLength)

	// 3. Verify unauthorized access is denied (unauthenticated, wrong user, anonymous direct S3).
	unauthResp, err := http.Get(srv.URL + "/v1/assets/" + uploaded.ID.String() + "/download")
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated download status = %d, want 401", unauthResp.StatusCode)
	}

	bobReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/assets/"+uploaded.ID.String()+"/download", nil)
	bobReq.Header.Set("Authorization", "Bearer "+bobToken)
	bobResp, err := http.DefaultClient.Do(bobReq)
	if err != nil {
		t.Fatal(err)
	}
	bobResp.Body.Close()
	if bobResp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong user download status = %d, want 404", bobResp.StatusCode)
	}

	directS3URL := strings.TrimRight(s3Cfg.Endpoint, "/") + "/" + s3Cfg.Bucket + "/" + uploaded.ObjectKey
	anonS3Resp, err := http.Get(directS3URL)
	if err != nil {
		t.Fatal(err)
	}
	anonS3Resp.Body.Close()
	if anonS3Resp.StatusCode != http.StatusForbidden && anonS3Resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous direct S3 GET status = %d, want 403/401", anonS3Resp.StatusCode)
	}
	t.Logf("[PASS] unauthorized access denied (backend unauth=401, wrong_user=404, direct_s3=%d)", anonS3Resp.StatusCode)

	// 4. Download through authorized backend endpoint.
	dlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/assets/"+uploaded.ID.String()+"/download", nil)
	dlReq.Header.Set("Authorization", "Bearer "+aliceToken)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBytes, pdfData) {
		t.Fatalf("authorized download failed: status=%d match=%v", dlResp.StatusCode, bytes.Equal(dlBytes, pdfData))
	}
	t.Log("[PASS] authorized backend download matched uploaded bytes")

	// 5. Retrieve via short-lived presigned GET URL.
	urlReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/assets/"+uploaded.ID.String()+"/url", nil)
	urlReq.Header.Set("Authorization", "Bearer "+aliceToken)
	urlResp, err := http.DefaultClient.Do(urlReq)
	if err != nil {
		t.Fatal(err)
	}
	urlBody, _ := io.ReadAll(urlResp.Body)
	urlResp.Body.Close()
	if urlResp.StatusCode != http.StatusOK {
		t.Fatalf("presign GET status = %d: %s", urlResp.StatusCode, urlBody)
	}
	var signedDL wallet.PresignedDownload
	if err := json.Unmarshal(urlBody, &signedDL); err != nil {
		t.Fatal(err)
	}
	signedResp, err := http.Get(signedDL.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	signedBytes, _ := io.ReadAll(signedResp.Body)
	signedResp.Body.Close()
	if signedResp.StatusCode != http.StatusOK || !bytes.Equal(signedBytes, pdfData) {
		t.Fatalf("presigned GET status=%d match=%v", signedResp.StatusCode, bytes.Equal(signedBytes, pdfData))
	}
	t.Log("[PASS] short-lived presigned GET URL downloaded object from Neon")

	// 6. Presigned PUT upload + CompleteUpload flow.
	invData := []byte("synthetic-invoice-test")
	preBodyReq := fmt.Sprintf(
		`{"category":"invoices","resource_id":"inv-e2e-1","filename":"inv.txt","content_type":"text/plain","size_bytes":%d}`,
		len(invData),
	)
	preReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/assets/presign", strings.NewReader(preBodyReq))
	preReq.Header.Set("Authorization", "Bearer "+aliceToken)
	preResp, err := http.DefaultClient.Do(preReq)
	if err != nil {
		t.Fatal(err)
	}
	preBody, _ := io.ReadAll(preResp.Body)
	preResp.Body.Close()
	if preResp.StatusCode != http.StatusCreated {
		t.Fatalf("presign PUT status=%d body=%s", preResp.StatusCode, preBody)
	}
	var preOut wallet.PresignedUpload
	if err := json.Unmarshal(preBody, &preOut); err != nil {
		t.Fatal(err)
	}
	putReq, _ := http.NewRequestWithContext(ctx, http.MethodPut, preOut.UploadURL, bytes.NewReader(invData))
	putReq.Header.Set("Content-Type", "text/plain")
	putReq.ContentLength = int64(len(invData))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK && putResp.StatusCode != http.StatusCreated {
		t.Fatalf("presigned PUT upload status=%d", putResp.StatusCode)
	}
	compReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/assets/"+preOut.Asset.ID.String()+"/complete", nil)
	compReq.Header.Set("Authorization", "Bearer "+aliceToken)
	compResp, err := http.DefaultClient.Do(compReq)
	if err != nil {
		t.Fatal(err)
	}
	compResp.Body.Close()
	if compResp.StatusCode != http.StatusOK {
		t.Fatalf("complete upload status=%d", compResp.StatusCode)
	}
	t.Log("[PASS] presigned PUT + CompleteUpload verified against Neon")

	// 7. Delete temporary test objects and verify no longer accessible.
	for _, id := range []uuid.UUID{uploaded.ID, preOut.Asset.ID} {
		delReq, _ := http.NewRequestWithContext(ctx, http.MethodDelete, srv.URL+"/v1/assets/"+id.String(), nil)
		delReq.Header.Set("Authorization", "Bearer "+aliceToken)
		delResp, err := http.DefaultClient.Do(delReq)
		if err != nil {
			t.Fatal(err)
		}
		delResp.Body.Close()
		if delResp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete %s status=%d", id, delResp.StatusCode)
		}

		afterReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/assets/"+id.String()+"/download", nil)
		afterReq.Header.Set("Authorization", "Bearer "+aliceToken)
		afterResp, err := http.DefaultClient.Do(afterReq)
		if err != nil {
			t.Fatal(err)
		}
		afterResp.Body.Close()
		if afterResp.StatusCode != http.StatusNotFound {
			t.Fatalf("download after delete %s status=%d, want 404", id, afterResp.StatusCode)
		}
	}

	if _, err := s3Store.Head(ctx, uploaded.ObjectKey); !errors.Is(err, storage.ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound after delete, got %v", err)
	}
	afterSignedResp, err := http.Get(signedDL.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	afterSignedResp.Body.Close()
	if afterSignedResp.StatusCode != http.StatusNotFound && afterSignedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("presigned GET after delete status=%d, want 404/403", afterSignedResp.StatusCode)
	}

	_, _ = walletPool.Exec(ctx, `DELETE FROM payment_assets WHERE id = ANY($1)`, []uuid.UUID{uploaded.ID, preOut.Asset.ID})
	t.Log("[PASS] deleted test objects and verified inaccessible via backend, S3 Head, and presigned URL")
}
