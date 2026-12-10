package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	facts "github.com/Exevald/puernetes/internal/facts/app"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	factSettingsQuery = `SELECT id,tg_chat_id,timezone,facts_enabled,facts_local_time_minute
		FROM workspace WHERE enabled=true ORDER BY id`
	factActorQuery = `SELECT w.id,w.tg_chat_id,w.timezone,w.facts_enabled,w.facts_local_time_minute,m.role
		FROM workspace w JOIN membership m ON m.workspace_id=w.id AND m.status='ACTIVE'
		JOIN app_user u ON u.id=m.user_id WHERE w.tg_chat_id=$1 AND u.tg_user_id=$2 AND w.enabled=true`
	factSetSettingQuery = `UPDATE workspace SET facts_enabled=$2,facts_local_time_minute=$3 WHERE id=$1`
	factInsertQuery     = `INSERT INTO fact(category,text_ru,source_url,source_id,content_hash)
		VALUES($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`
	factCountQuery       = `SELECT count(*) FILTER (WHERE category='TEA'),count(*) FILTER (WHERE category='CULTURE') FROM fact WHERE publishable=true`
	factDailyExistsQuery = `SELECT EXISTS(SELECT 1 FROM fact_delivery
		WHERE workspace_id=$1 AND local_date=$2 AND kind='DAILY')`
	factChoiceQuery = `SELECT f.id FROM fact f LEFT JOIN fact_delivery d
		ON d.fact_id=f.id AND d.workspace_id=$1 AND d.status IN ('PENDING','SENT','UNCERTAIN')
		WHERE f.publishable=true AND ($3='' OR f.category=$3)
		GROUP BY f.id ORDER BY max(d.local_date) ASC NULLS FIRST,
		md5(f.id::text || $1::text || $2::date::text) LIMIT 1`
	factTopicCountQuery = `SELECT count(*) FILTER (WHERE f.category='TEA'),count(*) FILTER (WHERE f.category='CULTURE')
		FROM fact_delivery d JOIN fact f ON f.id=d.fact_id WHERE d.workspace_id=$1 AND f.provider IS NOT NULL AND d.status IN ('PENDING','SENT','UNCERTAIN')`
	factDailyInsertQuery = `INSERT INTO fact_delivery(workspace_id,fact_id,local_date,kind)
		VALUES($1,$2,$3,'DAILY') ON CONFLICT DO NOTHING RETURNING id`
	factManualInsertQuery = `INSERT INTO fact_delivery(workspace_id,fact_id,local_date,kind,bot_id,update_id,thread_id)
		VALUES($1,$2,$3,'MANUAL',$4,$5,NULLIF($6,0)) ON CONFLICT DO NOTHING RETURNING id`
	factJobInsertQuery = `INSERT INTO timer_job(workspace_id,kind,resource_id,due_at,expires_at,dedupe_key)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(dedupe_key) DO NOTHING`
	factLoadQuery = `SELECT d.id,d.status,d.kind,d.local_date,w.tg_chat_id,COALESCE(d.thread_id,0),w.timezone,w.enabled,
		w.facts_enabled,f.text_ru,f.source_url,f.publishable FROM timer_job j
		JOIN fact_delivery d ON d.id=j.resource_id AND d.workspace_id=j.workspace_id
		JOIN fact f ON f.id=d.fact_id JOIN workspace w ON w.id=d.workspace_id
		WHERE j.id=$1 AND j.workspace_id=$2 AND j.resource_id=$3 AND j.generation=$4
		AND j.status='LEASED' AND j.lease_until=$5`
	factFinishDeliveryQuery = `UPDATE fact_delivery SET status=$2,sent_at=CASE WHEN $2='SENT' THEN $3 ELSE sent_at END,
		telegram_message_id=NULLIF($4,0) WHERE id=$1 AND status='PENDING'`
	factDueLockQuery      = `SELECT id FROM workspace WHERE id=$1 AND enabled=true FOR UPDATE`
	factReassignQuery     = `UPDATE fact_delivery SET fact_id=$2 WHERE id=$1 AND status='PENDING'`
	factDeliveryLockQuery = `SELECT f.publishable,d.local_date FROM fact_delivery d JOIN fact f ON f.id=d.fact_id WHERE d.id=$1 AND d.status='PENDING' FOR UPDATE OF d`
)

type FactStore struct{ pool *pgxpool.Pool }

func NewFactStore(pool *pgxpool.Pool) *FactStore { return &FactStore{pool: pool} }

func (s *FactStore) Begin(ctx context.Context) (facts.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &factTx{tx: tx}, nil
}

type factTx struct{ tx pgx.Tx }

func (t *factTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *factTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (t *factTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var id int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *factTx) ActorSetting(ctx context.Context, chatID, tgUserID int64) (facts.Setting, string, error) {
	var setting facts.Setting
	var role string
	err := t.tx.QueryRow(ctx, factActorQuery, chatID, tgUserID).Scan(&setting.WorkspaceID,
		&setting.ChatID, &setting.Timezone, &setting.Enabled, &setting.Minute, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return setting, "", facts.ErrNoWorkspace
	}
	return setting, role, err
}

func (t *factTx) UpdateSetting(ctx context.Context, workspaceID string, enabled bool, minute int) error {
	_, err := t.tx.Exec(ctx, factSetSettingQuery, workspaceID, enabled, minute)
	return err
}

func (t *factTx) ReserveManual(ctx context.Context, setting facts.Setting, botID, updateID, threadID int64, localDate, now time.Time) error {
	var lockedID string
	if err := t.tx.QueryRow(ctx, factDueLockQuery, setting.WorkspaceID).Scan(&lockedID); err != nil {
		return err
	}
	factID, err := chooseFact(ctx, t.tx, setting.WorkspaceID, localDate)
	if err != nil {
		return err
	}
	var id string
	err = t.tx.QueryRow(ctx, factManualInsertQuery, setting.WorkspaceID, factID, localDate, botID, updateID, threadID).Scan(&id)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx, factJobInsertQuery, setting.WorkspaceID, "manual_fact", id,
		now, now.Add(2*time.Hour), "manual_fact:"+id)
	return err
}

func (t *factTx) Reply(ctx context.Context, botID, updateID, chatID, threadID int64, message string) error {
	payload, err := json.Marshal(identity.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID, Text: message})
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(ctx, enqueueQuery, botID, updateID, "facts_reply", "send", chatID, threadID, payload)
	return err
}

func (s *FactStore) Settings(ctx context.Context) ([]facts.Setting, error) {
	rows, err := s.pool.Query(ctx, factSettingsQuery)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	settings := make([]facts.Setting, 0)
	for rows.Next() {
		var setting facts.Setting
		if err := rows.Scan(&setting.WorkspaceID, &setting.ChatID, &setting.Timezone, &setting.Enabled, &setting.Minute); err != nil {
			return nil, err
		}
		settings = append(settings, setting)
	}
	return settings, rows.Err()
}

func (s *FactStore) ReserveDaily(ctx context.Context, workspaceID string, localDate, due time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedID string
	if err := tx.QueryRow(ctx, factDueLockQuery, workspaceID).Scan(&lockedID); err != nil {
		return false, err
	}
	var existing bool
	if err := tx.QueryRow(ctx, factDailyExistsQuery,
		workspaceID, localDate).Scan(&existing); err != nil {
		return false, err
	}
	if existing {
		return false, tx.Commit(ctx)
	}
	var teaCount, cultureCount int
	if err := tx.QueryRow(ctx, factCountQuery).Scan(&teaCount, &cultureCount); err != nil {
		return false, err
	}
	if teaCount < 21 || cultureCount < 9 {
		return false, facts.ErrNoFact
	}
	factID, err := chooseFact(ctx, tx, workspaceID, localDate)
	if err != nil {
		return false, err
	}
	var id string
	if err := tx.QueryRow(ctx, factDailyInsertQuery, workspaceID, factID, localDate).Scan(&id); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, factJobInsertQuery, workspaceID, "daily_fact", id, due, due.Add(2*time.Hour),
		"daily_fact:"+workspaceID+":"+localDate.Format("2006-01-02")); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func chooseFact(ctx context.Context, tx pgx.Tx, workspaceID string, localDate time.Time) (string, error) {
	var tea, culture int
	if err := tx.QueryRow(ctx, factTopicCountQuery, workspaceID).Scan(&tea, &culture); err != nil {
		return "", err
	}
	topic := "TEA"
	if culture*10 < (tea+culture+1)*3 {
		topic = "CULTURE"
	}
	var id string
	err := tx.QueryRow(ctx, factChoiceQuery, workspaceID, localDate, topic).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, factChoiceQuery, workspaceID, localDate, "").Scan(&id)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", facts.ErrNoFact
	}
	return id, err
}

func (s *FactStore) InsertFact(ctx context.Context, c facts.Candidate, hash string) error {
	_, err := s.pool.Exec(ctx, factInsertQuery, c.Category, c.TextRU, c.SourceURL, c.SourceID, hash)
	return err
}

type FactMessage struct {
	ID, Status, Kind, Timezone, Text, SourceURL string
	ChatID, ThreadID                            int64
	LocalDate                                   time.Time
	WorkspaceEnabled, DailyEnabled              bool
	Publishable                                 bool
}

func (s *FactStore) LoadJob(ctx context.Context, job TimerJob) (FactMessage, error) {
	var message FactMessage
	err := s.pool.QueryRow(ctx, factLoadQuery, job.ID, job.WorkspaceID, job.ResourceID,
		job.Generation, job.LeaseUntil).Scan(&message.ID, &message.Status, &message.Kind,
		&message.LocalDate, &message.ChatID, &message.ThreadID, &message.Timezone, &message.WorkspaceEnabled,
		&message.DailyEnabled, &message.Text, &message.SourceURL, &message.Publishable)
	return message, err
}

func (s *FactStore) ReassignJob(ctx context.Context, job TimerJob) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var workspaceID string
	if err := tx.QueryRow(ctx, factDueLockQuery, job.WorkspaceID).Scan(&workspaceID); err != nil {
		return false, err
	}
	var publishable bool
	var localDate time.Time
	err = tx.QueryRow(ctx, factDeliveryLockQuery, job.ResourceID).Scan(&publishable, &localDate)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	if publishable {
		return true, tx.Commit(ctx)
	}
	id, err := chooseFact(ctx, tx, job.WorkspaceID, localDate)
	if errors.Is(err, facts.ErrNoFact) {
		return false, tx.Commit(ctx)
	}
	if err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, factReassignQuery, job.ResourceID, id); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

func (s *FactStore) FinishJob(ctx context.Context, job TimerJob, status string, messageID int64, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, finishTimerQuery, job.ID, "DONE", "0 seconds", job.LeaseUntil, job.Generation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return facts.ErrNoWorkspace
	}
	if _, err := tx.Exec(ctx, factFinishDeliveryQuery, job.ResourceID, status, now, messageID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
