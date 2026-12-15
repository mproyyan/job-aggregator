-- name: DeactivateStaleJobSources :execrows
UPDATE job_sources
SET is_active = FALSE
WHERE is_active = TRUE
  AND (
    last_seen_at < NOW() - make_interval(hours => sqlc.arg(stale_hours)::int)
    OR (application_end_date IS NOT NULL AND application_end_date < NOW())
  );

-- name: ArchiveOrphanedCanonicalJobs :execrows
UPDATE canonical_jobs
SET is_active = FALSE,
    updated_at = NOW()
WHERE is_active = TRUE
  AND NOT EXISTS (
    SELECT 1
    FROM job_sources js
    WHERE js.canonical_job_id = canonical_jobs.id
      AND js.is_active = TRUE
  );
