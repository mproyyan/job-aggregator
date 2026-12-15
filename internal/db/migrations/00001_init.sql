-- +goose Up
-- +goose StatementBegin
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE IF NOT EXISTS canonical_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title TEXT NOT NULL,
    title_normalized TEXT NOT NULL,
    company_name TEXT NOT NULL,
    company_normalized TEXT NOT NULL,
    company_logo_url TEXT,
    city TEXT,
    city_normalized TEXT NOT NULL DEFAULT '',
    country TEXT NOT NULL DEFAULT 'Indonesia',
    work_mode TEXT NOT NULL DEFAULT 'unknown',
    employment_type TEXT NOT NULL DEFAULT 'unknown',
    salary_min BIGINT,
    salary_max BIGINT,
    salary_currency TEXT NOT NULL DEFAULT 'IDR',
    description TEXT NOT NULL DEFAULT '',
    skills TEXT[] NOT NULL DEFAULT '{}',
    published_at TIMESTAMPTZ,
    application_end_date TIMESTAMPTZ,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    search_vector tsvector GENERATED ALWAYS AS (
        setweight(to_tsvector('simple', coalesce(title, '')), 'A') ||
        setweight(to_tsvector('simple', coalesce(company_name, '')), 'B') ||
        setweight(to_tsvector('simple', coalesce(city, '')), 'C') ||
        setweight(to_tsvector('simple', coalesce(description, '')), 'D')
    ) STORED
);

CREATE TABLE IF NOT EXISTS job_sources (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    canonical_job_id UUID NOT NULL REFERENCES canonical_jobs(id) ON DELETE CASCADE,
    source TEXT NOT NULL,
    source_job_id TEXT NOT NULL,
    apply_url TEXT NOT NULL,
    raw_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    application_end_date TIMESTAMPTZ,
    UNIQUE (source, source_job_id)
);

CREATE TABLE IF NOT EXISTS crawl_runs (
    id BIGSERIAL PRIMARY KEY,
    portal TEXT NOT NULL,
    keyword TEXT NOT NULL DEFAULT '',
    page INT NOT NULL DEFAULT 1,
    status TEXT NOT NULL,
    tier SMALLINT NOT NULL DEFAULT 1,
    healed BOOLEAN NOT NULL DEFAULT FALSE,
    jobs_fetched INT NOT NULL DEFAULT 0,
    jobs_inserted INT NOT NULL DEFAULT 0,
    jobs_updated INT NOT NULL DEFAULT 0,
    duration_ms INT NOT NULL DEFAULT 0,
    retry_after_ms INT,
    error_message TEXT,
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_search_vector
    ON canonical_jobs USING GIN (search_vector);

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_active_published
    ON canonical_jobs (is_active, published_at DESC NULLS LAST, id);

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_filters
    ON canonical_jobs (work_mode, employment_type, city_normalized)
    WHERE is_active = TRUE;

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_salary
    ON canonical_jobs (salary_max DESC NULLS LAST, salary_min DESC NULLS LAST)
    WHERE is_active = TRUE;

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_company_trgm
    ON canonical_jobs USING GIN (company_normalized gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_canonical_jobs_title_trgm
    ON canonical_jobs USING GIN (title_normalized gin_trgm_ops);

CREATE INDEX IF NOT EXISTS idx_job_sources_canonical_id
    ON job_sources (canonical_job_id);

CREATE INDEX IF NOT EXISTS idx_job_sources_active_last_seen
    ON job_sources (is_active, last_seen_at);

CREATE INDEX IF NOT EXISTS idx_crawl_runs_portal_started
    ON crawl_runs (portal, started_at DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS crawl_runs;
DROP TABLE IF EXISTS job_sources;
DROP TABLE IF EXISTS canonical_jobs;
-- +goose StatementEnd
