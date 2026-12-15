package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/riverqueue/river"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/dedup"
	"github.com/mproyyan/job-aggregator/internal/domain"
	"github.com/mproyyan/job-aggregator/internal/normalizer"
)

const (
	defaultBlockedSnooze = 15 * time.Minute
	defaultRecentHours   = 12
)

// Deduplicator persists normalized job batches.
type Deduplicator interface {
	UpsertBatch(ctx context.Context, jobs []domain.NormalizedJob) (dedup.UpsertStats, error)
}

// CrawlStore records crawl telemetry and checks existing sources for watermark pagination.
type CrawlStore interface {
	CountRecentExistingSources(ctx context.Context, arg sqlc.CountRecentExistingSourcesParams) (int64, error)
	InsertCrawlRun(ctx context.Context, arg sqlc.InsertCrawlRunParams) (int64, error)
}

// PageEnqueuer enqueues follow-up CrawlPageArgs jobs.
type PageEnqueuer interface {
	EnqueueCrawlPage(ctx context.Context, args CrawlPageArgs) error
}

// CrawlPageWorker processes CrawlPageArgs jobs for all portals.
type CrawlPageWorker struct {
	river.WorkerDefaults[CrawlPageArgs]

	connectors         map[string]connector.Connector
	dedup              Deduplicator
	store              CrawlStore
	enqueuer           PageEnqueuer
	logger             *slog.Logger
	maxPages           int
	watermarkThreshold float64
	minJitter          time.Duration
	maxJitter          time.Duration
}

// CrawlWorkerConfig tunes CrawlPageWorker pacing and pagination guards.
type CrawlWorkerConfig struct {
	MaxPages           int
	WatermarkThreshold float64
	MinJitter          time.Duration
	MaxJitter          time.Duration
}

// NewCrawlPageWorker constructs a CrawlPageWorker.
func NewCrawlPageWorker(
	connectors map[string]connector.Connector,
	dedup Deduplicator,
	store CrawlStore,
	enqueuer PageEnqueuer,
	logger *slog.Logger,
	cfg CrawlWorkerConfig,
) *CrawlPageWorker {
	if cfg.MaxPages <= 0 {
		cfg.MaxPages = 5
	}
	if cfg.WatermarkThreshold <= 0 || cfg.WatermarkThreshold > 1 {
		cfg.WatermarkThreshold = 0.80
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &CrawlPageWorker{
		connectors:         connectors,
		dedup:              dedup,
		store:              store,
		enqueuer:           enqueuer,
		logger:             logger,
		maxPages:           cfg.MaxPages,
		watermarkThreshold: cfg.WatermarkThreshold,
		minJitter:          cfg.MinJitter,
		maxJitter:          cfg.MaxJitter,
	}
}

func (w *CrawlPageWorker) Work(ctx context.Context, job *river.Job[CrawlPageArgs]) error {
	args := job.Args
	conn, ok := w.connectors[args.Portal]
	if !ok {
		return river.JobCancel(fmt.Errorf("unknown portal %q", args.Portal))
	}

	if err := w.pace(ctx); err != nil {
		return err
	}

	pageNum := args.Page
	if pageNum < 1 {
		pageNum = 1
	}
	maxPages := args.MaxPages
	if maxPages <= 0 {
		maxPages = w.maxPages
	}

	startedAt := time.Now().UTC()
	rawPage, err := conn.FetchPage(ctx, domain.SearchQuery{
		Keyword: args.Keyword,
		Page:    pageNum,
		Cursor:  args.Cursor,
	})
	finishedAt := time.Now().UTC()
	durationMs := int32(finishedAt.Sub(startedAt).Milliseconds())

	if err != nil {
		return w.handleFetchError(ctx, args, pageNum, durationMs, startedAt, finishedAt, err)
	}

	if rawPage.Healed {
		w.logger.Warn("sidecar self-healed operation",
			"portal", args.Portal,
			"keyword", args.Keyword,
			"tier", rawPage.Tier,
			"changes", rawPage.HealChanges,
		)
	}

	// Check watermark overlap BEFORE upserting so last_seen_at reflects prior crawls.
	overlapRatio := w.computeWatermarkOverlap(ctx, args.Portal, rawPage.Jobs)

	normalized := make([]domain.NormalizedJob, 0, len(rawPage.Jobs))
	for _, raw := range rawPage.Jobs {
		if raw.Source == "" {
			raw.Source = args.Portal
		}
		normalized = append(normalized, normalizer.Normalize(raw))
	}

	stats, err := w.dedup.UpsertBatch(ctx, normalized)
	if err != nil {
		w.recordRun(ctx, sqlc.InsertCrawlRunParams{
			Portal:       args.Portal,
			Keyword:      args.Keyword,
			Page:         int32(pageNum),
			Status:       "error",
			Tier:         int16(max(rawPage.Tier, 1)),
			Healed:       rawPage.Healed,
			JobsFetched:  int32(len(rawPage.Jobs)),
			DurationMs:   durationMs,
			ErrorMessage: pgtype.Text{String: err.Error(), Valid: true},
			StartedAt:    startedAt,
			FinishedAt:   finishedAt,
		})
		return fmt.Errorf("persist crawled batch: %w", err)
	}

	w.recordRun(ctx, sqlc.InsertCrawlRunParams{
		Portal:       args.Portal,
		Keyword:      args.Keyword,
		Page:         int32(pageNum),
		Status:       "ok",
		Tier:         int16(max(rawPage.Tier, 1)),
		Healed:       rawPage.Healed,
		JobsFetched:  int32(len(rawPage.Jobs)),
		JobsInserted: int32(stats.Inserted + stats.Merged),
		JobsUpdated:  int32(stats.Updated),
		DurationMs:   durationMs,
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
	})

	if rawPage.HasMore && pageNum < maxPages && overlapRatio < w.watermarkThreshold && w.enqueuer != nil {
		nextPage := rawPage.NextPage
		if nextPage <= pageNum {
			nextPage = pageNum + 1
		}
		if err := w.enqueuer.EnqueueCrawlPage(ctx, CrawlPageArgs{
			Portal:   args.Portal,
			Keyword:  args.Keyword,
			Page:     nextPage,
			Cursor:   rawPage.NextCursor,
			MaxPages: maxPages,
		}); err != nil {
			w.logger.Warn("failed to enqueue next crawl page",
				"portal", args.Portal,
				"keyword", args.Keyword,
				"next_page", nextPage,
				"error", err,
			)
		}
	} else if rawPage.HasMore && overlapRatio >= w.watermarkThreshold {
		w.logger.Info("watermark threshold reached; stopping pagination",
			"portal", args.Portal,
			"keyword", args.Keyword,
			"page", pageNum,
			"overlap_ratio", overlapRatio,
		)
	}

	return nil
}

func (w *CrawlPageWorker) handleFetchError(
	ctx context.Context,
	args CrawlPageArgs,
	pageNum int,
	durationMs int32,
	startedAt, finishedAt time.Time,
	err error,
) error {
	var rl *connector.RateLimitError
	if errors.As(err, &rl) {
		cooldown := ClampCooldown(rl.RetryAfter)
		retryMs := int32(cooldown.Milliseconds())
		w.recordRun(ctx, sqlc.InsertCrawlRunParams{
			Portal:       args.Portal,
			Keyword:      args.Keyword,
			Page:         int32(pageNum),
			Status:       "rate",
			Tier:         1,
			DurationMs:   durationMs,
			RetryAfterMs: pgtype.Int4{Int32: retryMs, Valid: true},
			ErrorMessage: pgtype.Text{String: rl.Error(), Valid: true},
			StartedAt:    startedAt,
			FinishedAt:   finishedAt,
		})
		return river.JobSnooze(cooldown)
	}

	var bl *connector.BlockedError
	if errors.As(err, &bl) {
		cooldown := defaultBlockedSnooze
		retryMs := int32(cooldown.Milliseconds())
		w.recordRun(ctx, sqlc.InsertCrawlRunParams{
			Portal:       args.Portal,
			Keyword:      args.Keyword,
			Page:         int32(pageNum),
			Status:       "blocked",
			Tier:         3,
			DurationMs:   durationMs,
			RetryAfterMs: pgtype.Int4{Int32: retryMs, Valid: true},
			ErrorMessage: pgtype.Text{String: bl.Error(), Valid: true},
			StartedAt:    startedAt,
			FinishedAt:   finishedAt,
		})
		return river.JobSnooze(cooldown)
	}

	var dr *connector.DriftError
	if errors.As(err, &dr) {
		w.recordRun(ctx, sqlc.InsertCrawlRunParams{
			Portal:       args.Portal,
			Keyword:      args.Keyword,
			Page:         int32(pageNum),
			Status:       "drift",
			Tier:         1,
			DurationMs:   durationMs,
			ErrorMessage: pgtype.Text{String: dr.Error(), Valid: true},
			StartedAt:    startedAt,
			FinishedAt:   finishedAt,
		})
		return river.JobCancel(dr)
	}

	w.recordRun(ctx, sqlc.InsertCrawlRunParams{
		Portal:       args.Portal,
		Keyword:      args.Keyword,
		Page:         int32(pageNum),
		Status:       "error",
		Tier:         1,
		DurationMs:   durationMs,
		ErrorMessage: pgtype.Text{String: err.Error(), Valid: true},
		StartedAt:    startedAt,
		FinishedAt:   finishedAt,
	})
	return err
}

func (w *CrawlPageWorker) computeWatermarkOverlap(ctx context.Context, portal string, jobs []domain.RawJob) float64 {
	if len(jobs) == 0 || w.store == nil {
		return 0
	}
	ids := make([]string, 0, len(jobs))
	for _, j := range jobs {
		if j.SourceJobID != "" {
			ids = append(ids, j.SourceJobID)
		}
	}
	if len(ids) == 0 {
		return 0
	}

	existing, err := w.store.CountRecentExistingSources(ctx, sqlc.CountRecentExistingSourcesParams{
		Source:       portal,
		SourceJobIds: ids,
		RecentHours:  defaultRecentHours,
	})
	if err != nil {
		w.logger.Warn("watermark lookup failed; continuing pagination", "portal", portal, "error", err)
		return 0
	}
	return float64(existing) / float64(len(ids))
}

func (w *CrawlPageWorker) recordRun(ctx context.Context, params sqlc.InsertCrawlRunParams) {
	if w.store == nil {
		return
	}
	if _, err := w.store.InsertCrawlRun(ctx, params); err != nil {
		w.logger.Warn("failed to record crawl_run", "portal", params.Portal, "error", err)
	}
}

func (w *CrawlPageWorker) pace(ctx context.Context) error {
	if w.maxJitter <= 0 {
		return nil
	}
	delay := w.minJitter
	if span := w.maxJitter - w.minJitter; span > 0 {
		delay += time.Duration(rand.Int64N(int64(span)))
	}
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
