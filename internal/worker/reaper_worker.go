package worker

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/riverqueue/river"
)

// ReaperStore defines the database maintenance calls needed by StalenessReaperWorker.
type ReaperStore interface {
	DeactivateStaleJobSources(ctx context.Context, staleHours int32) (int64, error)
	ArchiveOrphanedCanonicalJobs(ctx context.Context) (int64, error)
}

// StalenessReaperWorker deactivates unseen/expired sources and archives orphaned canonical jobs.
type StalenessReaperWorker struct {
	river.WorkerDefaults[StalenessReaperArgs]

	store      ReaperStore
	staleHours int32
	logger     *slog.Logger
}

// NewStalenessReaperWorker constructs a StalenessReaperWorker.
func NewStalenessReaperWorker(store ReaperStore, staleHours int, logger *slog.Logger) *StalenessReaperWorker {
	if staleHours <= 0 {
		staleHours = 72
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &StalenessReaperWorker{
		store:      store,
		staleHours: int32(staleHours),
		logger:     logger,
	}
}

func (w *StalenessReaperWorker) Work(ctx context.Context, _ *river.Job[StalenessReaperArgs]) error {
	deactivatedSources, err := w.store.DeactivateStaleJobSources(ctx, w.staleHours)
	if err != nil {
		return fmt.Errorf("deactivate stale job sources: %w", err)
	}

	archivedJobs, err := w.store.ArchiveOrphanedCanonicalJobs(ctx)
	if err != nil {
		return fmt.Errorf("archive orphaned canonical jobs: %w", err)
	}

	w.logger.Info("staleness reaper completed",
		"stale_hours", w.staleHours,
		"deactivated_sources", deactivatedSources,
		"archived_canonical_jobs", archivedJobs,
	)
	return nil
}
