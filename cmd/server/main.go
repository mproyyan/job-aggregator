package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mproyyan/job-aggregator/internal/api"
	"github.com/mproyyan/job-aggregator/internal/config"
	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/connector/dealls"
	"github.com/mproyyan/job-aggregator/internal/connector/kalibrr"
	"github.com/mproyyan/job-aggregator/internal/connector/sidecar"
	"github.com/mproyyan/job-aggregator/internal/db"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/dedup"
	"github.com/mproyyan/job-aggregator/internal/domain"
	"github.com/mproyyan/job-aggregator/internal/worker"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := newLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := connectPool(ctx, cfg.DatabaseURL, logger)
	if err != nil {
		return fmt.Errorf("connect database: %w", err)
	}
	defer pool.Close()

	if err := db.RunMigrations(ctx, pool); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	logger.Info("database migrations applied")

	sidecarClient := sidecar.NewClient(cfg.SidecarURL, cfg.SidecarToken)
	connectors := map[string]connector.Connector{
		domain.PortalDealls:    dealls.New(),
		domain.PortalKalibrr:   kalibrr.New(),
		domain.PortalGlints:    sidecar.NewGlintsConnector(sidecarClient),
		domain.PortalJobStreet: sidecar.NewJobStreetConnector(sidecarClient),
	}

	deduper := dedup.NewPostgresDeduplicator(pool)
	queries := sqlc.New(pool)

	riverMgr, err := worker.NewClientManager(pool, cfg, connectors, deduper, logger)
	if err != nil {
		return fmt.Errorf("init worker manager: %w", err)
	}

	if err := riverMgr.Client.Start(ctx); err != nil {
		return fmt.Errorf("start river client: %w", err)
	}
	logger.Info("river workers started")

	if cfg.EnableStartupSeed {
		seedEmptyPortals(ctx, queries, riverMgr, logger)
	}

	apiSrv := api.NewServer(
		queries,
		pool,
		sidecarClient,
		riverMgr,
		logger,
		api.WithAllowedOrigins(cfg.AllowedOrigins),
		api.WithCrawlTriggerAPIKey(cfg.CrawlTriggerAPIKey),
	)
	httpSrv := apiSrv.NewHTTPServer(cfg.HTTPAddr)

	httpErrCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTPAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErrCh <- err
		}
		close(httpErrCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-httpErrCh:
		if err != nil {
			return fmt.Errorf("http server error: %w", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http server shutdown error", "error", err)
	}

	if err := riverMgr.Client.Stop(shutdownCtx); err != nil {
		logger.Error("river client stop error", "error", err)
	}

	logger.Info("server stopped cleanly")
	return nil
}

func connectPool(ctx context.Context, databaseURL string, logger *slog.Logger) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	poolCfg.MaxConns = 20
	poolCfg.MinConns = 2
	poolCfg.MaxConnLifetime = 30 * time.Minute
	poolCfg.MaxConnIdleTime = 5 * time.Minute

	const maxAttempts = 10
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
		if err == nil {
			pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err = pool.Ping(pingCtx)
			cancel()
			if err == nil {
				return pool, nil
			}
			pool.Close()
		}
		lastErr = err
		logger.Warn("waiting for postgres", "attempt", attempt, "max_attempts", maxAttempts, "error", err)

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}

	return nil, fmt.Errorf("postgres unavailable after %d attempts: %w", maxAttempts, lastErr)
}

func seedEmptyPortals(ctx context.Context, queries *sqlc.Queries, mgr *worker.ClientManager, logger *slog.Logger) {
	for _, portal := range domain.AllPortals {
		cnt, err := queries.CountRecentPortalRuns(ctx, sqlc.CountRecentPortalRunsParams{
			Portal: portal,
			Hours:  4,
		})
		if err != nil {
			logger.Warn("check recent portal runs failed", "portal", portal, "error", err)
			continue
		}
		if cnt == 0 {
			if err := mgr.TriggerSeed(ctx, portal); err != nil {
				logger.Warn("enqueue startup seed failed", "portal", portal, "error", err)
			} else {
				logger.Info("enqueued startup seed", "portal", portal)
			}
		}
	}
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
