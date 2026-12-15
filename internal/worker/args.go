package worker

import (
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

const QueueMaintenance = "maintenance"

// CrawlPageArgs schedules crawling a single search page for a portal and keyword.
type CrawlPageArgs struct {
	Portal   string `json:"portal"`
	Keyword  string `json:"keyword"`
	Page     int    `json:"page"`
	Cursor   string `json:"cursor,omitempty"`
	MaxPages int    `json:"max_pages"`
}

func (CrawlPageArgs) Kind() string {
	return "crawl_page"
}

func (a CrawlPageArgs) InsertOpts() river.InsertOpts {
	queue := a.Portal
	if queue == "" {
		queue = QueueMaintenance
	}
	return river.InsertOpts{
		Queue:       queue,
		MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{
			ByArgs:  true,
			ByQueue: true,
			ByState: activeUniqueStates(),
		},
	}
}

// SeedPortalArgs fans out Page=1 CrawlPageArgs jobs for all configured keywords of a portal.
type SeedPortalArgs struct {
	Portal string `json:"portal"`
}

func (SeedPortalArgs) Kind() string {
	return "seed_portal"
}

func (SeedPortalArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       QueueMaintenance,
		MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{
			ByArgs:  true,
			ByState: activeUniqueStates(),
		},
	}
}

// StalenessReaperArgs marks stale job_sources inactive and archives orphaned canonical_jobs.
type StalenessReaperArgs struct{}

func (StalenessReaperArgs) Kind() string {
	return "staleness_reaper"
}

func (StalenessReaperArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{
		Queue:       QueueMaintenance,
		MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{
			ByState: activeUniqueStates(),
		},
	}
}

func activeUniqueStates() []rivertype.JobState {
	return []rivertype.JobState{
		rivertype.JobStateAvailable,
		rivertype.JobStatePending,
		rivertype.JobStateRunning,
		rivertype.JobStateRetryable,
		rivertype.JobStateScheduled,
	}
}

// ClampCooldown constrains snooze durations to [30s, 30m].
func ClampCooldown(d time.Duration) time.Duration {
	if d < 30*time.Second {
		return 30 * time.Second
	}
	if d > 30*time.Minute {
		return 30 * time.Minute
	}
	return d
}
