package dedup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mproyyan/job-aggregator/internal/db/sqlc"
	"github.com/mproyyan/job-aggregator/internal/domain"
)

// Store defines the persistence operations required by the 2-stage deduplicator.
type Store interface {
	GetJobSourceByExternalID(ctx context.Context, arg sqlc.GetJobSourceByExternalIDParams) (sqlc.GetJobSourceByExternalIDRow, error)
	FindFuzzyCanonicalMatch(ctx context.Context, arg sqlc.FindFuzzyCanonicalMatchParams) (sqlc.FindFuzzyCanonicalMatchRow, error)
	InsertCanonicalJob(ctx context.Context, arg sqlc.InsertCanonicalJobParams) (sqlc.InsertCanonicalJobRow, error)
	UpdateCanonicalJobMetadata(ctx context.Context, arg sqlc.UpdateCanonicalJobMetadataParams) error
	UpsertJobSource(ctx context.Context, arg sqlc.UpsertJobSourceParams) (sqlc.UpsertJobSourceRow, error)
}

// TxRunner executes fn inside an atomic store transaction.
type TxRunner func(ctx context.Context, fn func(Store) error) error

// Outcome describes how a normalized job was reconciled during deduplication.
type Outcome string

const (
	OutcomeInserted Outcome = "inserted"
	OutcomeMerged   Outcome = "merged"
	OutcomeUpdated  Outcome = "updated"
)

// UpsertStats summarizes batch deduplication results.
type UpsertStats struct {
	Total    int
	Inserted int
	Merged   int
	Updated  int
}

// Deduplicator performs 2-stage exact + cross-portal fuzzy deduplication.
type Deduplicator struct {
	runTx TxRunner
}

// NewPostgresDeduplicator constructs a Deduplicator backed by a pgxpool.Pool.
func NewPostgresDeduplicator(pool *pgxpool.Pool) *Deduplicator {
	queries := sqlc.New(pool)
	return &Deduplicator{
		runTx: func(ctx context.Context, fn func(Store) error) error {
			return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
				return fn(queries.WithTx(tx))
			})
		},
	}
}

// NewDeduplicator constructs a Deduplicator with a custom transaction runner (useful for testing).
func NewDeduplicator(runTx TxRunner) *Deduplicator {
	return &Deduplicator{runTx: runTx}
}

// UpsertBatch persists a slice of normalized jobs sequentially inside per-job transactions.
func (d *Deduplicator) UpsertBatch(ctx context.Context, jobs []domain.NormalizedJob) (UpsertStats, error) {
	stats := UpsertStats{Total: len(jobs)}
	for i, job := range jobs {
		outcome, _, err := d.UpsertJob(ctx, job)
		if err != nil {
			return stats, fmt.Errorf("upsert job index %d (%s/%s): %w", i, job.Source, job.SourceJobID, err)
		}
		switch outcome {
		case OutcomeInserted:
			stats.Inserted++
		case OutcomeMerged:
			stats.Merged++
		case OutcomeUpdated:
			stats.Updated++
		}
	}
	return stats, nil
}

// UpsertJob runs Stage 1 (exact source+id) and Stage 2 (fuzzy company+title+city) deduplication.
func (d *Deduplicator) UpsertJob(ctx context.Context, job domain.NormalizedJob) (Outcome, uuid.UUID, error) {
	if job.Source == "" || job.SourceJobID == "" {
		return "", uuid.Nil, fmt.Errorf("source and source_job_id are required")
	}
	if job.Title == "" {
		return "", uuid.Nil, fmt.Errorf("title is required for %s/%s", job.Source, job.SourceJobID)
	}

	rawPayload := job.RawPayload
	if len(rawPayload) == 0 {
		rawPayload = []byte("{}")
	}
	skills := job.Skills
	if skills == nil {
		skills = []string{}
	}
	currency := job.SalaryCurrency
	if currency == "" {
		currency = "IDR"
	}
	country := job.Country
	if country == "" {
		country = "Indonesia"
	}

	var (
		outcome     Outcome
		canonicalID uuid.UUID
	)

	err := d.runTx(ctx, func(s Store) error {
		// Stage 1: Exact match on (source, source_job_id).
		existing, err := s.GetJobSourceByExternalID(ctx, sqlc.GetJobSourceByExternalIDParams{
			Source:      job.Source,
			SourceJobID: job.SourceJobID,
		})
		if err == nil {
			canonicalID = existing.CanonicalJobID
			if err := s.UpdateCanonicalJobMetadata(ctx, buildUpdateParams(canonicalID, job, skills)); err != nil {
				return fmt.Errorf("update canonical metadata on exact hit: %w", err)
			}
			if _, err := s.UpsertJobSource(ctx, sqlc.UpsertJobSourceParams{
				CanonicalJobID:     canonicalID,
				Source:             job.Source,
				SourceJobID:        job.SourceJobID,
				ApplyUrl:           job.ApplyURL,
				RawPayload:         rawPayload,
				ApplicationEndDate: job.ApplicationEndDate,
			}); err != nil {
				return fmt.Errorf("refresh existing job source: %w", err)
			}
			outcome = OutcomeUpdated
			return nil
		}
		if !isNotFound(err) {
			return fmt.Errorf("lookup exact job source: %w", err)
		}

		// Stage 2: Cross-portal fuzzy match on normalized company + title + city.
		if job.CompanyNormalized != "" && job.TitleNormalized != "" {
			match, err := s.FindFuzzyCanonicalMatch(ctx, sqlc.FindFuzzyCanonicalMatchParams{
				CompanyNormalized: job.CompanyNormalized,
				TitleNormalized:   job.TitleNormalized,
				CityNormalized:    job.CityNormalized,
			})
			if err == nil {
				canonicalID = match.ID
				if err := s.UpdateCanonicalJobMetadata(ctx, buildUpdateParams(canonicalID, job, skills)); err != nil {
					return fmt.Errorf("enrich fuzzy-matched canonical job: %w", err)
				}
				if _, err := s.UpsertJobSource(ctx, sqlc.UpsertJobSourceParams{
					CanonicalJobID:     canonicalID,
					Source:             job.Source,
					SourceJobID:        job.SourceJobID,
					ApplyUrl:           job.ApplyURL,
					RawPayload:         rawPayload,
					ApplicationEndDate: job.ApplicationEndDate,
				}); err != nil {
					return fmt.Errorf("attach merged job source: %w", err)
				}
				outcome = OutcomeMerged
				return nil
			}
			if !isNotFound(err) {
				return fmt.Errorf("lookup fuzzy canonical match: %w", err)
			}
		}

		// No match found: insert new canonical job + initial source link.
		inserted, err := s.InsertCanonicalJob(ctx, sqlc.InsertCanonicalJobParams{
			Title:              job.Title,
			TitleNormalized:    job.TitleNormalized,
			CompanyName:        job.CompanyName,
			CompanyNormalized:  job.CompanyNormalized,
			CompanyLogoUrl:     textParam(job.CompanyLogoURL),
			City:               textParam(job.City),
			CityNormalized:     job.CityNormalized,
			Country:            country,
			WorkMode:           job.WorkMode,
			EmploymentType:     job.EmploymentType,
			SalaryMin:          int8Param(job.SalaryMin),
			SalaryMax:          int8Param(job.SalaryMax),
			SalaryCurrency:     currency,
			Description:        job.Description,
			Skills:             skills,
			PublishedAt:        job.PublishedAt,
			ApplicationEndDate: job.ApplicationEndDate,
		})
		if err != nil {
			return fmt.Errorf("insert canonical job: %w", err)
		}
		canonicalID = inserted.ID

		if _, err := s.UpsertJobSource(ctx, sqlc.UpsertJobSourceParams{
			CanonicalJobID:     canonicalID,
			Source:             job.Source,
			SourceJobID:        job.SourceJobID,
			ApplyUrl:           job.ApplyURL,
			RawPayload:         rawPayload,
			ApplicationEndDate: job.ApplicationEndDate,
		}); err != nil {
			return fmt.Errorf("insert job source: %w", err)
		}
		outcome = OutcomeInserted
		return nil
	})
	if err != nil {
		return "", uuid.Nil, err
	}

	return outcome, canonicalID, nil
}

func buildUpdateParams(canonicalID uuid.UUID, job domain.NormalizedJob, skills []string) sqlc.UpdateCanonicalJobMetadataParams {
	return sqlc.UpdateCanonicalJobMetadataParams{
		CompanyLogoUrl:     textParam(job.CompanyLogoURL),
		City:               textParam(job.City),
		CityNormalized:     job.CityNormalized,
		WorkMode:           job.WorkMode,
		EmploymentType:     job.EmploymentType,
		SalaryMin:          int8Param(job.SalaryMin),
		SalaryMax:          int8Param(job.SalaryMax),
		Description:        job.Description,
		Skills:             skills,
		PublishedAt:        job.PublishedAt,
		ApplicationEndDate: job.ApplicationEndDate,
		ID:                 canonicalID,
	}
}

func textParam(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{Valid: false}
	}
	return pgtype.Text{String: s, Valid: true}
}

func int8Param(p *int64) pgtype.Int8 {
	if p == nil {
		return pgtype.Int8{Valid: false}
	}
	return pgtype.Int8{Int64: *p, Valid: true}
}

func isNotFound(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows)
}
