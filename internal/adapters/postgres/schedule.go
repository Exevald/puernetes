package postgres

import (
	"context"
	"errors"
	"time"

	scheduleapp "github.com/Exevald/puernetes/internal/schedule/app"
	"github.com/Exevald/puernetes/internal/schedule/domain"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	sessiondomain "github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	insertScheduleRuleQuery = `INSERT INTO schedule_rule
		(workspace_id,master_id,chat_id,thread_id,title,tea_type,place,timezone,
		local_time_minutes,weekdays_mask,duration_minutes,capacity)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`
	scheduleRuleFields = `r.id,r.workspace_id,r.master_id,r.chat_id,r.thread_id,r.title,r.tea_type,r.place,
		r.timezone,r.local_time_minutes,r.weekdays_mask,r.duration_minutes,r.capacity,r.enabled,r.version`
	listScheduleRulesQuery = `SELECT ` + scheduleRuleFields + ` FROM schedule_rule r
		WHERE r.workspace_id=$1 AND r.enabled=true ORDER BY r.local_time_minutes,r.id`
	sessionScheduleRulesQuery = `SELECT id,title,timezone,local_time_minutes,weekdays_mask
		FROM schedule_rule WHERE workspace_id=$1 AND enabled=true
		ORDER BY local_time_minutes,id LIMIT 20`
	activeScheduleRefsQuery = `SELECT r.workspace_id,r.id FROM schedule_rule r
		JOIN workspace w ON w.id=r.workspace_id WHERE r.enabled=true AND w.enabled=true ORDER BY r.workspace_id,r.id`
	lockScheduleRuleQuery = `SELECT ` + scheduleRuleFields + ` FROM schedule_rule r
		JOIN workspace w ON w.id=r.workspace_id
		WHERE r.workspace_id=$1 AND r.id=$2 AND w.enabled=true FOR UPDATE OF r`
	findScheduleOccurrenceQuery = `SELECT EXISTS(SELECT 1 FROM schedule_occurrence
		WHERE schedule_rule_id=$1 AND occurrence_key=$2)`
	offScheduleCandidatesQuery = `SELECT o.id,s.id,s.workspace_id,s.master_id,s.chat_id,s.thread_id,
		s.title,s.tea_type,s.format,s.place,s.status,s.capacity,s.planned_at,s.started_at,
		s.brewed_at,s.ready_at,s.completed_at,s.canceled_at,s.version,COALESCE(s.card_message_id,0)
		FROM schedule_occurrence o JOIN tea_session s
		ON s.workspace_id=o.workspace_id AND s.id=o.session_id
		WHERE o.workspace_id=$1 AND o.schedule_rule_id=$2 AND o.status='SCHEDULED'
		AND s.status='PLANNED' AND s.planned_at>$3
		ORDER BY s.id FOR UPDATE OF o,s`
	scheduleHasBookingQuery = `SELECT EXISTS(SELECT 1 FROM participation
		WHERE workspace_id=$1 AND session_id=$2 AND rsvp IN ('GOING','LATER'))`
	disableScheduleRuleQuery = `UPDATE schedule_rule SET enabled=false,version=version+1
		WHERE workspace_id=$1 AND id=$2 AND version=$3 AND enabled=true`
	cancelScheduleOccurrenceQuery = `UPDATE schedule_occurrence SET status='CANCELED'
		WHERE workspace_id=$1 AND id=$2 AND status='SCHEDULED'`
	insertScheduleOccurrenceQuery = `INSERT INTO schedule_occurrence
		(workspace_id,schedule_rule_id,occurrence_key,session_id,scheduled_at)
		VALUES($1,$2,$3,$4,$5)`
)

type ScheduleStore struct{ pool *pgxpool.Pool }

func NewScheduleStore(pool *pgxpool.Pool) *ScheduleStore { return &ScheduleStore{pool: pool} }

func (s *ScheduleStore) Begin(ctx context.Context) (scheduleapp.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &scheduleTx{tx: tx}, nil
}

func (s *ScheduleStore) ActiveRuleRefs(ctx context.Context) ([]scheduleapp.RuleRef, error) {
	rows, err := s.pool.Query(ctx, activeScheduleRefsQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []scheduleapp.RuleRef
	for rows.Next() {
		var ref scheduleapp.RuleRef
		if err := rows.Scan(&ref.WorkspaceID, &ref.ID); err != nil {
			return nil, err
		}
		result = append(result, ref)
	}
	return result, rows.Err()
}

type scheduleTx struct{ tx pgx.Tx }

func (t *scheduleTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *scheduleTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (t *scheduleTx) Actor(ctx context.Context, chatID, telegramUserID int64, name string, observe bool) (scheduleapp.Actor, error) {
	actor, err := (&sessionTx{tx: t.tx}).Actor(ctx, chatID, telegramUserID, name, observe)
	if errors.Is(err, sessionapp.ErrNotFound) {
		return scheduleapp.Actor{}, scheduleapp.ErrNotFound
	}
	return scheduleapp.Actor{WorkspaceID: actor.WorkspaceID, UserID: actor.UserID, Role: actor.Role,
		Timezone: actor.Timezone, DefaultPlace: actor.DefaultPlace}, err
}

func (t *scheduleTx) OffCandidates(ctx context.Context, workspaceID, ruleID string, now time.Time) ([]scheduleapp.OffCandidate, error) {
	rows, err := t.tx.Query(ctx, offScheduleCandidatesQuery, workspaceID, ruleID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var candidates []scheduleapp.OffCandidate
	for rows.Next() {
		var candidate scheduleapp.OffCandidate
		s := &candidate.Session
		if err := rows.Scan(&candidate.OccurrenceID, &s.ID, &s.Workspace, &s.Master,
			&s.ChatID, &s.ThreadID, &s.Title, &s.TeaType, &s.Format, &s.Place,
			&s.Status, &s.Capacity, &s.PlannedAt, &s.StartedAt, &s.BrewedAt,
			&s.ReadyAt, &s.CompletedAt, &s.CanceledAt, &s.Version, &s.CardMessageID); err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, rows.Err()
}

func (t *scheduleTx) HasBooking(ctx context.Context, workspaceID, sessionID string) (bool, error) {
	var booked bool
	err := t.tx.QueryRow(ctx, scheduleHasBookingQuery, workspaceID, sessionID).Scan(&booked)
	return booked, err
}

func (t *scheduleTx) DisableRule(ctx context.Context, rule domain.Rule, oldVersion int64) error {
	tag, err := t.tx.Exec(ctx, disableScheduleRuleQuery, rule.WorkspaceID, rule.ID, oldVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrRuleConflict
	}
	return nil
}

func (t *scheduleTx) CancelOccurrence(ctx context.Context, workspaceID, occurrenceID string) error {
	tag, err := t.tx.Exec(ctx, cancelScheduleOccurrenceQuery, workspaceID, occurrenceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return domain.ErrRuleConflict
	}
	return nil
}

func (t *scheduleTx) SaveSession(ctx context.Context, session *sessiondomain.Session) error {
	return (&sessionTx{tx: t.tx}).SaveSession(ctx, session)
}

func (t *scheduleTx) SyncSessionJobs(ctx context.Context, session sessiondomain.Session, event string, now time.Time) error {
	return (&sessionTx{tx: t.tx}).SyncSessionJobs(ctx, session, event, now)
}

func (t *scheduleTx) CreateRule(ctx context.Context, r *domain.Rule) error {
	return t.tx.QueryRow(ctx, insertScheduleRuleQuery, r.WorkspaceID, r.MasterID,
		r.ChatID, r.ThreadID, r.Title, r.TeaType, r.Place, r.Timezone,
		r.LocalTimeMinutes, r.WeekdaysMask, r.DurationMinutes, r.Capacity).Scan(&r.ID)
}

func scanScheduleRule(row pgx.Row) (domain.Rule, error) {
	var r domain.Rule
	err := row.Scan(&r.ID, &r.WorkspaceID, &r.MasterID, &r.ChatID, &r.ThreadID,
		&r.Title, &r.TeaType, &r.Place, &r.Timezone, &r.LocalTimeMinutes,
		&r.WeekdaysMask, &r.DurationMinutes, &r.Capacity, &r.Enabled, &r.Version)
	return r, err
}

func (t *scheduleTx) Rules(ctx context.Context, workspaceID string) ([]domain.Rule, error) {
	rows, err := t.tx.Query(ctx, listScheduleRulesQuery, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rules []domain.Rule
	for rows.Next() {
		rule, err := scanScheduleRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

func (t *sessionTx) ScheduleRules(ctx context.Context, workspaceID string) ([]sessionapp.ScheduleRulePreview, error) {
	rows, err := t.tx.Query(ctx, sessionScheduleRulesQuery, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rules []sessionapp.ScheduleRulePreview
	for rows.Next() {
		var rule sessionapp.ScheduleRulePreview
		if err := rows.Scan(&rule.ID, &rule.Title, &rule.Timezone, &rule.LocalTimeMinutes, &rule.WeekdaysMask); err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

func (t *scheduleTx) RuleForUpdate(ctx context.Context, ref scheduleapp.RuleRef) (domain.Rule, error) {
	rule, err := scanScheduleRule(t.tx.QueryRow(ctx, lockScheduleRuleQuery, ref.WorkspaceID, ref.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return rule, scheduleapp.ErrNotFound
	}
	return rule, err
}

func (t *scheduleTx) CreateOccurrence(ctx context.Context, rule domain.Rule, occurrence domain.Occurrence, now time.Time) (bool, error) {
	var exists bool
	if err := t.tx.QueryRow(ctx, findScheduleOccurrenceQuery, rule.ID, occurrence.Key).Scan(&exists); err != nil || exists {
		return false, err
	}
	session := sessiondomain.Session{Workspace: rule.WorkspaceID, Master: rule.MasterID,
		ChatID: rule.ChatID, ThreadID: rule.ThreadID, Title: rule.Title, TeaType: rule.TeaType,
		Place: rule.Place, Format: "unspecified", Status: sessiondomain.Planned,
		Capacity: rule.Capacity, PlannedAt: &occurrence.Start, Version: 1}
	sessionStore := &sessionTx{tx: t.tx}
	if err := sessionStore.CreateSession(ctx, &session); err != nil {
		return false, err
	}
	if _, err := t.tx.Exec(ctx, insertScheduleOccurrenceQuery, rule.WorkspaceID, rule.ID,
		occurrence.Key, session.ID, occurrence.Start); err != nil {
		return false, err
	}
	if err := sessionStore.Event(ctx, "ScheduleOccurrenceMaterialized", rule.WorkspaceID, session.ID, 1,
		rule.ID+":"+occurrence.Key, now); err != nil {
		return false, err
	}
	return true, nil
}

func (t *scheduleTx) Event(ctx context.Context, typ, workspaceID, aggregateID string, version int64, correlation string, now time.Time) error {
	return (&sessionTx{tx: t.tx}).Event(ctx, typ, workspaceID, aggregateID, version, correlation, now)
}

func (t *scheduleTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	return (&sessionTx{tx: t.tx}).RecordUpdate(ctx, botID, updateID)
}

func (t *scheduleTx) Reply(ctx context.Context, botID, updateID int64, purpose string, chatID, threadID int64, payload []byte) error {
	return (&sessionTx{tx: t.tx}).Reply(ctx, botID, updateID, purpose, chatID, threadID, payload)
}
