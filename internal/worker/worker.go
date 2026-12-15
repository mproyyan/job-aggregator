package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/mproyyan/job-aggregator/internal/config"
	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

// ClientManager wraps a River client and exposes clean enqueue helpers.
type ClientManager struct {
	Client *river.Client[pgx.Tx]
}

// NewClientManager creates a River client configured with per-portal sequential queues and periodic schedules.
func NewClientManager(
	pool *pgxpool.Pool,
	cfg config.Config,
	connectors map[string]connector.Connector,
	dedup Deduplicator,
	logger *slog.Logger,
) (*ClientManager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	queries := sqlc.New(pool)
	mgr := &ClientManager{}

	workers := river.NewWorkers()
	river.AddWorker(workers, NewCrawlPageWorker(
		connectors,
		dedup,
		queries,
		mgr,
		logger,
		CrawlWorkerConfig{
			MaxPages:           cfg.MaxPagesPerSeed,
			WatermarkThreshold: cfg.WatermarkThreshold,
			MinJitter:          1 * time.Second,
			MaxJitter:          3 * time.Second,
		},
	))
	river.AddWorker(workers, NewSeedPortalWorker(mgr, cfg.SeedKeywords, cfg.MaxPagesPerSeed, logger))
	river.AddWorker(workers, NewStalenessReaperWorker(queries, cfg.ReaperStaleHours, logger))

	periodicJobs := []*river.PeriodicJob{
		newPortalPeriodicJob(domain.PortalDealls, 4*time.Hour),
		newPortalPeriodicJob(domain.PortalKalibrr, 4*time.Hour),
		newPortalPeriodicJob(domain.PortalGlints, 6*time.Hour),
		newPortalPeriodicJob(domain.PortalJobStreet, 6*time.Hour),
		river.NewPeriodicJob(
			river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) {
				opts := (StalenessReaperArgs{}).InsertOpts()
				return StalenessReaperArgs{}, &opts
			},
			nil,
		),
	}

	riverClient, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Logger: logger,
		Queues: map[string]river.QueueConfig{
			domain.PortalDealls:    {MaxWorkers: 1},
			domain.PortalKalibrr:   {MaxWorkers: 1},
			domain.PortalGlints:    {MaxWorkers: 1},
			domain.PortalJobStreet: {MaxWorkers: 1},
			QueueMaintenance:       {MaxWorkers: 1},
		},
		Workers:      workers,
		PeriodicJobs: periodicJobs,
	})
	if err != nil {
		return nil, fmt.Errorf("create river client: %w", err)
	}

	mgr.Client = riverClient
	return mgr, nil
}

// EnqueueCrawlPage inserts a CrawlPageArgs job onto its portal-specific queue.
func (m *ClientManager) EnqueueCrawlPage(ctx context.Context, args CrawlPageArgs) error {
	if m.Client == nil {
		return fmt.Errorf("river client not initialized")
	}
	opts := args.InsertOpts()
	_, err := m.Client.Insert(ctx, args, &opts)
	return err
}

// TriggerSeed enqueues a SeedPortalArgs job for the given portal.
func (m *ClientManager) TriggerSeed(ctx context.Context, portal string) error {
	if m.Client == nil {
		return fmt.Errorf("river client not initialized")
	}
	args := SeedPortalArgs{Portal: portal}
	opts := args.InsertOpts()
	_, err := m.Client.Insert(ctx, args, &opts)
	return err
}

func newPortalPeriodicJob(portal string, interval time.Duration) *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(interval),
		func() (river.JobArgs, *river.InsertOpts) {
			args := SeedPortalArgs{Portal: portal}
			opts := args.InsertOpts()
			return args, &opts
		},
		nil,
	)
}
