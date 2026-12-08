package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	facts "github.com/Exevald/puernetes/internal/facts/app"
	"github.com/jackc/pgx/v5"
)

const (
	factClaimRecordQuery = `INSERT INTO fact_source_record(provider,external_id,revision,generation_version,status,lease_until,checked_at)
 VALUES($1,$2,$3,$4,'PROCESSING',$5,$6)
 ON CONFLICT(provider,external_id) DO UPDATE SET revision=EXCLUDED.revision,generation_version=EXCLUDED.generation_version,
 status='PROCESSING',lease_until=EXCLUDED.lease_until,retry_at=NULL,last_error_code=NULL,checked_at=EXCLUDED.checked_at
 WHERE fact_source_record.revision<>EXCLUDED.revision OR fact_source_record.generation_version<>EXCLUDED.generation_version
 OR (fact_source_record.status='RETRY' AND fact_source_record.retry_at<=$6)
 OR (fact_source_record.status='PROCESSING' AND fact_source_record.lease_until<=$6)
 RETURNING provider`
	factAcceptInsertQuery = `INSERT INTO fact(category,text_ru,source_url,source_id,content_hash,publishable,provider,evidence,generation_version)
 VALUES($1,$2,$3,$4,$5,true,$6,$7,$8) ON CONFLICT(source_id,category) DO UPDATE SET
 text_ru=EXCLUDED.text_ru,source_url=EXCLUDED.source_url,content_hash=EXCLUDED.content_hash,publishable=true,
 provider=EXCLUDED.provider,evidence=EXCLUDED.evidence,generation_version=EXCLUDED.generation_version RETURNING id`
	factPreviousRecordQuery = `SELECT fact_id FROM fact_source_record WHERE provider=$1 AND external_id=$2
 AND revision=$3 AND generation_version=$4 AND status='PROCESSING' AND lease_until>$5 FOR UPDATE`
	factDisablePreviousQuery = `UPDATE fact SET publishable=false WHERE id=$1 AND id<>$2`
	factAcceptRecordQuery    = `UPDATE fact_source_record SET status='ACCEPTED',fact_id=$5,lease_until=NULL,retry_at=NULL,
 last_error_code=NULL,checked_at=$6 WHERE provider=$1 AND external_id=$2 AND revision=$3 AND generation_version=$4
 AND status='PROCESSING'`
	factRejectRecordQuery = `UPDATE fact_source_record SET status=$4,lease_until=NULL,retry_at=NULLIF($5,'epoch'::timestamptz),
 last_error_code=$6,checked_at=$7 WHERE provider=$1 AND external_id=$2 AND revision=$3 AND status='PROCESSING'`
	factSourceLockQuery = `SELECT fact_id,revision FROM fact_source_record WHERE provider=$1 AND external_id=$2 FOR UPDATE`
	factDisableQuery    = `UPDATE fact SET publishable=false WHERE id=$1`
)

func (s *FactStore) ClaimRecord(ctx context.Context, r facts.SourceRecord, version string, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var previous *string
	var revision string
	err = tx.QueryRow(ctx, factSourceLockQuery, r.Provider, r.ExternalID).Scan(&previous, &revision)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if previous != nil && revision != r.Revision {
		if _, err := tx.Exec(ctx, factDisableQuery, *previous); err != nil {
			return false, err
		}
	}
	var provider string
	err = tx.QueryRow(ctx, factClaimRecordQuery, r.Provider, r.ExternalID, r.Revision, version, now.Add(3*time.Minute), now).Scan(&provider)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *FactStore) AcceptRecord(ctx context.Context, r facts.SourceRecord, d facts.Draft, version string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var previous *string
	err = tx.QueryRow(ctx, factPreviousRecordQuery, r.Provider, r.ExternalID, r.Revision, version, now).Scan(&previous)
	if err != nil {
		return err
	}
	evidence, err := json.Marshal(d.Evidence)
	if err != nil {
		return err
	}
	versionHash := sha256.Sum256([]byte(version))
	sourceID := r.Provider + ":" + r.ExternalID + ":" + r.Revision[:16] + ":" + hex.EncodeToString(versionHash[:4])
	sum := sha256.Sum256([]byte(sourceID + "\x00" + d.TextRU))
	hash := hex.EncodeToString(sum[:])
	var factID string
	err = tx.QueryRow(ctx, factAcceptInsertQuery, r.Category, d.TextRU, r.SourceURL, sourceID, hash, r.Provider, evidence, version).Scan(&factID)
	if err != nil {
		return err
	}
	if previous != nil {
		if _, err = tx.Exec(ctx, factDisablePreviousQuery, *previous, factID); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, factAcceptRecordQuery, r.Provider, r.ExternalID, r.Revision, version, factID, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pgx.ErrNoRows
	}
	return tx.Commit(ctx)
}

func (s *FactStore) RejectRecord(ctx context.Context, r facts.SourceRecord, code string, now, retryAt time.Time) error {
	status := "REJECTED"
	if !retryAt.IsZero() {
		status = "RETRY"
	} else {
		retryAt = time.Unix(0, 0).UTC()
	}
	_, err := s.pool.Exec(ctx, factRejectRecordQuery, r.Provider, r.ExternalID, r.Revision, status, retryAt, code, now)
	return err
}
