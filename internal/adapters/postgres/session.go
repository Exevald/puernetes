package postgres

import (
	"context"
	"errors"
	"time"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	sessionWorkspaceQuery = `SELECT id,timezone,default_place FROM workspace WHERE tg_chat_id=$1 AND enabled=true`
	sessionActorQuery     = `SELECT u.id,m.role FROM app_user u JOIN membership m ON m.user_id=u.id
		WHERE u.tg_user_id=$1 AND m.workspace_id=$2 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL`
	sessionObserveUserQuery = `INSERT INTO app_user(tg_user_id,display_name) VALUES($1,$2)
		ON CONFLICT(tg_user_id) DO UPDATE SET display_name=EXCLUDED.display_name RETURNING id`
	sessionObserveMemberQuery = `INSERT INTO membership(workspace_id,user_id,status,observed_at)
		VALUES($1,$2,'ACTIVE',now()) ON CONFLICT(workspace_id,user_id)
		DO UPDATE SET status='ACTIVE',observed_at=now() RETURNING role`
	sessionFields = `id,workspace_id,master_id,chat_id,thread_id,title,COALESCE(tea_item_id::text,''),tea_type,format,place,status,capacity,
		planned_at,started_at,brewed_at,ready_at,completed_at,canceled_at,version,COALESCE(card_message_id,0)`
	findSessionQuery    = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1 AND id=$2`
	lockSessionQuery    = findSessionQuery + ` FOR UPDATE`
	activeByMasterQuery = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1 AND master_id=$2
		AND status IN ('PLANNED','PREPARING','BREWING','READY') ORDER BY created_at DESC`
	activeForAdminQuery = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1
		AND status IN ('PLANNED','PREPARING','BREWING','READY') ORDER BY created_at DESC LIMIT 20`
	currentSessionsQuery = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1
		AND status IN ('PREPARING','BREWING','READY') ORDER BY created_at DESC LIMIT 20`
	plannedSessionsQuery = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1
		AND status='PLANNED' ORDER BY planned_at,id LIMIT 20`
	lastCompletedQuery = `SELECT ` + sessionFields + ` FROM tea_session WHERE workspace_id=$1 AND master_id=$2
		AND status='COMPLETED' ORDER BY completed_at DESC LIMIT 1`
	createSessionQuery = `INSERT INTO tea_session(workspace_id,master_id,chat_id,thread_id,title,tea_item_id,tea_type,format,place,
		status,capacity,planned_at,started_at,ready_at,version)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::uuid,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`
	saveSessionQuery = `UPDATE tea_session SET title=$3,tea_item_id=NULLIF($4,'')::uuid,tea_type=$5,format=$6,place=$7,status=$8,capacity=$9,
		planned_at=$10,started_at=$11,brewed_at=$12,ready_at=$13,completed_at=$14,canceled_at=$15,
		version=$16,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND version=$16-1`
	participationQuery = `SELECT COALESCE(rsvp,''),attended_at IS NOT NULL FROM participation WHERE session_id=$1 AND user_id=$2`
	countsQuery        = `SELECT count(*) FILTER(WHERE rsvp='GOING'),count(*) FILTER(WHERE rsvp='LATER'),
		count(*) FILTER(WHERE rsvp='SAVE_CUP'),count(*) FILTER(WHERE rsvp IN ('GOING','LATER'))
		FROM participation WHERE session_id=$1`
	setParticipationQuery = `INSERT INTO participation(workspace_id,session_id,user_id,rsvp,reserved_at,attended_at)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(session_id,user_id) DO UPDATE SET
		rsvp=EXCLUDED.rsvp,reserved_at=EXCLUDED.reserved_at,
		attended_at=COALESCE(EXCLUDED.attended_at,participation.attended_at),updated_at=now()`
	createRequestQuery = `INSERT INTO tea_request(workspace_id,requester_id,chat_id,thread_id,tea_type,expires_at)
		VALUES($1,$2,$3,$4,$5,$6) RETURNING id`
	findRequestQuery = `SELECT id,workspace_id,requester_id,chat_id,thread_id,tea_type,status,
		COALESCE(message_id,0),expires_at,version FROM tea_request WHERE workspace_id=$1 AND id=$2 FOR UPDATE`
	acceptRequestQuery = `UPDATE tea_request SET status='ACCEPTED',accepted_by=$3,accepted_session_id=$4,
		version=version+1 WHERE workspace_id=$1 AND id=$2 AND status='OPEN' AND expires_at>$5 AND version=$6`
	cancelRequestQuery = `UPDATE tea_request SET status='CANCELED',version=version+1
		WHERE workspace_id=$1 AND id=$2 AND status='OPEN' AND version=$3`
	insertEventQuery = `INSERT INTO outbox_event(type,schema_version,workspace_id,aggregate_id,
		aggregate_version,occurred_at,correlation_id,payload) VALUES($1,1,$2,$3,$4,$5,$6,'{}')
		ON CONFLICT(type,aggregate_id,aggregate_version) DO NOTHING`
	sessionReplyQuery = `INSERT INTO telegram_outbound(bot_id,update_id,purpose,method,chat_id,message_thread_id,payload)
		VALUES($1,$2,$3,'send',$4,NULLIF($5,0),$6) ON CONFLICT(bot_id,update_id,purpose) DO NOTHING`
	scheduleExpiryQuery = `INSERT INTO timer_job(workspace_id,kind,resource_id,due_at,dedupe_key)
		VALUES($1,'request_expiry',$2,$3,'request_expiry:'||$2::uuid::text) ON CONFLICT(dedupe_key) DO NOTHING`
	scheduleSessionTimerQuery = `INSERT INTO timer_job(workspace_id,kind,resource_id,session_id,initiator_id,due_at,expires_at,dedupe_key)
		VALUES($1,$2,$3,$3,$4,$5,$6,$7) ON CONFLICT(dedupe_key) DO UPDATE SET
		due_at=EXCLUDED.due_at,expires_at=EXCLUDED.expires_at,initiator_id=EXCLUDED.initiator_id,
		generation=timer_job.generation+1,status='PENDING',attempts=0,lease_until=NULL,next_attempt_at=now()`
	cancelSessionTimerQuery = `UPDATE timer_job SET generation=generation+1,status='DONE',lease_until=NULL
		WHERE workspace_id=$1 AND session_id=$2 AND kind=$3 AND status IN ('PENDING','LEASED','FAILED')`
	cancelAllSessionTimersQuery = `UPDATE timer_job SET generation=generation+1,status='DONE',lease_until=NULL
		WHERE workspace_id=$1 AND session_id=$2 AND kind IN ('water','brew','pour','planned_start','ready_group')
		AND status IN ('PENDING','LEASED','FAILED')`
	cancelManualSessionTimersQuery = `UPDATE timer_job SET generation=generation+1,status='DONE',lease_until=NULL
		WHERE workspace_id=$1 AND session_id=$2 AND kind IN ('water','brew','pour','ready_group')
		AND status IN ('PENDING','LEASED','FAILED')`
	groupSettingsQuery = `SELECT ready_group_notification,quiet_enabled,quiet_start_minute,quiet_end_minute,water_preset_seconds,notification_version
		FROM workspace WHERE id=$1`
	setReadyGroupQuery = `UPDATE workspace SET ready_group_notification=$2,notification_version=notification_version+1 WHERE id=$1 RETURNING notification_version`
	setQuietHoursQuery = `UPDATE workspace SET quiet_enabled=$2,quiet_start_minute=$3,quiet_end_minute=$4,
		notification_version=notification_version+1 WHERE id=$1 RETURNING notification_version`
	setWaterPresetQuery      = `UPDATE workspace SET water_preset_seconds=$2,notification_version=notification_version+1 WHERE id=$1 RETURNING notification_version`
	availableCatalogTeaQuery = `SELECT id,name,category FROM tea_item WHERE workspace_id=$1 AND id=$2 AND status='AVAILABLE'`
	recipeInfusionsQuery     = `SELECT tea_item_id,infusion_seconds FROM tea_recipe
		WHERE workspace_id=$1 AND id=$2 AND (scope='SHARED' OR owner_id=$3)`
)

type SessionStore struct{ pool *pgxpool.Pool }

func NewSessionStore(pool *pgxpool.Pool) *SessionStore { return &SessionStore{pool: pool} }

func (s *SessionStore) Begin(ctx context.Context) (sessionapp.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &sessionTx{tx: tx}, nil
}

type sessionTx struct{ tx pgx.Tx }

func (t *sessionTx) Commit(ctx context.Context) error {
	return t.tx.Commit(ctx)
}

func (t *sessionTx) Rollback(ctx context.Context) error {
	return t.tx.Rollback(ctx)
}

func (t *sessionTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var id int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *sessionTx) Actor(ctx context.Context, chatID, tgUserID int64, name string, observe bool) (sessionapp.Actor, error) {
	var actor sessionapp.Actor
	err := t.tx.QueryRow(ctx, sessionWorkspaceQuery, chatID).Scan(&actor.WorkspaceID, &actor.Timezone, &actor.DefaultPlace)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, sessionapp.ErrNotFound
	}
	if err != nil {
		return actor, err
	}
	if observe {
		err = t.tx.QueryRow(ctx, sessionObserveUserQuery, tgUserID, name).Scan(&actor.UserID)
		if err != nil {
			return actor, err
		}
		err = t.tx.QueryRow(ctx, sessionObserveMemberQuery, actor.WorkspaceID, actor.UserID).Scan(&actor.Role)
		return actor, err
	}
	err = t.tx.QueryRow(ctx, sessionActorQuery, tgUserID, actor.WorkspaceID).Scan(&actor.UserID, &actor.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, sessionapp.ErrNotFound
	}
	return actor, err
}

func scanSession(row pgx.Row) (domain.Session, error) {
	var s domain.Session
	err := row.Scan(&s.ID, &s.Workspace, &s.Master, &s.ChatID, &s.ThreadID, &s.Title, &s.TeaItemID, &s.TeaType, &s.Format, &s.Place,
		&s.Status, &s.Capacity, &s.PlannedAt, &s.StartedAt, &s.BrewedAt, &s.ReadyAt, &s.CompletedAt, &s.CanceledAt, &s.Version, &s.CardMessageID)
	return s, err
}

func (t *sessionTx) FindSession(ctx context.Context, workspaceID, id string, lock bool) (domain.Session, error) {
	query := findSessionQuery
	if lock {
		query = lockSessionQuery
	}
	s, err := scanSession(t.tx.QueryRow(ctx, query, workspaceID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, sessionapp.ErrNotFound
	}
	return s, err
}

func (t *sessionTx) AvailableCatalogTea(ctx context.Context, workspaceID, teaID string) (sessionapp.CatalogTea, error) {
	var tea sessionapp.CatalogTea
	err := t.tx.QueryRow(ctx, availableCatalogTeaQuery, workspaceID, teaID).Scan(&tea.ID, &tea.Name, &tea.Category)
	if errors.Is(err, pgx.ErrNoRows) {
		return tea, sessionapp.ErrNotFound
	}
	return tea, err
}

func (t *sessionTx) RecipeInfusions(ctx context.Context, workspaceID, recipeID, actorID string) (teaIDResult string, secondsResult []int, queryErr error) {
	var teaID string
	var infusions []int
	err := t.tx.QueryRow(ctx, recipeInfusionsQuery, workspaceID, recipeID, actorID).Scan(&teaID, &infusions)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, sessionapp.ErrNotFound
	}
	return teaID, infusions, err
}

func (t *sessionTx) sessionList(ctx context.Context, query string, args ...any) ([]domain.Session, error) {
	rows, err := t.tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []domain.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

func (t *sessionTx) ActiveByMaster(ctx context.Context, workspaceID, masterID string) ([]domain.Session, error) {
	return t.sessionList(ctx, activeByMasterQuery, workspaceID, masterID)
}

func (t *sessionTx) ActiveForAdmin(ctx context.Context, workspaceID string) ([]domain.Session, error) {
	return t.sessionList(ctx, activeForAdminQuery, workspaceID)
}

func (t *sessionTx) CurrentSessions(ctx context.Context, workspaceID string) ([]domain.Session, error) {
	return t.sessionList(ctx, currentSessionsQuery, workspaceID)
}

func (t *sessionTx) PlannedSessions(ctx context.Context, workspaceID string) ([]domain.Session, error) {
	return t.sessionList(ctx, plannedSessionsQuery, workspaceID)
}

func (t *sessionTx) LastCompleted(ctx context.Context, workspaceID, masterID string) (domain.Session, error) {
	s, err := scanSession(t.tx.QueryRow(ctx, lastCompletedQuery, workspaceID, masterID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, sessionapp.ErrNotFound
	}
	return s, err
}

func (t *sessionTx) CreateSession(ctx context.Context, s *domain.Session) error {
	unit, err := t.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unit.Rollback(ctx) }()
	err = unit.QueryRow(ctx, createSessionQuery, s.Workspace, s.Master, s.ChatID, s.ThreadID, s.Title, s.TeaItemID, s.TeaType, s.Format, s.Place,
		s.Status, s.Capacity, s.PlannedAt, s.StartedAt, s.ReadyAt, s.Version).Scan(&s.ID)
	if err != nil {
		return conflict(err)
	}
	return unit.Commit(ctx)
}

func (t *sessionTx) SaveSession(ctx context.Context, s *domain.Session) error {
	tag, err := t.tx.Exec(ctx, saveSessionQuery, s.Workspace, s.ID, s.Title, s.TeaItemID, s.TeaType, s.Format, s.Place, s.Status, s.Capacity,
		s.PlannedAt, s.StartedAt, s.BrewedAt, s.ReadyAt, s.CompletedAt, s.CanceledAt, s.Version)
	if err != nil {
		return conflict(err)
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return nil
}

func conflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return sessionapp.ErrConflict
	}
	return err
}

func (t *sessionTx) Participation(ctx context.Context, sessionID, userID string) (sessionapp.Participation, error) {
	var p sessionapp.Participation
	err := t.tx.QueryRow(ctx, participationQuery, sessionID, userID).Scan(&p.RSVP, &p.Attended)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil
	}
	return p, err
}

func (t *sessionTx) Counts(ctx context.Context, sessionID string) (sessionapp.Counts, error) {
	var c sessionapp.Counts
	err := t.tx.QueryRow(ctx, countsQuery, sessionID).Scan(&c.Going, &c.Later, &c.SaveCup, &c.Reserved)
	return c, err
}

func (t *sessionTx) SetParticipation(ctx context.Context, workspaceID, sessionID, userID string, rsvp domain.RSVP, attended bool, now time.Time) error {
	var reservedAt, attendedAt *time.Time
	if rsvp.Reserves() {
		reservedAt = &now
	}
	if attended {
		attendedAt = &now
	}
	_, err := t.tx.Exec(ctx, setParticipationQuery, workspaceID, sessionID, userID, nilIfEmpty(string(rsvp)), reservedAt, attendedAt)
	return err
}

func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (t *sessionTx) CreateRequest(ctx context.Context, r *sessionapp.Request) error {
	return t.tx.QueryRow(ctx, createRequestQuery, r.WorkspaceID, r.RequesterID, r.ChatID, r.ThreadID, r.TeaType, r.ExpiresAt).Scan(&r.ID)
}

func (t *sessionTx) FindRequest(ctx context.Context, workspaceID, id string) (sessionapp.Request, error) {
	var r sessionapp.Request
	err := t.tx.QueryRow(ctx, findRequestQuery, workspaceID, id).Scan(&r.ID, &r.WorkspaceID, &r.RequesterID, &r.ChatID, &r.ThreadID,
		&r.TeaType, &r.Status, &r.MessageID, &r.ExpiresAt, &r.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, sessionapp.ErrNotFound
	}
	return r, err
}

func (t *sessionTx) AcceptRequest(ctx context.Context, r sessionapp.Request, userID, sessionID string, now time.Time) error {
	tag, err := t.tx.Exec(ctx, acceptRequestQuery, r.WorkspaceID, r.ID, userID, sessionID, now, r.Version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return nil
}

func (t *sessionTx) CancelRequest(ctx context.Context, r sessionapp.Request) error {
	tag, err := t.tx.Exec(ctx, cancelRequestQuery, r.WorkspaceID, r.ID, r.Version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return sessionapp.ErrConflict
	}
	return nil
}

func (t *sessionTx) Event(ctx context.Context, typ, workspaceID, aggregateID string, version int64, correlation string, now time.Time) error {
	_, err := t.tx.Exec(ctx, insertEventQuery, typ, workspaceID, aggregateID, version, now, correlation)
	return err
}

func (t *sessionTx) Reply(ctx context.Context, botID, updateID int64, purpose string, chatID, threadID int64, payload []byte) error {
	_, err := t.tx.Exec(ctx, sessionReplyQuery, botID, updateID, purpose, chatID, threadID, payload)
	return err
}

func (t *sessionTx) ScheduleExpiry(ctx context.Context, workspaceID, requestID string, due time.Time) error {
	_, err := t.tx.Exec(ctx, scheduleExpiryQuery, workspaceID, requestID, due)
	return err
}

func (t *sessionTx) ScheduleTimer(ctx context.Context, s domain.Session, initiatorID, kind string, duration time.Duration, now time.Time) error {
	due := now.Add(duration)
	return t.upsertSessionTimer(ctx, s, initiatorID, kind, due, due.Add(2*time.Minute))
}

func (t *sessionTx) upsertSessionTimer(ctx context.Context, s domain.Session, initiatorID, kind string, due, expires time.Time) error {
	key := "session:" + s.ID + ":" + kind
	_, err := t.tx.Exec(ctx, scheduleSessionTimerQuery, s.Workspace, kind, s.ID, nilIfEmpty(initiatorID), due, expires, key)
	return err
}

func (t *sessionTx) CancelTimer(ctx context.Context, s domain.Session, kind string) (bool, error) {
	tag, err := t.tx.Exec(ctx, cancelSessionTimerQuery, s.Workspace, s.ID, kind)
	return tag.RowsAffected() > 0, err
}

func (t *sessionTx) SyncSessionJobs(ctx context.Context, s domain.Session, event string, now time.Time) error {
	if s.Status == domain.Completed || s.Status == domain.Canceled {
		_, err := t.tx.Exec(ctx, cancelAllSessionTimersQuery, s.Workspace, s.ID)
		return err
	}
	if event == "SessionRescheduled" {
		if _, err := t.tx.Exec(ctx, cancelManualSessionTimersQuery, s.Workspace, s.ID); err != nil {
			return err
		}
	}
	if s.Status == domain.Planned && s.PlannedAt != nil && (event == "TeaSessionCreated" || event == "SessionRescheduled") {
		return t.upsertSessionTimer(ctx, s, "", "planned_start", *s.PlannedAt, s.PlannedAt.Add(10*time.Minute))
	}
	if s.Status != domain.Planned {
		if _, err := t.tx.Exec(ctx, cancelSessionTimerQuery, s.Workspace, s.ID, "planned_start"); err != nil {
			return err
		}
	}
	if s.Status == domain.Ready && (event == "TeaSessionReady" || event == "TeaSessionStatusChanged") {
		settings, err := t.GroupSettings(ctx, s.Workspace)
		if err != nil {
			return err
		}
		if settings.ReadyGroup {
			return t.upsertSessionTimer(ctx, s, "", "ready_group", now, now.Add(5*time.Minute))
		}
	}
	return nil
}

func (t *sessionTx) GroupSettings(ctx context.Context, workspaceID string) (sessionapp.GroupSettings, error) {
	var s sessionapp.GroupSettings
	err := t.tx.QueryRow(ctx, groupSettingsQuery, workspaceID).Scan(&s.ReadyGroup, &s.QuietEnabled, &s.QuietStartMinute, &s.QuietEndMinute, &s.WaterPresetSeconds, &s.Version)
	return s, err
}

func (t *sessionTx) SetReadyGroup(ctx context.Context, workspaceID string, enabled bool) (int64, error) {
	var version int64
	err := t.tx.QueryRow(ctx, setReadyGroupQuery, workspaceID, enabled).Scan(&version)
	return version, err
}

func (t *sessionTx) SetQuietHours(ctx context.Context, workspaceID string, enabled bool, start, end int) (int64, error) {
	var version int64
	err := t.tx.QueryRow(ctx, setQuietHoursQuery, workspaceID, enabled, start, end).Scan(&version)
	return version, err
}

func (t *sessionTx) SetWaterPreset(ctx context.Context, workspaceID string, seconds int) (int64, error) {
	var version int64
	err := t.tx.QueryRow(ctx, setWaterPresetQuery, workspaceID, seconds).Scan(&version)
	return version, err
}

var _ sessionapp.Store = (*SessionStore)(nil)
var _ sessionapp.Tx = (*sessionTx)(nil)
