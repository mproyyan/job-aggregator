package api

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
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

// ServerOption customizes optional Server behavior.
type ServerOption func(*serverConfig)

type serverConfig struct {
	allowedOrigins     []string
	crawlTriggerAPIKey string
}

// WithAllowedOrigins restricts CORS Allow-Origin headers to the specified origins.
// When empty, wildcard "*" is allowed.
func WithAllowedOrigins(origins []string) ServerOption {
	return func(c *serverConfig) {
		c.allowedOrigins = origins
	}
}

// WithCrawlTriggerAPIKey protects POST /api/crawls/trigger with a shared API key
// supplied via the X-API-Key header or Authorization: Bearer <key>.
func WithCrawlTriggerAPIKey(apiKey string) ServerOption {
	return func(c *serverConfig) {
		c.crawlTriggerAPIKey = strings.TrimSpace(apiKey)
	}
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
	opts ...ServerOption,
) *Server {
	if logger == nil {
		logger = slog.Default()
	}

	var sc serverConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&sc)
		}
	}

	allowOrigins := sc.allowedOrigins
	if len(allowOrigins) == 0 {
		allowOrigins = []string{"*"}
	}

	e := echo.New()
	e.HideBanner = true
	e.HidePort = true

	e.Use(middleware.Recover())
	e.Use(middleware.RequestID())
	e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins: allowOrigins,
		AllowMethods: []string{http.MethodGet, http.MethodPost, http.MethodOptions},
		AllowHeaders: []string{echo.HeaderOrigin, echo.HeaderContentType, echo.HeaderAccept, echo.HeaderAuthorization, "X-API-Key"},
	}))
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
	e.POST("/api/crawls/trigger", s.handleTriggerCrawl, requireAPIKeyMiddleware(sc.crawlTriggerAPIKey))

	return s
}

func requireAPIKeyMiddleware(expectedKey string) echo.MiddlewareFunc {
	if expectedKey == "" {
		return func(next echo.HandlerFunc) echo.HandlerFunc {
			return next
		}
	}

	expectedBytes := []byte(expectedKey)
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			provided := strings.TrimSpace(c.Request().Header.Get("X-API-Key"))
			if provided == "" {
				auth := strings.TrimSpace(c.Request().Header.Get(echo.HeaderAuthorization))
				if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
					provided = strings.TrimSpace(auth[7:])
				}
			}

			if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), expectedBytes) != 1 {
				return echo.NewHTTPError(http.StatusUnauthorized, "missing or invalid api key")
			}
			return next(c)
		}
	}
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
