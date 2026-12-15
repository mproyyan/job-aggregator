package api

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"

	"github.com/mproyyan/job-aggregator/internal/connector/sidecar"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
)

// JobStore abstracts database queries required by the REST API.
type JobStore interface {
	SearchCanonicalJobs(ctx context.Context, arg sqlc.SearchCanonicalJobsParams) ([]sqlc.SearchCanonicalJobsRow, error)
	CountCanonicalJobs(ctx context.Context, arg sqlc.CountCanonicalJobsParams) (int64, error)
	GetCanonicalJobByID(ctx context.Context, id uuid.UUID) (sqlc.GetCanonicalJobByIDRow, error)
	ListJobSourcesByCanonicalID(ctx context.Context, canonicalJobID uuid.UUID) ([]sqlc.ListJobSourcesByCanonicalIDRow, error)
	ListJobSourcesByCanonicalIDs(ctx context.Context, canonicalIds []uuid.UUID) ([]sqlc.ListJobSourcesByCanonicalIDsRow, error)
	GetCrawlerHealthSummary(ctx context.Context) ([]sqlc.GetCrawlerHealthSummaryRow, error)
}

// DBPinger verifies database connectivity.
type DBPinger interface {
	Ping(ctx context.Context) error
}

// SidecarHealthChecker queries the api-anything sidecar health endpoint.
type SidecarHealthChecker interface {
	Health(ctx context.Context) (sidecar.HealthResponse, error)
}

// SeedTrigger enqueues on-demand portal crawl seeds.
type SeedTrigger interface {
	TriggerSeed(ctx context.Context, portal string) error
}

// Server bundles Echo and its dependencies.
type Server struct {
	Echo    *echo.Echo
	store   JobStore
	pinger  DBPinger
	sidecar SidecarHealthChecker
	seeder  SeedTrigger
	logger  *slog.Logger
}

// NewServer constructs a configured Echo v4 Server with all Phase 1 routes registered.
func NewServer(
	store JobStore,
	pinger DBPinger,
	sidecarClient SidecarHealthChecker,
	seeder SeedTrigger,
	logger *slog.Logger,
) *Server {
	if logger == nil {
		logger = slog.Default()
	}

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(middleware.CORS())
	e.Use(slogRequestMiddleware(logger))

	s := &Server{
		Echo:    e,
		store:   store,
		pinger:  pinger,
		sidecar: sidecarClient,
		seeder:  seeder,
		logger:  logger,
	}

	e.GET("/healthz", s.handleHealthz)
	e.GET("/openapi.yaml", s.handleOpenAPISpec)
	e.GET("/api/jobs", s.handleListJobs)
	e.GET("/api/jobs/:id", s.handleGetJob)
	e.GET("/api/health/crawlers", s.handleCrawlerHealth)
	e.POST("/api/crawls/trigger", s.handleTriggerCrawl)

	return s
}

// NewHTTPServer wraps Echo in an http.Server with explicit read/write/idle timeouts.
func (s *Server) NewHTTPServer(addr string) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           s.Echo,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func slogRequestMiddleware(logger *slog.Logger) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			err := next(c)
			if err != nil {
				c.Error(err)
			}
			req := c.Request()
			res := c.Response()
			logger.Info("http request",
				"request_id", res.Header().Get(echo.HeaderXRequestID),
				"method", req.Method,
				"path", c.Path(),
				"status", res.Status,
				"latency_ms", time.Since(start).Milliseconds(),
			)
			return nil
		}
	}
}
