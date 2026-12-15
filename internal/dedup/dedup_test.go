package dedup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

type memCanonical struct {
	id                uuid.UUID
	title             string
	titleNormalized   string
	companyName       string
	companyNormalized string
	city              string
	cityNormalized    string
	workMode          string
	employmentType    string
	salaryMin         *int64
	salaryMax         *int64
	description       string
	skills            []string
}

type memSource struct {
	id             uuid.UUID
	canonicalJobID uuid.UUID
	source         string
	sourceJobID    string
	applyURL       string
}

type mockStore struct {
	canonicals map[uuid.UUID]*memCanonical
	sources    map[string]*memSource
}

func newMockStore() *mockStore {
	return &mockStore{
		canonicals: make(map[uuid.UUID]*memCanonical),
		sources:    make(map[string]*memSource),
	}
}

func (m *mockStore) GetJobSourceByExternalID(_ context.Context, arg sqlc.GetJobSourceByExternalIDParams) (sqlc.GetJobSourceByExternalIDRow, error) {
	s, ok := m.sources[arg.Source+":"+arg.SourceJobID]
	if !ok {
		return sqlc.GetJobSourceByExternalIDRow{}, pgx.ErrNoRows
	}
	return sqlc.GetJobSourceByExternalIDRow{
		ID:             s.id,
		CanonicalJobID: s.canonicalJobID,
		Source:         s.source,
		SourceJobID:    s.sourceJobID,
		ApplyUrl:       s.applyURL,
		IsActive:       true,
	}, nil
}

func (m *mockStore) FindFuzzyCanonicalMatch(_ context.Context, arg sqlc.FindFuzzyCanonicalMatchParams) (sqlc.FindFuzzyCanonicalMatchRow, error) {
	for _, c := range m.canonicals {
		if c.companyNormalized == arg.CompanyNormalized &&
			(c.titleNormalized == arg.TitleNormalized || strings.Contains(c.titleNormalized, arg.TitleNormalized)) &&
			(c.cityNormalized == arg.CityNormalized || arg.CityNormalized == "" || c.cityNormalized == "") {
			return sqlc.FindFuzzyCanonicalMatchRow{
				ID:             c.id,
				Title:          c.title,
				CompanyName:    c.companyName,
				CityNormalized: c.cityNormalized,
			}, nil
		}
	}
	return sqlc.FindFuzzyCanonicalMatchRow{}, pgx.ErrNoRows
}

func (m *mockStore) InsertCanonicalJob(_ context.Context, arg sqlc.InsertCanonicalJobParams) (sqlc.InsertCanonicalJobRow, error) {
	id := uuid.New()
	var sMin, sMax *int64
	if arg.SalaryMin.Valid {
		v := arg.SalaryMin.Int64
		sMin = &v
	}
	if arg.SalaryMax.Valid {
		v := arg.SalaryMax.Int64
		sMax = &v
	}
	m.canonicals[id] = &memCanonical{
		id:                id,
		title:             arg.Title,
		titleNormalized:   arg.TitleNormalized,
		companyName:       arg.CompanyName,
		companyNormalized: arg.CompanyNormalized,
		city:              arg.City.String,
		cityNormalized:    arg.CityNormalized,
		workMode:          arg.WorkMode,
		employmentType:    arg.EmploymentType,
		salaryMin:         sMin,
		salaryMax:         sMax,
		description:       arg.Description,
		skills:            arg.Skills,
	}
	now := time.Now().UTC()
	return sqlc.InsertCanonicalJobRow{ID: id, CreatedAt: now, UpdatedAt: now}, nil
}

func (m *mockStore) UpdateCanonicalJobMetadata(_ context.Context, arg sqlc.UpdateCanonicalJobMetadataParams) error {
	c, ok := m.canonicals[arg.ID]
	if !ok {
		return pgx.ErrNoRows
	}
	if c.salaryMin == nil && arg.SalaryMin.Valid {
		v := arg.SalaryMin.Int64
		c.salaryMin = &v
	}
	if c.salaryMax == nil && arg.SalaryMax.Valid {
		v := arg.SalaryMax.Int64
		c.salaryMax = &v
	}
	if len(arg.Description) > len(c.description) {
		c.description = arg.Description
	}
	if len(c.skills) == 0 && len(arg.Skills) > 0 {
		c.skills = arg.Skills
	}
	if c.workMode == domain.WorkModeUnknown && arg.WorkMode != domain.WorkModeUnknown {
		c.workMode = arg.WorkMode
	}
	return nil
}

func (m *mockStore) UpsertJobSource(_ context.Context, arg sqlc.UpsertJobSourceParams) (sqlc.UpsertJobSourceRow, error) {
	key := arg.Source + ":" + arg.SourceJobID
	existing, ok := m.sources[key]
	if ok {
		existing.applyURL = arg.ApplyUrl
		existing.canonicalJobID = arg.CanonicalJobID
		return sqlc.UpsertJobSourceRow{ID: existing.id, Inserted: false}, nil
	}
	id := uuid.New()
	m.sources[key] = &memSource{
		id:             id,
		canonicalJobID: arg.CanonicalJobID,
		source:         arg.Source,
		sourceJobID:    arg.SourceJobID,
		applyURL:       arg.ApplyUrl,
	}
	return sqlc.UpsertJobSourceRow{ID: id, Inserted: true}, nil
}

func TestDeduplicatorTwoStageLifecycle(t *testing.T) {
	store := newMockStore()
	d := NewDeduplicator(func(ctx context.Context, fn func(Store) error) error {
		return fn(store)
	})

	ctx := context.Background()

	// 1. Insert first job from Dealls (no salary yet)
	job1 := domain.NormalizedJob{
		Source:            domain.PortalDealls,
		SourceJobID:       "dealls-1",
		Title:             "Backend Engineer Golang",
		TitleNormalized:   "backend engineer golang",
		CompanyName:       "PT TOG Indonesia",
		CompanyNormalized: "tog",
		City:              "Jakarta Pusat",
		CityNormalized:    "jakarta pusat",
		WorkMode:          domain.WorkModeUnknown,
		EmploymentType:    domain.EmploymentFullTime,
		Description:       "Short desc",
		ApplyURL:          "https://dealls.com/loker/1",
	}

	outcome, id1, err := d.UpsertJob(ctx, job1)
	if err != nil {
		t.Fatalf("first UpsertJob error = %v", err)
	}
	if outcome != OutcomeInserted {
		t.Fatalf("outcome = %s, want inserted", outcome)
	}

	// 2. Re-crawl exact same Dealls job -> OutcomeUpdated, same canonical ID
	job1Updated := job1
	job1Updated.ApplyURL = "https://dealls.com/loker/1-updated"
	outcome, id1b, err := d.UpsertJob(ctx, job1Updated)
	if err != nil {
		t.Fatalf("second UpsertJob error = %v", err)
	}
	if outcome != OutcomeUpdated || id1b != id1 {
		t.Fatalf("got (%s, %s), want (updated, %s)", outcome, id1b, id1)
	}

	// 3. Same job from Kalibrr with richer salary + workMode -> OutcomeMerged onto id1
	sMin, sMax := int64(12_000_000), int64(18_000_000)
	job2 := domain.NormalizedJob{
		Source:            domain.PortalKalibrr,
		SourceJobID:       "kalibrr-99",
		Title:             "Backend Engineer Golang",
		TitleNormalized:   "backend engineer golang",
		CompanyName:       "TOG",
		CompanyNormalized: "tog",
		City:              "Jakarta Pusat",
		CityNormalized:    "jakarta pusat",
		WorkMode:          domain.WorkModeHybrid,
		EmploymentType:    domain.EmploymentFullTime,
		SalaryMin:         &sMin,
		SalaryMax:         &sMax,
		Description:       "Much longer description from Kalibrr with full requirements",
		Skills:            []string{"Golang", "PostgreSQL"},
		ApplyURL:          "https://kalibrr.com/c/tog/jobs/99/backend",
	}

	stats, err := d.UpsertBatch(ctx, []domain.NormalizedJob{job2})
	if err != nil {
		t.Fatalf("UpsertBatch error = %v", err)
	}
	if stats.Merged != 1 || stats.Inserted != 0 || stats.Updated != 0 {
		t.Fatalf("stats = %+v, want Merged=1", stats)
	}

	if len(store.canonicals) != 1 {
		t.Fatalf("canonical count = %d, want 1", len(store.canonicals))
	}
	if len(store.sources) != 2 {
		t.Fatalf("sources count = %d, want 2", len(store.sources))
	}

	c := store.canonicals[id1]
	if c.salaryMin == nil || *c.salaryMin != 12_000_000 || c.workMode != domain.WorkModeHybrid {
		t.Errorf("canonical was not enriched from merged portal: %+v", c)
	}
}
