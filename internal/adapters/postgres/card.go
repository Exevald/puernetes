package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	cardLeaderKey       int64 = 70914623
	cardLeaderQuery           = `SELECT pg_try_advisory_lock($1)`
	cardUnlockQuery           = `SELECT pg_advisory_unlock($1)`
	claimCardEventQuery       = `WITH due AS (
		SELECT id FROM outbox_event WHERE (status='PENDING' OR (status='LEASED' AND lease_until<now()))
		AND (type LIKE 'TeaSession%' OR type LIKE 'TeaRequest%' OR type LIKE 'TeaPoll%' OR type LIKE 'Session%'
			OR type IN ('ParticipationChanged','AttendanceConfirmed','TeaSelected'))
		AND next_attempt_at<=now() ORDER BY occurred_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE outbox_event e SET status='LEASED',lease_until=now()+interval '30 seconds',attempts=attempts+1
	FROM due WHERE e.id=due.id RETURNING e.id,e.type,e.workspace_id,e.aggregate_id,e.aggregate_version,e.attempts,e.lease_until`
	finishCardEventQuery = `UPDATE outbox_event SET status=$2,lease_until=NULL,
		next_attempt_at=now()+$3::interval WHERE id=$1 AND status='LEASED' AND lease_until=$4`
	sessionCardMetaQuery = `SELECT COALESCE(u.display_name,''),w.timezone,s.card_applied_version
		FROM tea_session s JOIN app_user u ON u.id=s.master_id JOIN workspace w ON w.id=s.workspace_id
		WHERE s.workspace_id=$1 AND s.id=$2`
	sessionCardRefQuery = `UPDATE tea_session SET card_message_id=$3,card_applied_version=$4
		WHERE workspace_id=$1 AND id=$2 AND card_applied_version<=$4`
	requestCardQuery = `SELECT r.id,r.workspace_id,r.requester_id,r.chat_id,r.thread_id,r.tea_type,r.status,
		COALESCE(r.message_id,0),r.expires_at,r.version,COALESCE(u.display_name,''),w.timezone,r.card_applied_version
		FROM tea_request r JOIN app_user u ON u.id=r.requester_id JOIN workspace w ON w.id=r.workspace_id
		WHERE r.workspace_id=$1 AND r.id=$2`
	requestCardRefQuery = `UPDATE tea_request SET message_id=$3,card_applied_version=$4
		WHERE workspace_id=$1 AND id=$2 AND card_applied_version<=$4`
	claimTimerQuery = `WITH due AS (
		SELECT id FROM timer_job WHERE (status='PENDING' OR (status='LEASED' AND lease_until<now()))
		AND due_at<=now() AND next_attempt_at<=now() ORDER BY due_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE timer_job j SET status='LEASED',lease_until=now()+interval '30 seconds',attempts=attempts+1
	FROM due WHERE j.id=due.id RETURNING j.id,j.workspace_id,j.kind,j.resource_id,j.attempts,j.lease_until,
		j.generation,j.due_at,j.expires_at,j.session_id`
	lockRequestExpiryQuery = `SELECT status,expires_at,version FROM tea_request WHERE workspace_id=$1 AND id=$2 FOR UPDATE`
	expireRequestQuery     = `UPDATE tea_request SET status='EXPIRED',version=version+1
		WHERE workspace_id=$1 AND id=$2 AND status='OPEN'`
	finishTimerQuery = `UPDATE timer_job SET status=$2,lease_until=NULL,next_attempt_at=now()+$3::interval
		WHERE id=$1 AND status='LEASED' AND lease_until=$4 AND generation=$5`
	reminderContextQuery = `SELECT s.status,s.planned_at,s.chat_id,s.thread_id,w.timezone,
		w.ready_group_notification,w.quiet_enabled,w.quiet_start_minute,w.quiet_end_minute
		FROM timer_job j JOIN tea_session s ON s.workspace_id=j.workspace_id AND s.id=j.session_id
		JOIN workspace w ON w.id=j.workspace_id WHERE j.id=$1 AND j.generation=$2 AND j.status='LEASED' AND j.lease_until=$3`
	requeueFailedJobQuery = `UPDATE timer_job SET status='PENDING',attempts=0,next_attempt_at=now(),lease_until=NULL
		WHERE id=$1 AND status='FAILED' RETURNING id`
)

type CardEvent struct {
	ID, Type, WorkspaceID, AggregateID string
	Version                            int64
	Attempts                           int
	LeaseUntil                         time.Time
}

type SessionCard struct {
	Session              domain.Session
	Counts               sessionapp.Counts
	MasterName, Timezone string
	AppliedVersion       int64
}

type RequestCard struct {
	Request                 sessionapp.Request
	RequesterName, Timezone string
	AppliedVersion          int64
}

type TimerJob struct {
	ID, WorkspaceID, Kind, ResourceID string
	Attempts                          int
	LeaseUntil                        time.Time
	Generation                        int64
	DueAt                             time.Time
	ExpiresAt                         *time.Time
	SessionID                         *string
}

type Reminder struct {
	ChatID, ThreadID int64
	Text             string
}

type CardStore struct{ pool *pgxpool.Pool }

func NewCardStore(pool *pgxpool.Pool) *CardStore { return &CardStore{pool: pool} }

// Leadership serializes card edits across application instances without holding a transaction during Telegram I/O.
func (s *CardStore) Leadership(ctx context.Context) (release func(), acquired bool, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, err
	}
	if err := conn.QueryRow(ctx, cardLeaderQuery, cardLeaderKey).Scan(&acquired); err != nil {
		conn.Release()
		return nil, false, err
	}
	if !acquired {
		conn.Release()
		return nil, false, nil
	}
	release = func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, cardUnlockQuery, cardLeaderKey)
		conn.Release()
	}
	return release, true, nil
}

func (s *CardStore) ClaimEvent(ctx context.Context) (CardEvent, error) {
	var e CardEvent
	err := s.pool.QueryRow(ctx, claimCardEventQuery).Scan(&e.ID, &e.Type, &e.WorkspaceID, &e.AggregateID, &e.Version, &e.Attempts, &e.LeaseUntil)
	return e, err
}

func (s *CardStore) FinishEvent(ctx context.Context, e CardEvent, status string, delay time.Duration) error {
	tag, err := s.pool.Exec(ctx, finishCardEventQuery, e.ID, status, interval(delay), e.LeaseUntil)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return nil
}

func interval(delay time.Duration) string { return fmt.Sprintf("%f seconds", delay.Seconds()) }

func (s *CardStore) SessionCard(ctx context.Context, e CardEvent) (SessionCard, error) {
	var c SessionCard
	var err error
	c.Session, err = scanSession(s.pool.QueryRow(ctx, findSessionQuery, e.WorkspaceID, e.AggregateID))
	if err != nil {
		return c, err
	}
	err = s.pool.QueryRow(ctx, sessionCardMetaQuery, e.WorkspaceID, e.AggregateID).Scan(&c.MasterName, &c.Timezone, &c.AppliedVersion)
	if err != nil {
		return c, err
	}
	err = s.pool.QueryRow(ctx, countsQuery, e.AggregateID).Scan(&c.Counts.Going, &c.Counts.Later, &c.Counts.SaveCup, &c.Counts.Reserved)
	return c, err
}

func (s *CardStore) SaveSessionRef(ctx context.Context, e CardEvent, messageID, version int64) error {
	_, err := s.pool.Exec(ctx, sessionCardRefQuery, e.WorkspaceID, e.AggregateID, messageID, version)
	return err
}

func (s *CardStore) RequestCard(ctx context.Context, e CardEvent) (RequestCard, error) {
	var c RequestCard
	err := s.pool.QueryRow(ctx, requestCardQuery, e.WorkspaceID, e.AggregateID).Scan(&c.Request.ID, &c.Request.WorkspaceID,
		&c.Request.RequesterID, &c.Request.ChatID, &c.Request.ThreadID, &c.Request.TeaType, &c.Request.Status,
		&c.Request.MessageID, &c.Request.ExpiresAt, &c.Request.Version, &c.RequesterName, &c.Timezone, &c.AppliedVersion)
	return c, err
}

func (s *CardStore) SaveRequestRef(ctx context.Context, e CardEvent, messageID, version int64) error {
	_, err := s.pool.Exec(ctx, requestCardRefQuery, e.WorkspaceID, e.AggregateID, messageID, version)
	return err
}

func (s *CardStore) ClaimTimer(ctx context.Context) (TimerJob, error) {
	var j TimerJob
	err := s.pool.QueryRow(ctx, claimTimerQuery).Scan(&j.ID, &j.WorkspaceID, &j.Kind, &j.ResourceID, &j.Attempts, &j.LeaseUntil,
		&j.Generation, &j.DueAt, &j.ExpiresAt, &j.SessionID)
	return j, err
}

func (s *CardStore) ExpireRequest(ctx context.Context, j TimerJob, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var status string
	var expiresAt time.Time
	var version int64
	err = tx.QueryRow(ctx, lockRequestExpiryQuery, j.WorkspaceID, j.ResourceID).Scan(&status, &expiresAt, &version)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && status == "OPEN" && !now.Before(expiresAt) {
		if _, err = tx.Exec(ctx, expireRequestQuery, j.WorkspaceID, j.ResourceID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, insertEventQuery, "TeaRequestExpired", j.WorkspaceID, j.ResourceID, version+1, now, "timer:"+j.ID); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, finishTimerQuery, j.ID, "DONE", "0 seconds", j.LeaseUntil, j.Generation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return tx.Commit(ctx)
}

func (s *CardStore) RetryTimer(ctx context.Context, j TimerJob, delay time.Duration, terminal bool) error {
	status := "PENDING"
	if terminal {
		status = "FAILED"
	}
	_, err := s.pool.Exec(ctx, finishTimerQuery, j.ID, status, interval(delay), j.LeaseUntil, j.Generation)
	return err
}

func (s *CardStore) FinishTimer(ctx context.Context, j TimerJob, status string) error {
	tag, err := s.pool.Exec(ctx, finishTimerQuery, j.ID, status, "0 seconds", j.LeaseUntil, j.Generation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return nil
}

func (s *CardStore) Reminder(ctx context.Context, j TimerJob, now time.Time) (Reminder, bool, error) {
	var result Reminder
	if j.SessionID == nil || j.ExpiresAt == nil || now.After(*j.ExpiresAt) {
		return result, true, nil
	}
	var status, timezone string
	var plannedAt *time.Time
	var readyGroup, quietEnabled bool
	var quietStart, quietEnd int
	err := s.pool.QueryRow(ctx, reminderContextQuery, j.ID, j.Generation, j.LeaseUntil).Scan(&status, &plannedAt, &result.ChatID, &result.ThreadID,
		&timezone, &readyGroup, &quietEnabled, &quietStart, &quietEnd)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, true, nil
	}
	if err != nil {
		return result, false, err
	}
	zone, err := time.LoadLocation(timezone)
	if err != nil {
		return result, false, err
	}
	settings := sessionapp.GroupSettings{QuietEnabled: quietEnabled, QuietStartMinute: quietStart, QuietEndMinute: quietEnd}
	switch j.Kind {
	case "water", "brew", "pour":
		if status == string(domain.Completed) || status == string(domain.Canceled) || status == string(domain.Planned) {
			return result, true, nil
		}
		result.Text = map[string]string{"water": "🍵 Проверь чайник.", "brew": "🍵 Проверь заваривание.", "pour": "🍵 Время сливать пролив."}[j.Kind]
	case "planned_start":
		if status != string(domain.Planned) || plannedAt == nil || !plannedAt.Equal(j.DueAt) || sessionapp.IsQuiet(now, zone, settings) {
			return result, true, nil
		}
		result.Text = "🍵 Пора ставить воду. Чаепитие запланировано сейчас."
	case "ready_group":
		if status != string(domain.Ready) || !readyGroup || sessionapp.IsQuiet(now, zone, settings) {
			return result, true, nil
		}
		result.Text = "🍵 Чай готов."
	default:
		return result, false, errors.New("unknown timer kind")
	}
	return result, false, nil
}

func (s *CardStore) RequeueFailed(ctx context.Context, id string) error {
	var got string
	err := s.pool.QueryRow(ctx, requeueFailedJobQuery, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return sessionapp.ErrNotFound
	}
	return err
}
