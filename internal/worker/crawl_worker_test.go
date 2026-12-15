package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/mproyyan/job-aggregator/internal/connector"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/dedup"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

type stubConnector struct {
	name string
	fn   func(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error)
}

func (s *stubConnector) Name() string { return s.name }
func (s *stubConnector) FetchPage(ctx context.Context, q domain.SearchQuery) (domain.RawJobPage, error) {
	return s.fn(ctx, q)
}

type stubDedup struct {
	stats dedup.UpsertStats
	calls int
}

func (s *stubDedup) UpsertBatch(_ context.Context, jobs []domain.NormalizedJob) (dedup.UpsertStats, error) {
	s.calls++
	st := s.stats
	st.Total = len(jobs)
	return st, nil
}

type stubStore struct {
	existingCount int64
	runs          []sqlc.InsertCrawlRunParams
}

func (s *stubStore) CountRecentExistingSources(_ context.Context, _ sqlc.CountRecentExistingSourcesParams) (int64, error) {
	return s.existingCount, nil
}

func (s *stubStore) InsertCrawlRun(_ context.Context, arg sqlc.InsertCrawlRunParams) (int64, error) {
	s.runs = append(s.runs, arg)
	return int64(len(s.runs)), nil
}

type stubEnqueuer struct {
	enqueued []CrawlPageArgs
}

func (s *stubEnqueuer) EnqueueCrawlPage(_ context.Context, args CrawlPageArgs) error {
	s.enqueued = append(s.enqueued, args)
	return nil
}

func newTestJob(args CrawlPageArgs) *river.Job[CrawlPageArgs] {
	return &river.Job[CrawlPageArgs]{
		JobRow: &rivertype.JobRow{ID: 1},
		Args:   args,
	}
}

func TestCrawlPageWorkerPaginationAndWatermark(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	rawJobs := []domain.RawJob{
		{Source: domain.PortalDealls, SourceJobID: "1", Title: "Go Dev", CompanyName: "Acme"},
		{Source: domain.PortalDealls, SourceJobID: "2", Title: "BE Dev", CompanyName: "Beta"},
		{Source: domain.PortalDealls, SourceJobID: "3", Title: "FE Dev", CompanyName: "Gamma"},
		{Source: domain.PortalDealls, SourceJobID: "4", Title: "QA Eng", CompanyName: "Delta"},
		{Source: domain.PortalDealls, SourceJobID: "5", Title: "SRE", CompanyName: "Epsilon"},
	}

	t.Run("enqueues page+1 when overlap below threshold", func(t *testing.T) {
		store := &stubStore{existingCount: 1} // 20% < 80%
		ded := &stubDedup{stats: dedup.UpsertStats{Inserted: 4, Updated: 1}}
		enq := &stubEnqueuer{}
		conn := &stubConnector{
			name: domain.PortalDealls,
			fn: func(context.Context, domain.SearchQuery) (domain.RawJobPage, error) {
				return domain.RawJobPage{Jobs: rawJobs, HasMore: true, NextPage: 2, Tier: 1}, nil
			},
		}

		w := NewCrawlPageWorker(
			map[string]connector.Connector{domain.PortalDealls: conn},
			ded, store, enq, logger,
			CrawlWorkerConfig{MaxPages: 5, WatermarkThreshold: 0.80},
		)
		err := w.Work(context.Background(), newTestJob(CrawlPageArgs{
			Portal: domain.PortalDealls, Keyword: "golang", Page: 1, MaxPages: 5,
		}))
		if err != nil {
			t.Fatalf("Work() error = %v", err)
		}
		if len(enq.enqueued) != 1 || enq.enqueued[0].Page != 2 {
			t.Fatalf("expected page 2 enqueued, got %+v", enq.enqueued)
		}
		if len(store.runs) != 1 || store.runs[0].Status != "ok" {
			t.Fatalf("expected ok crawl_run, got %+v", store.runs)
		}
	})

	t.Run("stops pagination when watermark >= 80%", func(t *testing.T) {
		store := &stubStore{existingCount: 4} // 80% >= 80%
		ded := &stubDedup{stats: dedup.UpsertStats{Updated: 5}}
		enq := &stubEnqueuer{}
		conn := &stubConnector{
			name: domain.PortalDealls,
			fn: func(context.Context, domain.SearchQuery) (domain.RawJobPage, error) {
				return domain.RawJobPage{Jobs: rawJobs, HasMore: true, NextPage: 2, Tier: 1}, nil
			},
		}

		w := NewCrawlPageWorker(
			map[string]connector.Connector{domain.PortalDealls: conn},
			ded, store, enq, logger,
			CrawlWorkerConfig{MaxPages: 5, WatermarkThreshold: 0.80},
		)
		err := w.Work(context.Background(), newTestJob(CrawlPageArgs{
			Portal: domain.PortalDealls, Keyword: "golang", Page: 1, MaxPages: 5,
		}))
		if err != nil {
			t.Fatalf("Work() error = %v", err)
		}
		if len(enq.enqueued) != 0 {
			t.Fatalf("expected pagination to stop at watermark, got %+v", enq.enqueued)
		}
	})
}

func TestCrawlPageWorkerErrorHandling(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("RateLimitError returns JobSnooze and logs rate run", func(t *testing.T) {
		store := &stubStore{}
		conn := &stubConnector{
			name: domain.PortalGlints,
			fn: func(context.Context, domain.SearchQuery) (domain.RawJobPage, error) {
				return domain.RawJobPage{}, &connector.RateLimitError{
					Portal:     domain.PortalGlints,
					RetryAfter: 90 * time.Second,
					Reason:     "http 429",
				}
			},
		}

		w := NewCrawlPageWorker(
			map[string]connector.Connector{domain.PortalGlints: conn},
			&stubDedup{}, store, &stubEnqueuer{}, logger, CrawlWorkerConfig{},
		)
		err := w.Work(context.Background(), newTestJob(CrawlPageArgs{Portal: domain.PortalGlints, Keyword: "go", Page: 1}))
		var snooze *river.JobSnoozeError
		if !errors.As(err, &snooze) {
			t.Fatalf("expected JobSnoozeError, got %v", err)
		}
		if snooze.Duration != 90*time.Second {
			t.Errorf("snooze duration = %s, want 90s", snooze.Duration)
		}
		if len(store.runs) != 1 || store.runs[0].Status != "rate" {
			t.Errorf("expected rate crawl_run, got %+v", store.runs)
		}
	})

	t.Run("DriftError returns JobCancel and logs drift run", func(t *testing.T) {
		store := &stubStore{}
		conn := &stubConnector{
			name: domain.PortalKalibrr,
			fn: func(context.Context, domain.SearchQuery) (domain.RawJobPage, error) {
				return domain.RawJobPage{}, &connector.DriftError{
					Portal: domain.PortalKalibrr,
					Reason: "missing __NEXT_DATA__",
				}
			},
		}

		w := NewCrawlPageWorker(
			map[string]connector.Connector{domain.PortalKalibrr: conn},
			&stubDedup{}, store, &stubEnqueuer{}, logger, CrawlWorkerConfig{},
		)
		err := w.Work(context.Background(), newTestJob(CrawlPageArgs{Portal: domain.PortalKalibrr, Keyword: "go", Page: 1}))
		var cancel *river.JobCancelError
		if !errors.As(err, &cancel) {
			t.Fatalf("expected JobCancelError, got %v", err)
		}
		if len(store.runs) != 1 || store.runs[0].Status != "drift" {
			t.Errorf("expected drift crawl_run, got %+v", store.runs)
		}
	})
}
