package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/mproyyan/job-aggregator/internal/connector/sidecar"
	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

type mockJobStore struct {
	searchParams sqlc.SearchCanonicalJobsParams
	searchRows   []sqlc.SearchCanonicalJobsRow
	totalCount   int64
	jobRow       sqlc.GetCanonicalJobByIDRow
	jobErr       error
	sources      []sqlc.ListJobSourcesByCanonicalIDRow
	batchSources []sqlc.ListJobSourcesByCanonicalIDsRow
	healthRows   []sqlc.GetCrawlerHealthSummaryRow
}

func (m *mockJobStore) SearchCanonicalJobs(_ context.Context, arg sqlc.SearchCanonicalJobsParams) ([]sqlc.SearchCanonicalJobsRow, error) {
	m.searchParams = arg
	return m.searchRows, nil
}

func (m *mockJobStore) CountCanonicalJobs(_ context.Context, _ sqlc.CountCanonicalJobsParams) (int64, error) {
	return m.totalCount, nil
}

func (m *mockJobStore) GetCanonicalJobByID(_ context.Context, _ uuid.UUID) (sqlc.GetCanonicalJobByIDRow, error) {
	if m.jobErr != nil {
		return sqlc.GetCanonicalJobByIDRow{}, m.jobErr
	}
	return m.jobRow, nil
}

func (m *mockJobStore) ListJobSourcesByCanonicalID(_ context.Context, _ uuid.UUID) ([]sqlc.ListJobSourcesByCanonicalIDRow, error) {
	return m.sources, nil
}

func (m *mockJobStore) ListJobSourcesByCanonicalIDs(_ context.Context, _ []uuid.UUID) ([]sqlc.ListJobSourcesByCanonicalIDsRow, error) {
	return m.batchSources, nil
}

func (m *mockJobStore) GetCrawlerHealthSummary(_ context.Context) ([]sqlc.GetCrawlerHealthSummaryRow, error) {
	return m.healthRows, nil
}

type mockPinger struct{ err error }

func (p mockPinger) Ping(context.Context) error { return p.err }

type mockSidecarHealth struct {
	res sidecar.HealthResponse
	err error
}

func (m mockSidecarHealth) Health(context.Context) (sidecar.HealthResponse, error) {
	return m.res, m.err
}

type mockSeeder struct {
	portals []string
}

func (m *mockSeeder) TriggerSeed(_ context.Context, portal string) error {
	m.portals = append(m.portals, portal)
	return nil
}

func TestHandleListJobsAndValidation(t *testing.T) {
	jobID := uuid.New()
	now := time.Now().UTC()
	store := &mockJobStore{
		totalCount: 1,
		searchRows: []sqlc.SearchCanonicalJobsRow{
			{
				ID:             jobID,
				Title:          "Backend Engineer",
				CompanyName:    "Acme",
				City:           pgtype.Text{String: "Jakarta Selatan", Valid: true},
				Country:        "Indonesia",
				WorkMode:       domain.WorkModeHybrid,
				EmploymentType: domain.EmploymentFullTime,
				SalaryMin:      pgtype.Int8{Int64: 12000000, Valid: true},
				SalaryCurrency: "IDR",
				Skills:         []string{"Go"},
				CreatedAt:      now,
				UpdatedAt:      now,
				IsActive:       true,
			},
		},
		batchSources: []sqlc.ListJobSourcesByCanonicalIDsRow{
			{
				ID:             uuid.New(),
				CanonicalJobID: jobID,
				Source:         domain.PortalDealls,
				SourceJobID:    "dealls-123",
				ApplyUrl:       "https://dealls.com/loker/1",
				IsActive:       true,
				FirstSeenAt:    now,
				LastSeenAt:     now,
			},
		},
	}

	srv := NewServer(store, mockPinger{}, mockSidecarHealth{res: sidecar.HealthResponse{Ok: true, Version: "0.7.0"}}, &mockSeeder{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	req := httptest.NewRequest(http.MethodGet, "/api/jobs?q=golang&city=South+Jakarta&work_mode=hybrid&min_salary=10000000&days=7&page=2&limit=10", nil)
	rec := httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.searchParams.City.String != "jakarta selatan" {
		t.Errorf("city normalized = %q, want jakarta selatan", store.searchParams.City.String)
	}
	if store.searchParams.PageOffset != 10 || store.searchParams.PageLimit != 10 {
		t.Errorf("pagination = (%d, %d), want (10, 10)", store.searchParams.PageOffset, store.searchParams.PageLimit)
	}

	var resp listJobsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Data) != 1 || len(resp.Data[0].Sources) != 1 || resp.Meta.Total != 1 {
		t.Errorf("unexpected response: %+v", resp)
	}
	src := resp.Data[0].Sources[0]
	if src.ID == uuid.Nil || src.SourceJobID != "dealls-123" || src.FirstSeenAt.IsZero() {
		t.Errorf("expected full JobSourceLink fields, got %+v", src)
	}

	badReq := httptest.NewRequest(http.MethodGet, "/api/jobs?min_salary=abc", nil)
	badRec := httptest.NewRecorder()
	srv.Echo.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Errorf("invalid min_salary status = %d, want 400", badRec.Code)
	}
}

func TestHandleGetJobHealthAndTrigger(t *testing.T) {
	jobID := uuid.New()
	now := time.Now().UTC()
	store := &mockJobStore{
		jobRow: sqlc.GetCanonicalJobByIDRow{
			ID: jobID, Title: "Go Dev", CompanyName: "Beta", Country: "Indonesia",
			WorkMode: domain.WorkModeRemote, EmploymentType: domain.EmploymentFullTime,
			SalaryCurrency: "IDR", Skills: []string{"Go"}, CreatedAt: now, UpdatedAt: now, IsActive: true,
		},
		sources: []sqlc.ListJobSourcesByCanonicalIDRow{
			{ID: uuid.New(), CanonicalJobID: jobID, Source: domain.PortalKalibrr, SourceJobID: "42", ApplyUrl: "https://kalibrr.com/42", IsActive: true, FirstSeenAt: now, LastSeenAt: now},
		},
		healthRows: []sqlc.GetCrawlerHealthSummaryRow{
			{Portal: domain.PortalDealls, TotalRuns24h: 4, OkRuns24h: 3, LastStatus: "ok", LastTier: 1, LastDurationMs: 250, LastRunAt: now},
		},
	}
	seeder := &mockSeeder{}
	srv := NewServer(store, mockPinger{}, mockSidecarHealth{res: sidecar.HealthResponse{Ok: true, Version: "0.7.0"}}, seeder, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Invalid UUID -> 400
	rec := httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/jobs/not-a-uuid", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad uuid status = %d, want 400", rec.Code)
	}

	// Valid UUID -> 200
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/jobs/"+jobID.String(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("get job status = %d, want 200", rec.Code)
	}

	// Not found -> 404
	store.jobErr = pgx.ErrNoRows
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/jobs/"+jobID.String(), nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("not found status = %d, want 404", rec.Code)
	}

	// Health crawlers -> 200 with all 4 portals
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health/crawlers", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("crawler health status = %d, want 200", rec.Code)
	}
	var hr crawlerHealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
		t.Fatalf("decode crawler health: %v", err)
	}
	if !hr.Sidecar.Ok || len(hr.Portals) != 4 || hr.Portals[0].SuccessRate24h != 75 {
		t.Errorf("unexpected crawler health: %+v", hr)
	}

	// Trigger all portals -> 202
	req := httptest.NewRequest(http.MethodPost, "/api/crawls/trigger", strings.NewReader(`{"portal":"all"}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted || !slices.Equal(seeder.portals, domain.AllPortals) {
		t.Errorf("trigger crawl got (%d, %v)", rec.Code, seeder.portals)
	}

	// Healthz when DB down -> 503
	downSrv := NewServer(store, mockPinger{err: errors.New("conn refused")}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec = httptest.NewRecorder()
	downSrv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("healthz down status = %d, want 503", rec.Code)
	}

	// OpenAPI YAML spec -> 200
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("openapi.yaml status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/yaml") {
		t.Errorf("openapi.yaml Content-Type = %q, want application/yaml", rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "openapi: 3.0.3") {
		t.Errorf("expected openapi: 3.0.3 in /openapi.yaml body")
	}
}

func TestTriggerCrawlAPIKeyAndCORS(t *testing.T) {
	seeder := &mockSeeder{}
	srv := NewServer(
		&mockJobStore{},
		mockPinger{},
		nil,
		seeder,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithAllowedOrigins([]string{"https://loker.example.com"}),
		WithCrawlTriggerAPIKey("secret-trigger-key"),
	)

	// Missing API key -> 401
	req := httptest.NewRequest(http.MethodPost, "/api/crawls/trigger", strings.NewReader(`{"portal":"dealls"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d, want 401", rec.Code)
	}

	// Wrong API key -> 401
	req = httptest.NewRequest(http.MethodPost, "/api/crawls/trigger", strings.NewReader(`{"portal":"dealls"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "wrong-key")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong key status = %d, want 401", rec.Code)
	}

	// Valid X-API-Key -> 202
	req = httptest.NewRequest(http.MethodPost, "/api/crawls/trigger", strings.NewReader(`{"portal":"dealls"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "secret-trigger-key")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid X-API-Key status = %d, want 202: %s", rec.Code, rec.Body.String())
	}

	// Valid Authorization: Bearer -> 202
	req = httptest.NewRequest(http.MethodPost, "/api/crawls/trigger", strings.NewReader(`{"portal":"kalibrr"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-trigger-key")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("valid Bearer status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	if !slices.Equal(seeder.portals, []string{domain.PortalDealls, domain.PortalKalibrr}) {
		t.Errorf("seeded portals = %v, want [dealls kalibrr]", seeder.portals)
	}

	// Public GET routes still work without API key and emit CORS header for allowed origin
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Origin", "https://loker.example.com")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://loker.example.com" {
		t.Errorf("Access-Control-Allow-Origin = %q, want https://loker.example.com", got)
	}

	// Disallowed origin does not receive Access-Control-Allow-Origin
	req = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	rec = httptest.NewRecorder()
	srv.Echo.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("unexpected Access-Control-Allow-Origin for disallowed origin: %q", got)
	}
}
