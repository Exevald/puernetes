package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	retentionLockQuery      = `SELECT pg_try_advisory_xact_lock(70914624)`
	retentionWorkspaceQuery = `SELECT id,timezone,retention_days FROM workspace`
	retentionSessionsQuery  = `SELECT id,created_at,status,tea_type,title FROM tea_session
		WHERE workspace_id=$1 AND created_at<$2 AND status IN ('COMPLETED','CANCELED')
		ORDER BY created_at,id FOR UPDATE SKIP LOCKED LIMIT 100`
	retentionAttendedQuery = `SELECT count(*)::int FROM participation WHERE session_id=$1 AND attended_at IS NOT NULL`
	rollupSessionQuery     = `INSERT INTO session_stat_daily(workspace_id,local_date,category,announced,completed,canceled,attended)
		VALUES($1,$2,$3,1,$4,$5,$6) ON CONFLICT(workspace_id,local_date,category) DO UPDATE SET
		announced=session_stat_daily.announced+1,
		completed=session_stat_daily.completed+EXCLUDED.completed,
		canceled=session_stat_daily.canceled+EXCLUDED.canceled,
		attended=session_stat_daily.attended+EXCLUDED.attended`
	deleteRequestEventsQuery = `DELETE FROM outbox_event WHERE workspace_id=$1 AND aggregate_id IN
		(SELECT id FROM tea_request WHERE workspace_id=$1 AND accepted_session_id=$2)`
	deleteSessionRequestsQuery      = `DELETE FROM tea_request WHERE workspace_id=$1 AND accepted_session_id=$2`
	deleteSessionNotificationsQuery = `DELETE FROM notification_delivery WHERE workspace_id=$1 AND session_id=$2`
	deleteSessionParticipationQuery = `DELETE FROM participation WHERE workspace_id=$1 AND session_id=$2`
	deleteSessionJobsQuery          = `DELETE FROM timer_job WHERE workspace_id=$1 AND (session_id=$2 OR resource_id=$2)`
	deleteSessionEventsQuery        = `DELETE FROM outbox_event WHERE workspace_id=$1 AND aggregate_id=$2`
	deleteSessionQuery              = `DELETE FROM tea_session WHERE workspace_id=$1 AND id=$2`
	deleteOldAuditQuery             = `DELETE FROM workspace_audit WHERE workspace_id=$1 AND changed_at<$2`
	deleteOldRequestJobsQuery       = `DELETE FROM timer_job WHERE workspace_id=$1 AND resource_id IN
		(SELECT id FROM tea_request WHERE workspace_id=$1 AND created_at<$2 AND status<>'OPEN')`
	deleteOldRequestEventsQuery = `DELETE FROM outbox_event WHERE workspace_id=$1 AND aggregate_id IN
		(SELECT id FROM tea_request WHERE workspace_id=$1 AND created_at<$2 AND status<>'OPEN')`
	deleteOldRequestsQuery = `DELETE FROM tea_request WHERE workspace_id=$1 AND created_at<$2 AND status<>'OPEN'`
	deleteOldPrivacyQuery  = `DELETE FROM privacy_request WHERE created_at<$1`
	deleteOldOutboundQuery = `DELETE FROM telegram_outbound WHERE created_at<$1 AND status IN ('SENT','FAILED')`
	deleteOldUpdateQuery   = `DELETE FROM telegram_update WHERE processed_at<$1 AND NOT EXISTS
		(SELECT 1 FROM telegram_outbound o WHERE o.bot_id=telegram_update.bot_id AND o.update_id=telegram_update.update_id)`
	deleteOldIntentObservationQuery = `DELETE FROM intent_observation WHERE created_at<$1`
	deleteOldIntentUsageQuery       = `DELETE FROM intent_usage WHERE usage_date<$1`
	deleteExpiredTeaImportQuery     = `DELETE FROM tea_import_draft WHERE expires_at<$1`
)

type RetentionStore struct{ pool *pgxpool.Pool }

func NewRetentionStore(pool *pgxpool.Pool) *RetentionStore { return &RetentionStore{pool: pool} }

type retentionWorkspace struct {
	id, zone string
	days     int
}

type retentionSession struct {
	id, status, teaType, title string
	created                    time.Time
}

func (s *RetentionStore) Prune(ctx context.Context, now time.Time) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked bool
	if err := tx.QueryRow(ctx, retentionLockQuery).Scan(&locked); err != nil || !locked {
		return 0, err
	}
	workspaces, err := retentionWorkspaces(ctx, tx)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, workspace := range workspaces {
		zone, err := time.LoadLocation(workspace.zone)
		if err != nil {
			return 0, err
		}
		cutoff := now.AddDate(0, 0, -workspace.days)
		sessions, err := oldRetentionSessions(ctx, tx, workspace.id, cutoff)
		if err != nil {
			return 0, err
		}
		for _, session := range sessions {
			if err := pruneSession(ctx, tx, workspace.id, zone, session); err != nil {
				return 0, err
			}
			total++
		}
		if _, err := tx.Exec(ctx, deleteOldAuditQuery, workspace.id, cutoff); err != nil {
			return 0, err
		}
		for _, query := range []string{deleteOldRequestJobsQuery, deleteOldRequestEventsQuery, deleteOldRequestsQuery} {
			if _, err := tx.Exec(ctx, query, workspace.id, cutoff); err != nil {
				return 0, err
			}
		}
	}
	cutoff := now.AddDate(0, 0, -365)
	if _, err := tx.Exec(ctx, deleteOldPrivacyQuery, cutoff); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, deleteOldOutboundQuery, cutoff); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, deleteOldUpdateQuery, cutoff); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, deleteOldIntentObservationQuery, now.Add(-7*24*time.Hour)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, deleteOldIntentUsageQuery, now.UTC().AddDate(0, 0, -30).Format(time.DateOnly)); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, deleteExpiredTeaImportQuery, now); err != nil {
		return 0, err
	}
	return total, tx.Commit(ctx)
}

func retentionWorkspaces(ctx context.Context, tx pgx.Tx) ([]retentionWorkspace, error) {
	rows, err := tx.Query(ctx, retentionWorkspaceQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []retentionWorkspace
	for rows.Next() {
		var workspace retentionWorkspace
		if err := rows.Scan(&workspace.id, &workspace.zone, &workspace.days); err != nil {
			return nil, err
		}
		result = append(result, workspace)
	}
	return result, rows.Err()
}

func oldRetentionSessions(ctx context.Context, tx pgx.Tx, workspaceID string, cutoff time.Time) ([]retentionSession, error) {
	rows, err := tx.Query(ctx, retentionSessionsQuery, workspaceID, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []retentionSession
	for rows.Next() {
		var session retentionSession
		if err := rows.Scan(&session.id, &session.created, &session.status, &session.teaType, &session.title); err != nil {
			return nil, err
		}
		result = append(result, session)
	}
	return result, rows.Err()
}

func pruneSession(ctx context.Context, tx pgx.Tx, workspaceID string, zone *time.Location, session retentionSession) error {
	var attended int
	if err := tx.QueryRow(ctx, retentionAttendedQuery, session.id).Scan(&attended); err != nil {
		return err
	}
	category := TeaCategory(session.teaType, session.title)
	if category == "" {
		category = "unknown"
	}
	completed, canceled := 0, 0
	if session.status == "COMPLETED" {
		completed = 1
	} else {
		canceled = 1
	}
	if _, err := tx.Exec(ctx, rollupSessionQuery, workspaceID, session.created.In(zone).Format("2006-01-02"), category, completed, canceled, attended); err != nil {
		return err
	}
	for _, query := range []string{deleteRequestEventsQuery, deleteSessionRequestsQuery,
		deleteSessionNotificationsQuery, deleteSessionParticipationQuery,
		deleteSessionJobsQuery, deleteSessionEventsQuery, deleteSessionQuery} {
		if _, err := tx.Exec(ctx, query, workspaceID, session.id); err != nil {
			return err
		}
	}
	return nil
}
