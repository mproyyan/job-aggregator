package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Portal identifiers supported in Phase 1.
const (
	PortalDealls    = "dealls"
	PortalKalibrr   = "kalibrr"
	PortalGlints    = "glints"
	PortalJobStreet = "jobstreet"
)

// AllPortals lists all Phase 1 portals in deterministic order.
var AllPortals = []string{
	PortalDealls,
	PortalKalibrr,
	PortalGlints,
	PortalJobStreet,
}

// WorkMode represents normalized workplace arrangements.
const (
	WorkModeRemote  = "remote"
	WorkModeHybrid  = "hybrid"
	WorkModeOnsite  = "onsite"
	WorkModeUnknown = "unknown"
)

// EmploymentType represents normalized contract/employment types.
const (
	EmploymentFullTime   = "full_time"
	EmploymentPartTime   = "part_time"
	EmploymentContract   = "contract"
	EmploymentInternship = "internship"
	EmploymentFreelance  = "freelance"
	EmploymentUnknown    = "unknown"
)

// SearchQuery defines parameters passed to a portal Connector.
type SearchQuery struct {
	Keyword string
	Page    int
	Cursor  string
	Limit   int
}

// RawJob is the unnormalized job listing returned by a portal connector.
type RawJob struct {
	Source             string
	SourceJobID        string
	Title              string
	CompanyName        string
	CompanyLogoURL     string
	LocationRaw        string
	CountryRaw         string
	WorkModeRaw        string
	EmploymentTypeRaw  string
	SalaryMin          *int64
	SalaryMax          *int64
	SalaryCurrency     string
	SalaryInterval     string
	Description        string
	Skills             []string
	ApplyURL           string
	PublishedAt        *time.Time
	ApplicationEndDate *time.Time
	RawPayload         json.RawMessage
}

// RawJobPage represents a single paginated response from a portal connector.
type RawJobPage struct {
	Jobs        []RawJob
	HasMore     bool
	NextPage    int
	NextCursor  string
	TotalCount  int
	Tier        int
	Healed      bool
	HealChanges []string
}

// NormalizedJob is a cleaned, standardized job ready for 2-stage deduplication and persistence.
type NormalizedJob struct {
	Source             string
	SourceJobID        string
	Title              string
	TitleNormalized    string
	CompanyName        string
	CompanyNormalized  string
	CompanyLogoURL     string
	City               string
	CityNormalized     string
	Country            string
	WorkMode           string
	EmploymentType     string
	SalaryMin          *int64
	SalaryMax          *int64
	SalaryCurrency     string
	Description        string
	Skills             []string
	ApplyURL           string
	PublishedAt        *time.Time
	ApplicationEndDate *time.Time
	RawPayload         json.RawMessage
}

// JobSourceLink represents a portal-specific listing attached to a canonical job.
type JobSourceLink struct {
	ID                 uuid.UUID  `json:"id,omitempty"`
	CanonicalJobID     uuid.UUID  `json:"canonical_job_id,omitempty"`
	Source             string     `json:"source"`
	SourceJobID        string     `json:"source_job_id,omitempty"`
	ApplyURL           string     `json:"apply_url"`
	IsActive           bool       `json:"is_active"`
	FirstSeenAt        time.Time  `json:"first_seen_at,omitempty"`
	LastSeenAt         time.Time  `json:"last_seen_at"`
	ApplicationEndDate *time.Time `json:"application_end_date,omitempty"`
}

// CanonicalJob is the deduplicated job listing exposed by the REST API.
type CanonicalJob struct {
	ID                 uuid.UUID       `json:"id"`
	Title              string          `json:"title"`
	CompanyName        string          `json:"company_name"`
	CompanyLogoURL     string          `json:"company_logo_url,omitempty"`
	City               string          `json:"city,omitempty"`
	Country            string          `json:"country"`
	WorkMode           string          `json:"work_mode"`
	EmploymentType     string          `json:"employment_type"`
	SalaryMin          *int64          `json:"salary_min,omitempty"`
	SalaryMax          *int64          `json:"salary_max,omitempty"`
	SalaryCurrency     string          `json:"salary_currency"`
	Description        string          `json:"description,omitempty"`
	Skills             []string        `json:"skills"`
	PublishedAt        *time.Time      `json:"published_at,omitempty"`
	ApplicationEndDate *time.Time      `json:"application_end_date,omitempty"`
	IsActive           bool            `json:"is_active"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
	Sources            []JobSourceLink `json:"sources"`
}

// CrawlRun records the outcome of a single page crawl execution.
type CrawlRun struct {
	ID           int64     `json:"id"`
	Portal       string    `json:"portal"`
	Keyword      string    `json:"keyword"`
	Page         int       `json:"page"`
	Status       string    `json:"status"`
	Tier         int16     `json:"tier"`
	Healed       bool      `json:"healed"`
	JobsFetched  int32     `json:"jobs_fetched"`
	JobsInserted int32     `json:"jobs_inserted"`
	JobsUpdated  int32     `json:"jobs_updated"`
	DurationMs   int32     `json:"duration_ms"`
	RetryAfterMs *int32    `json:"retry_after_ms,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
}

// CrawlerHealth summarizes 24h crawl metrics per portal.
type CrawlerHealth struct {
	Portal           string     `json:"portal"`
	TotalRuns24h     int64      `json:"total_runs_24h"`
	OkRuns24h        int64      `json:"ok_runs_24h"`
	SuccessRate24h   float64    `json:"success_rate_24h"`
	LastStatus       string     `json:"last_status"`
	LastTier         int16      `json:"last_tier"`
	HealCount24h     int64      `json:"heal_count_24h"`
	DriftCount24h    int64      `json:"drift_count_24h"`
	RateLimitCount24 int64      `json:"rate_limit_count_24h"`
	LastDurationMs   int32      `json:"last_duration_ms"`
	LastRunAt        *time.Time `json:"last_run_at,omitempty"`
}
