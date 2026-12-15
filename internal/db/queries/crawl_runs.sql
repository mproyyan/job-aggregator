-- name: InsertCrawlRun :one
INSERT INTO crawl_runs (
    portal,
    keyword,
    page,
    status,
    tier,
    healed,
    jobs_fetched,
    jobs_inserted,
    jobs_updated,
    duration_ms,
    retry_after_ms,
    error_message,
    started_at,
    finished_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
)
RETURNING id;

-- name: GetCrawlerHealthSummary :many
WITH recent AS (
    SELECT
        portal,
        COUNT(*)::bigint AS total_runs_24h,
        COUNT(*) FILTER (WHERE status = 'ok')::bigint AS ok_runs_24h,
        COUNT(*) FILTER (WHERE healed = TRUE)::bigint AS heal_count_24h,
        COUNT(*) FILTER (WHERE status = 'drift')::bigint AS drift_count_24h,
        COUNT(*) FILTER (WHERE status IN ('rate', 'blocked'))::bigint AS rate_limit_count_24h
    FROM crawl_runs
    WHERE started_at >= NOW() - INTERVAL '24 hours'
    GROUP BY portal
),
latest AS (
    SELECT DISTINCT ON (portal)
        portal,
        status AS last_status,
        tier AS last_tier,
        duration_ms AS last_duration_ms,
        started_at AS last_run_at
    FROM crawl_runs
    ORDER BY portal, started_at DESC, id DESC
)
SELECT
    l.portal,
    COALESCE(r.total_runs_24h, 0)::bigint AS total_runs_24h,
    COALESCE(r.ok_runs_24h, 0)::bigint AS ok_runs_24h,
    COALESCE(r.heal_count_24h, 0)::bigint AS heal_count_24h,
    COALESCE(r.drift_count_24h, 0)::bigint AS drift_count_24h,
    COALESCE(r.rate_limit_count_24h, 0)::bigint AS rate_limit_count_24h,
    l.last_status,
    l.last_tier,
    l.last_duration_ms,
    l.last_run_at
FROM latest l
LEFT JOIN recent r ON r.portal = l.portal
ORDER BY l.portal;

-- name: CountRecentPortalRuns :one
SELECT COUNT(*)::bigint AS count
FROM crawl_runs
WHERE portal = $1
  AND started_at >= NOW() - make_interval(hours => $2);
