package api

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/labstack/echo/v4"

	apispec "github.com/mproyyan/job-aggregator/api"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/domain"
	"github.com/mproyyan/job-aggregator/internal/normalizer"
)

const (
	defaultPage  = 1
	defaultLimit = 20
	maxLimit     = 100
)

type paginationMeta struct {
	Page       int   `json:"page"`
	Limit      int   `json:"limit"`
	Total      int64 `json:"total"`
	TotalPages int   `json:"total_pages"`
}

type listJobsResponse struct {
	Data []domain.CanonicalJob `json:"data"`
	Meta paginationMeta        `json:"meta"`
}

type sidecarStatus struct {
	Ok      bool   `json:"ok"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

type crawlerHealthResponse struct {
	Sidecar sidecarStatus          `json:"sidecar"`
	Portals []domain.CrawlerHealth `json:"portals"`
}

type triggerCrawlRequest struct {
	Portal string `json:"portal"`
}

func (s *Server) handleHealthz(c echo.Context) error {
	ctx, cancel := context.WithTimeout(c.Request().Context(), 3*time.Second)
	defer cancel()

	if s.pinger != nil {
		if err := s.pinger.Ping(ctx); err != nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]string{
				"status": "error",
				"error":  "database unavailable",
			})
		}
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleOpenAPISpec(c echo.Context) error {
	return c.Blob(http.StatusOK, "application/yaml; charset=utf-8", apispec.OpenAPISpec)
}

func (s *Server) handleListJobs(c echo.Context) error {
	q := strings.TrimSpace(c.QueryParam("q"))

	cityRaw := strings.TrimSpace(c.QueryParam("city"))
	cityFilter := ""
	if cityRaw != "" {
		_, normCity := normalizer.NormalizeCity(cityRaw)
		if normCity != "" {
			cityFilter = normCity
		} else {
			cityFilter = strings.ToLower(cityRaw)
		}
	}

	workMode := strings.TrimSpace(strings.ToLower(c.QueryParam("work_mode")))
	if workMode != "" && !slices.Contains([]string{domain.WorkModeRemote, domain.WorkModeHybrid, domain.WorkModeOnsite, domain.WorkModeUnknown}, workMode) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid work_mode: expected remote, hybrid, onsite, or unknown")
	}

	empType := strings.TrimSpace(strings.ToLower(c.QueryParam("employment_type")))
	if empType != "" && !slices.Contains([]string{
		domain.EmploymentFullTime, domain.EmploymentPartTime, domain.EmploymentContract,
		domain.EmploymentInternship, domain.EmploymentFreelance, domain.EmploymentUnknown,
	}, empType) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid employment_type")
	}

	source := strings.TrimSpace(strings.ToLower(c.QueryParam("source")))
	if source != "" && !slices.Contains(domain.AllPortals, source) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid source: expected dealls, kalibrr, glints, or jobstreet")
	}

	var minSalary pgtype.Int8
	if rawSal := strings.TrimSpace(c.QueryParam("min_salary")); rawSal != "" {
		val, err := strconv.ParseInt(rawSal, 10, 64)
		if err != nil || val < 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid min_salary: must be a non-negative integer")
		}
		minSalary = pgtype.Int8{Int64: val, Valid: true}
	}

	var days pgtype.Int4
	if rawDays := strings.TrimSpace(c.QueryParam("days")); rawDays != "" {
		val, err := strconv.Atoi(rawDays)
		if err != nil || val < 1 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid days: must be >= 1")
		}
		days = pgtype.Int4{Int32: int32(val), Valid: true}
	}

	page := defaultPage
	if rawPage := strings.TrimSpace(c.QueryParam("page")); rawPage != "" {
		val, err := strconv.Atoi(rawPage)
		if err != nil || val < 1 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid page: must be >= 1")
		}
		page = val
	}

	limit := defaultLimit
	if rawLimit := strings.TrimSpace(c.QueryParam("limit")); rawLimit != "" {
		val, err := strconv.Atoi(rawLimit)
		if err != nil || val < 1 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid limit: must be >= 1")
		}
		if val > maxLimit {
			val = maxLimit
		}
		limit = val
	}

	offset := (page - 1) * limit
	ctx := c.Request().Context()

	total, err := s.store.CountCanonicalJobs(ctx, sqlc.CountCanonicalJobsParams{
		Q:              nullableText(q),
		City:           nullableText(cityFilter),
		WorkMode:       nullableText(workMode),
		EmploymentType: nullableText(empType),
		MinSalary:      minSalary,
		Source:         nullableText(source),
		Days:           days,
	})
	if err != nil {
		s.logger.Error("count canonical jobs failed", "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to count jobs")
	}

	rows, err := s.store.SearchCanonicalJobs(ctx, sqlc.SearchCanonicalJobsParams{
		Q:              nullableText(q),
		City:           nullableText(cityFilter),
		WorkMode:       nullableText(workMode),
		EmploymentType: nullableText(empType),
		MinSalary:      minSalary,
		Source:         nullableText(source),
		Days:           days,
		PageOffset:     int32(offset),
		PageLimit:      int32(limit),
	})
	if err != nil {
		s.logger.Error("search canonical jobs failed", "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to search jobs")
	}

	sourcesByJob := make(map[uuid.UUID][]domain.JobSourceLink, len(rows))
	if len(rows) > 0 {
		ids := make([]uuid.UUID, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		sourceRows, err := s.store.ListJobSourcesByCanonicalIDs(ctx, ids)
		if err != nil {
			s.logger.Error("batch fetch job sources failed", "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "failed to load job sources")
		}
		for _, sr := range sourceRows {
			sourcesByJob[sr.CanonicalJobID] = append(sourcesByJob[sr.CanonicalJobID], domain.JobSourceLink{
				ID:                 sr.ID,
				CanonicalJobID:     sr.CanonicalJobID,
				Source:             sr.Source,
				SourceJobID:        sr.SourceJobID,
				ApplyURL:           sr.ApplyUrl,
				IsActive:           sr.IsActive,
				FirstSeenAt:        sr.FirstSeenAt,
				LastSeenAt:         sr.LastSeenAt,
				ApplicationEndDate: sr.ApplicationEndDate,
			})
		}
	}

	out := make([]domain.CanonicalJob, 0, len(rows))
	for _, r := range rows {
		sources := sourcesByJob[r.ID]
		if sources == nil {
			sources = []domain.JobSourceLink{}
		}
		skills := r.Skills
		if skills == nil {
			skills = []string{}
		}
		out = append(out, domain.CanonicalJob{
			ID:                 r.ID,
			Title:              r.Title,
			CompanyName:        r.CompanyName,
			CompanyLogoURL:     r.CompanyLogoUrl.String,
			City:               r.City.String,
			Country:            r.Country,
			WorkMode:           r.WorkMode,
			EmploymentType:     r.EmploymentType,
			SalaryMin:          nullableInt64Ptr(r.SalaryMin),
			SalaryMax:          nullableInt64Ptr(r.SalaryMax),
			SalaryCurrency:     r.SalaryCurrency,
			Description:        truncateSnippet(r.Description, 400),
			Skills:             skills,
			PublishedAt:        r.PublishedAt,
			ApplicationEndDate: r.ApplicationEndDate,
			IsActive:           r.IsActive,
			CreatedAt:          r.CreatedAt,
			UpdatedAt:          r.UpdatedAt,
			Sources:            sources,
		})
	}

	totalPages := 0
	if total > 0 {
		totalPages = int(math.Ceil(float64(total) / float64(limit)))
	}

	return c.JSON(http.StatusOK, listJobsResponse{
		Data: out,
		Meta: paginationMeta{
			Page:       page,
			Limit:      limit,
			Total:      total,
			TotalPages: totalPages,
		},
	})
}

func (s *Server) handleGetJob(c echo.Context) error {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid job id")
	}

	ctx := c.Request().Context()
	row, err := s.store.GetCanonicalJobByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows) {
			return echo.NewHTTPError(http.StatusNotFound, "job not found")
		}
		s.logger.Error("get canonical job failed", "id", id, "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to load job")
	}

	sourceRows, err := s.store.ListJobSourcesByCanonicalID(ctx, id)
	if err != nil {
		s.logger.Error("list job sources failed", "id", id, "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to load job sources")
	}

	sources := make([]domain.JobSourceLink, 0, len(sourceRows))
	for _, sr := range sourceRows {
		sources = append(sources, domain.JobSourceLink{
			ID:                 sr.ID,
			CanonicalJobID:     sr.CanonicalJobID,
			Source:             sr.Source,
			SourceJobID:        sr.SourceJobID,
			ApplyURL:           sr.ApplyUrl,
			IsActive:           sr.IsActive,
			FirstSeenAt:        sr.FirstSeenAt,
			LastSeenAt:         sr.LastSeenAt,
			ApplicationEndDate: sr.ApplicationEndDate,
		})
	}

	skills := row.Skills
	if skills == nil {
		skills = []string{}
	}

	return c.JSON(http.StatusOK, domain.CanonicalJob{
		ID:                 row.ID,
		Title:              row.Title,
		CompanyName:        row.CompanyName,
		CompanyLogoURL:     row.CompanyLogoUrl.String,
		City:               row.City.String,
		Country:            row.Country,
		WorkMode:           row.WorkMode,
		EmploymentType:     row.EmploymentType,
		SalaryMin:          nullableInt64Ptr(row.SalaryMin),
		SalaryMax:          nullableInt64Ptr(row.SalaryMax),
		SalaryCurrency:     row.SalaryCurrency,
		Description:        row.Description,
		Skills:             skills,
		PublishedAt:        row.PublishedAt,
		ApplicationEndDate: row.ApplicationEndDate,
		IsActive:           row.IsActive,
		CreatedAt:          row.CreatedAt,
		UpdatedAt:          row.UpdatedAt,
		Sources:            sources,
	})
}

func (s *Server) handleCrawlerHealth(c echo.Context) error {
	ctx := c.Request().Context()
	rows, err := s.store.GetCrawlerHealthSummary(ctx)
	if err != nil {
		s.logger.Error("get crawler health failed", "error", err)
		return echo.NewHTTPError(http.StatusInternalServerError, "failed to query crawler health")
	}

	byPortal := make(map[string]sqlc.GetCrawlerHealthSummaryRow, len(rows))
	for _, r := range rows {
		byPortal[r.Portal] = r
	}

	portals := make([]domain.CrawlerHealth, 0, len(domain.AllPortals))
	for _, p := range domain.AllPortals {
		r, ok := byPortal[p]
		if !ok {
			portals = append(portals, domain.CrawlerHealth{
				Portal:     p,
				LastStatus: "never",
			})
			continue
		}
		var successRate float64
		if r.TotalRuns24h > 0 {
			successRate = math.Round((float64(r.OkRuns24h)/float64(r.TotalRuns24h))*10000) / 100
		}
		lastRunAt := r.LastRunAt
		portals = append(portals, domain.CrawlerHealth{
			Portal:           p,
			TotalRuns24h:     r.TotalRuns24h,
			OkRuns24h:        r.OkRuns24h,
			SuccessRate24h:   successRate,
			LastStatus:       r.LastStatus,
			LastTier:         r.LastTier,
			HealCount24h:     r.HealCount24h,
			DriftCount24h:    r.DriftCount24h,
			RateLimitCount24: r.RateLimitCount24h,
			LastDurationMs:   r.LastDurationMs,
			LastRunAt:        &lastRunAt,
		})
	}

	scStatus := sidecarStatus{Ok: false, Error: "not configured"}
	if s.sidecar != nil {
		scCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		hr, err := s.sidecar.Health(scCtx)
		if err != nil {
			scStatus = sidecarStatus{Ok: false, Error: err.Error()}
		} else {
			scStatus = sidecarStatus{Ok: hr.Ok, Version: hr.Version}
		}
	}

	return c.JSON(http.StatusOK, crawlerHealthResponse{
		Sidecar: scStatus,
		Portals: portals,
	})
}

func (s *Server) handleTriggerCrawl(c echo.Context) error {
	if s.seeder == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable, "crawl scheduler unavailable")
	}

	var req triggerCrawlRequest
	if err := c.Bind(&req); err != nil && !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid JSON payload")
	}

	target := strings.TrimSpace(strings.ToLower(req.Portal))
	if target == "" {
		target = "all"
	}

	var portals []string
	if target == "all" {
		portals = domain.AllPortals
	} else if slices.Contains(domain.AllPortals, target) {
		portals = []string{target}
	} else {
		return echo.NewHTTPError(http.StatusBadRequest, "invalid portal: expected dealls, kalibrr, glints, jobstreet, or all")
	}

	ctx := c.Request().Context()
	for _, p := range portals {
		if err := s.seeder.TriggerSeed(ctx, p); err != nil {
			s.logger.Error("trigger seed failed", "portal", p, "error", err)
			return echo.NewHTTPError(http.StatusInternalServerError, "failed to enqueue crawl seed")
		}
	}

	return c.JSON(http.StatusAccepted, map[string]any{
		"status":  "queued",
		"portals": portals,
	})
}

func nullableText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{Valid: false}
	}
	return pgtype.Text{String: s, Valid: true}
}

func nullableInt64Ptr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	out := v.Int64
	return &out
}

func truncateSnippet(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}
