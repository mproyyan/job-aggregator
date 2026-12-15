package worker

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/riverqueue/river"
)

// SeedPortalWorker expands a SeedPortalArgs job into Page=1 CrawlPageArgs jobs for all keywords.
type SeedPortalWorker struct {
	river.WorkerDefaults[SeedPortalArgs]

	enqueuer PageEnqueuer
	keywords []string
	maxPages int
	logger   *slog.Logger
}

// NewSeedPortalWorker constructs a SeedPortalWorker.
func NewSeedPortalWorker(enqueuer PageEnqueuer, keywords []string, maxPages int, logger *slog.Logger) *SeedPortalWorker {
	if maxPages <= 0 {
		maxPages = 5
	}
	if logger == nil {
		logger = slog.Default()
	}
	copied := make([]string, len(keywords))
	copy(copied, keywords)
	return &SeedPortalWorker{
		enqueuer: enqueuer,
		keywords: copied,
		maxPages: maxPages,
		logger:   logger,
	}
}

func (w *SeedPortalWorker) Work(ctx context.Context, job *river.Job[SeedPortalArgs]) error {
	portal := job.Args.Portal
	if portal == "" {
		return river.JobCancel(fmt.Errorf("seed_portal requires non-empty portal"))
	}

	for _, kw := range w.keywords {
		if err := w.enqueuer.EnqueueCrawlPage(ctx, CrawlPageArgs{
			Portal:   portal,
			Keyword:  kw,
			Page:     1,
			MaxPages: w.maxPages,
		}); err != nil {
			return fmt.Errorf("enqueue seed crawl page (%s/%s): %w", portal, kw, err)
		}
	}

	w.logger.Info("seeded portal keywords", "portal", portal, "keywords", len(w.keywords))
	return nil
}
