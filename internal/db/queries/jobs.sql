-- name: GetJobSourceByExternalID :one
SELECT id, canonical_job_id, source, source_job_id, apply_url, is_active, first_seen_at, last_seen_at, application_end_date
FROM job_sources
WHERE source = $1 AND source_job_id = $2
LIMIT 1;

-- name: FindFuzzyCanonicalMatch :one
SELECT id, title, company_name, company_logo_url, city, city_normalized, country,
       work_mode, employment_type, salary_min, salary_max, salary_currency,
       description, skills, published_at, application_end_date
FROM canonical_jobs
WHERE is_active = TRUE
  AND company_normalized % sqlc.arg(company_normalized)::text
  AND title_normalized % sqlc.arg(title_normalized)::text
  AND similarity(company_normalized, sqlc.arg(company_normalized)::text) >= 0.85
  AND similarity(title_normalized, sqlc.arg(title_normalized)::text) >= 0.85
  AND (
    city_normalized = sqlc.arg(city_normalized)::text
    OR sqlc.arg(city_normalized)::text = ''
    OR city_normalized = ''
  )
ORDER BY (
    similarity(company_normalized, sqlc.arg(company_normalized)::text) +
    similarity(title_normalized, sqlc.arg(title_normalized)::text)
) DESC
LIMIT 1;

-- name: InsertCanonicalJob :one
INSERT INTO canonical_jobs (
    title,
    title_normalized,
    company_name,
    company_normalized,
    company_logo_url,
    city,
    city_normalized,
    country,
    work_mode,
    employment_type,
    salary_min,
    salary_max,
    salary_currency,
    description,
    skills,
    published_at,
    application_end_date
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17
)
RETURNING id, created_at, updated_at;

-- name: UpdateCanonicalJobMetadata :exec
UPDATE canonical_jobs
SET
    company_logo_url = COALESCE(NULLIF(company_logo_url, ''), NULLIF(sqlc.narg(company_logo_url)::text, '')),
    city = COALESCE(NULLIF(city, ''), NULLIF(sqlc.narg(city)::text, '')),
    city_normalized = CASE
        WHEN city_normalized = '' AND sqlc.arg(city_normalized)::text <> '' THEN sqlc.arg(city_normalized)::text
        ELSE city_normalized
    END,
    work_mode = CASE
        WHEN work_mode = 'unknown' AND sqlc.arg(work_mode)::text <> 'unknown' THEN sqlc.arg(work_mode)::text
        ELSE work_mode
    END,
    employment_type = CASE
        WHEN employment_type = 'unknown' AND sqlc.arg(employment_type)::text <> 'unknown' THEN sqlc.arg(employment_type)::text
        ELSE employment_type
    END,
    salary_min = COALESCE(salary_min, sqlc.narg(salary_min)::bigint),
    salary_max = COALESCE(salary_max, sqlc.narg(salary_max)::bigint),
    description = CASE
        WHEN length(sqlc.arg(description)::text) > length(description) THEN sqlc.arg(description)::text
        ELSE description
    END,
    skills = CASE
        WHEN cardinality(skills) = 0 AND cardinality(sqlc.arg(skills)::text[]) > 0 THEN sqlc.arg(skills)::text[]
        ELSE skills
    END,
    published_at = COALESCE(published_at, sqlc.narg(published_at)::timestamptz),
    application_end_date = COALESCE(sqlc.narg(application_end_date)::timestamptz, application_end_date),
    is_active = TRUE,
    updated_at = NOW()
WHERE id = sqlc.arg(id)::uuid;

-- name: UpsertJobSource :one
INSERT INTO job_sources (
    canonical_job_id,
    source,
    source_job_id,
    apply_url,
    raw_payload,
    is_active,
    application_end_date
) VALUES (
    $1, $2, $3, $4, $5, TRUE, $6
)
ON CONFLICT (source, source_job_id) DO UPDATE SET
    canonical_job_id = EXCLUDED.canonical_job_id,
    apply_url = EXCLUDED.apply_url,
    raw_payload = EXCLUDED.raw_payload,
    is_active = TRUE,
    last_seen_at = NOW(),
    application_end_date = COALESCE(EXCLUDED.application_end_date, job_sources.application_end_date)
RETURNING id, (xmax = 0) AS inserted;

-- name: CountRecentExistingSources :one
SELECT COUNT(*)::bigint AS count
FROM job_sources
WHERE source = sqlc.arg(source)::text
  AND source_job_id = ANY(sqlc.arg(source_job_ids)::text[])
  AND is_active = TRUE
  AND last_seen_at >= NOW() - make_interval(hours => sqlc.arg(recent_hours)::int);

-- name: SearchCanonicalJobs :many
SELECT
    cj.id,
    cj.title,
    cj.company_name,
    cj.company_logo_url,
    cj.city,
    cj.country,
    cj.work_mode,
    cj.employment_type,
    cj.salary_min,
    cj.salary_max,
    cj.salary_currency,
    cj.description,
    cj.skills,
    cj.published_at,
    cj.application_end_date,
    cj.is_active,
    cj.created_at,
    cj.updated_at
FROM canonical_jobs cj
WHERE cj.is_active = TRUE
  AND (
    sqlc.narg(q)::text IS NULL
    OR sqlc.narg(q)::text = ''
    OR cj.search_vector @@ websearch_to_tsquery('simple', sqlc.narg(q)::text)
  )
  AND (
    sqlc.narg(city)::text IS NULL
    OR sqlc.narg(city)::text = ''
    OR cj.city_normalized = sqlc.narg(city)::text
    OR cj.city ILIKE '%' || sqlc.narg(city)::text || '%'
  )
  AND (
    sqlc.narg(work_mode)::text IS NULL
    OR sqlc.narg(work_mode)::text = ''
    OR cj.work_mode = sqlc.narg(work_mode)::text
  )
  AND (
    sqlc.narg(employment_type)::text IS NULL
    OR sqlc.narg(employment_type)::text = ''
    OR cj.employment_type = sqlc.narg(employment_type)::text
  )
  AND (
    sqlc.narg(min_salary)::bigint IS NULL
    OR COALESCE(cj.salary_max, cj.salary_min, 0) >= sqlc.narg(min_salary)::bigint
  )
  AND (
    sqlc.narg(source)::text IS NULL
    OR sqlc.narg(source)::text = ''
    OR EXISTS (
        SELECT 1 FROM job_sources js
        WHERE js.canonical_job_id = cj.id
          AND js.is_active = TRUE
          AND js.source = sqlc.narg(source)::text
    )
  )
  AND (
    sqlc.narg(days)::int IS NULL
    OR COALESCE(cj.published_at, cj.created_at) >= NOW() - make_interval(days => sqlc.narg(days)::int)
  )
ORDER BY
  CASE
    WHEN sqlc.narg(q)::text IS NOT NULL AND sqlc.narg(q)::text <> ''
    THEN ts_rank_cd(cj.search_vector, websearch_to_tsquery('simple', sqlc.narg(q)::text))
    ELSE 0
  END DESC,
  cj.published_at DESC NULLS LAST,
  cj.created_at DESC,
  cj.id
LIMIT sqlc.arg(page_limit)::int
OFFSET sqlc.arg(page_offset)::int;

-- name: CountCanonicalJobs :one
SELECT COUNT(*)::bigint AS total
FROM canonical_jobs cj
WHERE cj.is_active = TRUE
  AND (
    sqlc.narg(q)::text IS NULL
    OR sqlc.narg(q)::text = ''
    OR cj.search_vector @@ websearch_to_tsquery('simple', sqlc.narg(q)::text)
  )
  AND (
    sqlc.narg(city)::text IS NULL
    OR sqlc.narg(city)::text = ''
    OR cj.city_normalized = sqlc.narg(city)::text
    OR cj.city ILIKE '%' || sqlc.narg(city)::text || '%'
  )
  AND (
    sqlc.narg(work_mode)::text IS NULL
    OR sqlc.narg(work_mode)::text = ''
    OR cj.work_mode = sqlc.narg(work_mode)::text
  )
  AND (
    sqlc.narg(employment_type)::text IS NULL
    OR sqlc.narg(employment_type)::text = ''
    OR cj.employment_type = sqlc.narg(employment_type)::text
  )
  AND (
    sqlc.narg(min_salary)::bigint IS NULL
    OR COALESCE(cj.salary_max, cj.salary_min, 0) >= sqlc.narg(min_salary)::bigint
  )
  AND (
    sqlc.narg(source)::text IS NULL
    OR sqlc.narg(source)::text = ''
    OR EXISTS (
        SELECT 1 FROM job_sources js
        WHERE js.canonical_job_id = cj.id
          AND js.is_active = TRUE
          AND js.source = sqlc.narg(source)::text
    )
  )
  AND (
    sqlc.narg(days)::int IS NULL
    OR COALESCE(cj.published_at, cj.created_at) >= NOW() - make_interval(days => sqlc.narg(days)::int)
  );

-- name: GetCanonicalJobByID :one
SELECT
    id, title, company_name, company_logo_url, city, country,
    work_mode, employment_type, salary_min, salary_max, salary_currency,
    description, skills, published_at, application_end_date, is_active,
    created_at, updated_at
FROM canonical_jobs
WHERE id = $1
LIMIT 1;

-- name: ListJobSourcesByCanonicalID :many
SELECT id, canonical_job_id, source, source_job_id, apply_url, is_active, first_seen_at, last_seen_at, application_end_date
FROM job_sources
WHERE canonical_job_id = $1
ORDER BY is_active DESC, last_seen_at DESC;

-- name: ListJobSourcesByCanonicalIDs :many
SELECT id, canonical_job_id, source, source_job_id, apply_url, is_active, first_seen_at, last_seen_at, application_end_date
FROM job_sources
WHERE canonical_job_id = ANY(sqlc.arg(canonical_ids)::uuid[])
  AND is_active = TRUE
ORDER BY last_seen_at DESC;
