package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fiston-user/payments/db"
	walletv1 "github.com/fiston-user/payments/gen/wallet/v1"
	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/dispute"
	"github.com/fiston-user/payments/internal/escrow"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/intelligence"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/fiston-user/payments/internal/platform/debug"
	"github.com/fiston-user/payments/internal/platform/grpcx"
	"github.com/fiston-user/payments/internal/platform/health"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/jobs"
	"github.com/fiston-user/payments/internal/platform/logging"
	"github.com/fiston-user/payments/internal/platform/mtls"
	"github.com/fiston-user/payments/internal/platform/natsx"
	"github.com/fiston-user/payments/internal/platform/outbox"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/subscription"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/fiston-user/payments/internal/webhook"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc/credentials"
	grpchealth "google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

// version is stamped at build time: go build -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	healthcheck := flag.Bool("healthcheck", false, "exit 0 if the service is ready: for Docker")
	migrate := flag.Bool("migrate", false, "apply the database migrations, and exit")
	verifyDB := flag.Bool("verify-db", false, "verify database connectivity, and exit")
	flag.Parse()
	if err := config.LoadDotEnv(); err != nil {
		fmt.Fprintln(os.Stderr, "wallet:", err)
		os.Exit(2)
	}
	cfg, err := loadConfig(config.New(os.LookupEnv), *migrate, *verifyDB)
	if err != nil {
		// There's no logger yet: its settings are part of the configuration.
		fmt.Fprintln(os.Stderr, "wallet:", err)
		os.Exit(2)
	}
	// Docker's health check: the binary checks itself, then exits.
	if *healthcheck {
		if err := health.Probe(cfg.HTTPAddr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	logger := logging.New(os.Stdout, logging.Options{
		Service: "wallet",
		Version: version,
		Level:   cfg.LogLevel,
		Format:  cfg.LogFormat,
	})
	// Code that logs through the slog package functions gets our logger too.
	slog.SetDefault(logger)
	logger.Info("starting", "env", cfg.Env, "log_level", cfg.LogLevel.String())

	// Apply the migrations, then exit: the one-shot step before a new version
	// starts, in Compose, and in Kubernetes.
	if *migrate {
		version, err := postgres.Migrate(cfg.DB.MigrationURL, db.Migrations("wallet"))
		if err != nil {
			logger.Error("migrate", "err", err)
			os.Exit(1)
		}
		logger.Info("database migrated", "schema_version", version)
		return
	}

	if *verifyDB {
		if err := postgres.VerifyAndLog(context.Background(), cfg.DBPool, "wallet", cfg.DB.Provider, logger); err != nil {
			logger.Error("verify database", "err", err)
			os.Exit(1)
		}
		return
	}

	// Traces go to the collector in OTEL_EXPORTER_OTLP_ENDPOINT, if there is one.
	stopTracing, err := telemetry.Setup(context.Background(),
		telemetry.Options{Service: "wallet", Version: version, Env: cfg.Env})
	if err != nil {
		logger.Error("telemetry", "err", err)
		os.Exit(1)
	}

	pool, err := postgres.NewPoolWithConfig(context.Background(), cfg.DBPool)
	if err != nil {
		logger.Error("connect to postgres", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to postgres",
		"provider", cmp.Or(cfg.DB.Provider, "default"),
		"max_conns", pool.Config().MaxConns,
		"min_conns", pool.Config().MinConns,
	)
	outbox.RegisterMetrics(pool)
	postgres.RegisterMetrics("main", pool)
	// Reports get a pool of their own, a bulkhead: at the end of the month,
	// finance can't take the connections that payments need.
	reportsCfg := cfg.DBPool
	reportsCfg.MaxConns = int32(cfg.DBReportConns)
	reportsCfg.MinConns = min(cfg.DBPool.MinConns, reportsCfg.MaxConns)
	reports, err := postgres.NewPoolWithConfig(context.Background(), reportsCfg)
	if err != nil {
		logger.Error("connect to postgres", "err", err)
		os.Exit(1)
	}
	postgres.RegisterMetrics("reports", reports)
	wallet.RegisterMetrics(pool)

	// Redis is only a cache in front of Postgres. If it's down, we start
	// anyway, without the cache, and use it as soon as it's back.
	rdb, err := redis.NewClient(cfg.RedisURL)
	if err != nil {
		logger.Error("connect to redis", "err", err)
		os.Exit(1)
	}
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		logger.Warn("redis unreachable, idempotency keys use postgres only", "err", err)
	} else {
		logger.Info("connected to redis")
	}

	// NATS, for events. Like Postgres, and unlike Redis, it must be there when
	// we start: the stream has to exist.
	nc, err := natsx.Connect(cfg.NATSURL, "wallet", logger)
	if err != nil {
		logger.Error("connect to nats", "err", err)
		os.Exit(1)
	}
	logger.Info("connected to nats", "url", nc.ConnectedUrl())
	js, err := jetstream.New(nc)
	if err != nil {
		logger.Error("jetstream", "err", err)
		os.Exit(1)
	}
	if err := natsx.EnsureStream(context.Background(), js, walletevents.StreamConfig(cfg.NATSReplicas)); err != nil {
		logger.Error("create stream", "err", err)
		os.Exit(1)
	}

	// The auth service's public key: enough to check access tokens, and
	// useless for making them.
	pub, err := authn.ReadPublicKey(cfg.PublicKeyFile)
	if err != nil {
		logger.Error("read auth public key", "err", err)
		os.Exit(1)
	}
	verifier := authn.NewVerifier(pub)
	// Our certificate, and our CA's: for mTLS with our other services.
	certs, err := mtls.Load(cfg.TLSDir)
	if err != nil {
		logger.Error("load certificates", "err", err)
		os.Exit(1)
	}

	// The wallet is ready when its database is. NATS isn't checked: while it's
	// down, events wait in the outbox, and payments carry on.
	probes := health.New(logger, map[string]health.Check{"postgres": pool.Ping})
	mux := http.NewServeMux()
	probes.Register(mux)
	// For Prometheus, which scrapes it every few seconds. The gateway never routes it.
	mux.Handle("GET /metrics", promhttp.Handler())

	// The wallet API, where every route needs an access token, and a JSON 404
	// for everything else.
	// Rates for currency conversion: built into the binary, for development.
	// In production, a Provider that asks a bank, or a market data feed.
	rates, err := fx.DevRates(cfg.Env)
	if err != nil {
		logger.Error("fx rates", "err", err)
		os.Exit(1)
	}
	var objectStore storage.Store
	if cfg.Storage.Configured() {
		s3Client, err := storage.NewS3Client(cfg.Storage)
		if err != nil {
			logger.Error("configure object storage", "err", err)
			os.Exit(1)
		}
		objectStore = s3Client
		logger.Info("configured object storage", "bucket", s3Client.Bucket(), "region", cfg.Storage.Region)
	}

	store := wallet.NewStore(pool).ReportsOn(reports)
	svc := wallet.NewService(store).WithFX(wallet.FX{
		Rates: rates, QuoteTTL: cfg.FXQuoteTTL, FeeBps: int64(cfg.FXFeeBps),
	})
	keys := idempotency.NewStore(pool, rdb)
	handler := wallet.NewHandler(svc, keys)
	assetSvc := wallet.NewAssetService(pool, objectStore)
	assets := wallet.NewAssetHandler(assetSvc)

	providers := provider.NewRegistry()
	if cfg.SandboxEnabled {
		names := sandbox.RegisterConfigured(providers, sandbox.MultiProviderOptions{
			PrimarySecret: cfg.SandboxWebhookSecret,
			ProviderSecrets: map[string]string{
				"sandbox_a": cfg.SandboxAWebhookSecret,
				"sandbox_b": cfg.SandboxBWebhookSecret,
				"sandbox_c": cfg.SandboxCWebhookSecret,
			},
			MultiProvider: cfg.SandboxMultiEnabled,
		})
		logger.Info("registered sandbox payment providers", "providers", names)
	}
	provEnv := provider.EnvironmentSandbox
	if cfg.Env == "production" {
		provEnv = provider.EnvironmentProduction
	}
	routingSvc := routing.NewService(routing.Config{
		Pool:                    pool,
		Redis:                   rdb,
		Registry:                providers,
		Environment:             provEnv,
		WindowLabel:             cfg.RoutingWindowLabel,
		DisableMerchantPolicies: !cfg.RoutingAllowMerchantPolicies,
		Logger:                  logger,
	})
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := routingSvc.SyncFromRegistryAndDB(syncCtx); err != nil {
		syncCancel()
		logger.Error("sync routing providers and capabilities", "err", err)
		os.Exit(1)
	}
	syncCancel()
	routingHandler := routing.NewHandler(routingSvc)

	var walletAuth checkout.WalletAuthenticator
	if cfg.AuthURL != "" {
		walletAuth = &httpWalletAuthenticator{baseURL: strings.TrimRight(cfg.AuthURL, "/"), verifier: verifier}
	}
	checkoutSvc := checkout.NewService(checkout.Config{
		WalletStore:         store,
		WalletService:       svc,
		Keys:                keys,
		Providers:           providers,
		Router:              routingSvc,
		Assets:              assetSvc,
		Authenticator:       walletAuth,
		PublicBaseURL:       cfg.PublicBaseURL,
		SessionTTL:          cfg.CheckoutSessionTTL,
		StalePaymentTimeout: cfg.StalePaymentTimeout,
		CSRFKey:             []byte(cfg.CheckoutCSRFKey),
		Logger:              logger,
	})
	checkoutHandler := checkout.NewHandler(checkoutSvc, verifier)

	subSvc := subscription.NewService(subscription.Config{
		WalletStore:   store,
		WalletService: svc,
		Checkout:      checkoutSvc,
		Providers:     providers,
		Router:        routingSvc,
		Keys:          keys,
		LeaseDuration: cfg.BillingLeaseTTL,
		Logger:        logger,
	})
	checkoutSvc.SetSubscriptionHook(subSvc)
	subHandler := subscription.NewHandler(subSvc)

	escrowSvc := escrow.NewService(escrow.Config{
		WalletStore:   store,
		WalletService: svc,
		Checkout:      checkoutSvc,
		Providers:     providers,
		Router:        routingSvc,
		Keys:          keys,
		LeaseDuration: cfg.EscrowLeaseTTL,
		Logger:        logger,
	})
	checkoutSvc.SetEscrowHook(escrowSvc)
	escrowHandler := escrow.NewHandler(escrowSvc)

	approvalSvc := approval.NewService(approval.Config{
		WalletStore:   store,
		Keys:          keys,
		HMACKey:       []byte(cfg.ApprovalHMACKey),
		LeaseDuration: cfg.ApprovalLeaseTTL,
		Logger:        logger,
	})
	checkoutSvc.SetApprovalService(approvalSvc)
	subSvc.SetApprovalService(approvalSvc)
	escrowSvc.SetApprovalService(approvalSvc)
	approvalSvc.EnableWalletTransferApprovals(svc)
	approvalHandler := approval.NewHandler(approvalSvc)

	var disputeScanner dispute.MalwareScanner = dispute.UnavailableScanner{}
	if strings.TrimSpace(cfg.DisputeClamAVAddr) != "" {
		disputeScanner = dispute.ClamAVScanner{Addr: cfg.DisputeClamAVAddr}
	}
	disputeSvc := dispute.NewService(dispute.Config{
		WalletStore:             store,
		WalletService:           svc,
		Providers:               providers,
		Router:                  routingSvc,
		Keys:                    keys,
		Storage:                 objectStore,
		MalwareScanner:          disputeScanner,
		LeaseDuration:           cfg.DisputeLeaseTTL,
		HighValueThresholdMinor: cfg.DisputeHighValueMinor,
		Logger:                  logger,
	})
	disputeSvc.SetApprovalService(approvalSvc)
	disputeSvc.SetEscrowHook(&disputeEscrowBridge{svc: escrowSvc})
	disputeSvc.SetRefundHook(&disputeRefundBridge{svc: checkoutSvc})
	checkoutSvc.SetDisputeHook(disputeSvc)
	disputeHandler := dispute.NewHandler(disputeSvc)

	intelSvc := intelligence.NewService(intelligence.Config{
		WalletStore:   store,
		WalletService: svc,
		Keys:          keys,
		Rates:         rates,
		Logger:        logger,
	})
	intelHandler := intelligence.NewHandler(intelSvc)

	api := http.NewServeMux()
	handler.Register(api)
	assets.Register(api)
	checkoutHandler.RegisterAuthenticated(api)
	routingHandler.RegisterAuthenticated(api)
	subHandler.RegisterAuthenticated(api)
	escrowHandler.RegisterAuthenticated(api)
	approvalHandler.RegisterAuthenticated(api)
	disputeHandler.RegisterAuthenticated(api)
	intelHandler.RegisterAuthenticated(api)
	api.HandleFunc("/", httpx.NotFound)
	mux.Handle("/v1/", verifier.Require(httpx.Routes(api)))
	checkoutHandler.RegisterPublicCheckout(mux)
	// Reports for finance, over mTLS: only our back office's tools may fetch them.
	internal := http.NewServeMux()
	handler.RegisterInternal(internal)
	internal.Handle("POST /internal/payments/provider-events", httpx.HandlerFunc(checkoutSvc.HandleProviderWebhookHTTP))
	internal.HandleFunc("/", httpx.NotFound)
	mux.Handle("/internal/", mtls.Allow("ops")(httpx.Routes(internal)))
	// Go's profiler, for our ops tools: over mTLS, on the internal port.
	mux.Handle("/internal/debug/", mtls.Allow("ops")(debug.Handler()))
	mux.HandleFunc("/", httpx.NotFound)

	// The same service, over gRPC, for our other services. Every RPC needs an
	// access token, except health checks, and holds: sagas call those for
	// users who may be long gone. The gateway never routes to them.
	noToken := []string{
		healthpb.Health_ServiceDesc.ServiceName,
		walletv1.HoldService_ServiceDesc.ServiceName,
	}
	grpcSrv := grpcx.NewServer(logger, credentials.NewTLS(certs.Server()),
		// Who may call what, by their certificates. The gateway calls the
		// wallet API for its users, and only sagas may hold money.
		mtls.Authorize(map[string][]string{
			walletv1.WalletService_ServiceDesc.ServiceName: {"gateway"},
			walletv1.HoldService_ServiceDesc.ServiceName:   {"transfer"},
			healthpb.Health_ServiceDesc.ServiceName:        {"gateway", "transfer"},
		}),
		verifier.UnaryInterceptor(noToken...))
	walletv1.RegisterWalletServiceServer(grpcSrv, wallet.NewGRPCServer(svc, keys))
	walletv1.RegisterHoldServiceServer(grpcSrv, wallet.NewHoldServer(svc))
	healthSrv := grpchealth.NewServer()
	healthpb.RegisterHealthServer(grpcSrv, healthSrv)
	// Reflection lets tools like grpcurl discover our API. Handy in
	// development; in production, the contract is the .proto file.
	if cfg.Env == "development" {
		reflection.Register(grpcSrv)
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpx.Chain(httpx.Routes(mux),
			httpx.Observe(),
			httpx.RequestID,
			httpx.AccessLog(logger),
			httpx.Recover(logger),
		),
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Forget expired idempotency keys, once an hour.
	go keys.Cleanup(ctx, time.Hour)

	// Scheduled jobs: every replica campaigns, and only the leader runs them.
	// They stop the moment we're asked to, so another replica takes over while
	// we drain.
	runner := jobs.NewRunner(pool, logger,
		jobs.Job{
			Name:  "reconcile",
			Every: cfg.ReconcileEvery,
			At:    cfg.ReconcileAt,
			Run:   wallet.ReconcileJob(store, logger),
		},
		jobs.Job{
			Name:  "checkout-expire",
			Every: cfg.ExpireEvery,
			Run:   checkoutSvc.ExpirationJob(logger),
		},
		jobs.Job{
			Name:  "routing-snapshots",
			Every: cfg.RoutingSnapshotEvery,
			Run:   routingSvc.SnapshotRefreshJob(logger),
		},
		jobs.Job{
			Name:  "billing-scheduler",
			Every: cfg.BillingEvery,
			Run:   subSvc.BillingSchedulerJob(logger),
		},
		jobs.Job{
			Name:  "escrow-worker",
			Every: cfg.EscrowWorkerEvery,
			Run:   escrowSvc.EscrowWorkerJob(logger),
		},
		jobs.Job{
			Name:  "approval-worker",
			Every: cfg.ApprovalWorkerEvery,
			Run: func(ctx context.Context) (any, error) {
				sum, err := approvalSvc.RunWorkerTick(ctx, "leader-approval-worker")
				if err != nil {
					logger.WarnContext(ctx, "approval worker tick failed", "err", err)
				}
				return sum, err
			},
		},
		jobs.Job{
			Name:  "dispute-worker",
			Every: cfg.DisputeWorkerEvery,
			Run: func(ctx context.Context) (any, error) {
				dlSum, err := disputeSvc.ProcessDueDeadlines(ctx, 50)
				if err != nil {
					logger.WarnContext(ctx, "dispute deadline sweep failed", "err", err)
				}
				subSum, sErr := disputeSvc.ProcessDueSubmissions(ctx, "leader-dispute-worker", 25)
				if sErr != nil {
					logger.WarnContext(ctx, "dispute submission sweep failed", "err", sErr)
				}
				return map[string]any{"deadlines": dlSum, "submissions": subSum}, errors.Join(err, sErr)
			},
		},
		jobs.Job{
			Name:  "intelligence-worker",
			Every: cfg.IntelligenceWorkerEvery,
			Run: func(ctx context.Context) (any, error) {
				expGoals, err := intelSvc.ExpireOverdueGoals(ctx)
				if err != nil {
					logger.WarnContext(ctx, "intelligence overdue goal sweep failed", "err", err)
				}
				return map[string]any{"expired_goals": expGoals}, err
			},
		},
	)
	elector := jobs.NewElector(cfg.DB.DirectURL, "wallet-jobs", logger)
	var leader sync.WaitGroup
	leader.Go(func() { elector.Run(ctx, runner.Run) })

	intelConsumers, err := intelSvc.StartConsumers(ctx, js)
	if err != nil {
		logger.Warn("start financial intelligence consumers failed; events can still be backfilled/replayed", "err", err)
	}

	// Subscribe to verified provider webhook callbacks relayed over NATS RPC from webhook service.
	providerSub, err := nc.QueueSubscribe(webhook.SubjectProviderEventRPC, "wallet-provider-webhooks", func(msg *nats.Msg) {
		var evt provider.WebhookEvent
		resp := webhook.ProviderCallbackRPCResponse{}
		if err := json.Unmarshal(msg.Data, &evt); err != nil {
			resp.Permanent = true
			resp.Error = "invalid provider webhook event payload: " + err.Error()
		} else {
			rpcCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := checkoutSvc.HandleProviderEvent(rpcCtx, evt)
			cancel()
			if err == nil {
				resp.OK = true
			} else {
				resp.Permanent = errors.Is(err, checkout.ErrPaymentNotFound) ||
					errors.Is(err, checkout.ErrAmountMismatch) ||
					errors.Is(err, escrow.ErrPayoutNotFound) ||
					errors.Is(err, escrow.ErrRefundNotFound) ||
					errors.Is(err, dispute.ErrDisputeNotFound) ||
					errors.Is(err, dispute.ErrTransactionNotFound) ||
					errors.Is(err, dispute.ErrAmountInvalid)
				resp.Error = err.Error()
			}
		}
		if b, err := json.Marshal(resp); err == nil {
			_ = msg.Respond(b)
		}
	})
	if err != nil {
		logger.Error("subscribe provider webhook rpc", "err", err)
		os.Exit(1)
	}

	// The outbox relay publishes our events. It has a context of its own, so
	// it keeps publishing while the servers drain, and stops after them.
	relayCtx, stopRelay := context.WithCancel(context.Background())
	var relay sync.WaitGroup
	relay.Go(func() { outbox.NewRelay(pool, js, logger).WithListenDSN(cfg.DB.DirectURL).Run(relayCtx) })

	go func() {
		logger.Info("wallet service listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	// The internal port: the same routes, over mTLS. Only what comes in
	// through it gets past mtls.Allow.
	go func() {
		lis, err := tls.Listen("tcp", cfg.InternalAddr, certs.Server())
		if err == nil {
			err = srv.Serve(lis)
		}
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("internal server failed", "err", err)
			os.Exit(1)
		}
	}()

	lis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		logger.Error("grpc listen", "err", err)
		os.Exit(1)
	}
	go func() {
		logger.Info("grpc server listening", "addr", cfg.GRPCAddr)
		if err := grpcSrv.Serve(lis); err != nil {
			logger.Error("grpc server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down gracefully")
	// Readiness fails first, over HTTP and gRPC, so load balancers stop sending
	// us new requests. Then both servers drain, within one deadline.
	healthSrv.Shutdown()
	probes.Drain(cfg.DrainDelay)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("http shutdown failed", "err", err)
		}
	})
	wg.Go(func() { grpcx.Shutdown(shutdownCtx, grpcSrv) })
	wg.Wait()
	logger.Info("servers stopped")
	// Then the relay. A batch it was in the middle of rolls back, and goes
	// out on the next start: at least once.
	stopRelay()
	relay.Wait()
	leader.Wait()
	logger.Info("outbox relay and jobs stopped")

	// Close the connections last: requests that were still finishing needed them.
	for _, c := range intelConsumers {
		c.Stop()
	}
	_ = providerSub.Drain()
	nc.Close()
	pool.Close()
	reports.Close()
	rdb.Close()
	logger.Info("nats, database pool and redis client closed")
	// Last, the spans still waiting in the batch, from everything that stopped.
	if err := stopTracing(shutdownCtx); err != nil {
		logger.Error("flush traces", "err", err)
	}
}

type httpWalletAuthenticator struct {
	baseURL  string
	verifier *authn.Verifier
}

func (a *httpWalletAuthenticator) LoginUser(ctx context.Context, email, password string) (uuid.UUID, string, error) {
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return uuid.Nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/auth/login", bytes.NewReader(body))
	if err != nil {
		return uuid.Nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return uuid.Nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return uuid.Nil, "", authn.ErrInvalidToken
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return uuid.Nil, "", err
	}
	u, err := a.verifier.Verify(tok.AccessToken)
	if err != nil {
		return uuid.Nil, "", err
	}
	return u.ID, tok.AccessToken, nil
}
