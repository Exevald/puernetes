package postgres

import (
	"context"
	"errors"
	"fmt"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	workspaceQuery = `SELECT w.id FROM workspace w LEFT JOIN telegram_chat_alias a ON a.workspace_id=w.id
		WHERE (w.tg_chat_id=$1 OR a.old_chat_id=$1) AND ($2 OR w.enabled=true) LIMIT 1`
	createWorkspaceQuery = `INSERT INTO workspace(tg_chat_id,timezone) VALUES($1,$2) RETURNING id`
	bootstrapUserQuery   = `INSERT INTO app_user(tg_user_id) VALUES($1)
		ON CONFLICT(tg_user_id) DO UPDATE SET tg_user_id=EXCLUDED.tg_user_id RETURNING id`
	grantAdminQuery = `INSERT INTO membership(workspace_id,user_id,role) VALUES($1,$2,'ADMIN')
		ON CONFLICT(workspace_id,user_id) DO NOTHING`
	recordUpdateQuery = `INSERT INTO telegram_update(bot_id,update_id) VALUES($1,$2)
		ON CONFLICT DO NOTHING RETURNING update_id`
	upsertUserQuery = `INSERT INTO app_user(tg_user_id,display_name,private_chat_id) VALUES($1,$2,$3)
		ON CONFLICT(tg_user_id) DO UPDATE SET display_name=EXCLUDED.display_name,
		private_chat_id=COALESCE(EXCLUDED.private_chat_id,app_user.private_chat_id),
		dm_unreachable=CASE WHEN EXCLUDED.private_chat_id IS NOT NULL THEN false ELSE app_user.dm_unreachable END,
		updated_at=now() RETURNING id`
	migrateChatQuery = `UPDATE workspace SET tg_chat_id=$1 WHERE id=$2`
	chatAliasQuery   = `INSERT INTO telegram_chat_alias(old_chat_id,workspace_id) VALUES($1,$2)
		ON CONFLICT(old_chat_id) DO NOTHING`
	workspaceTitleQuery = `UPDATE workspace SET title=$2 WHERE id=$1`
	memberObservedQuery = `INSERT INTO membership(workspace_id,user_id,status,observed_at) VALUES($1,$2,$3,now())
		ON CONFLICT(workspace_id,user_id) DO UPDATE SET status=$3,observed_at=now()`
	settingsQuery = `SELECT w.id,w.title,w.tg_chat_id,m.dm_opt_in FROM membership m
		JOIN workspace w ON w.id=m.workspace_id WHERE m.user_id=$1 AND m.status='ACTIVE'
		AND m.observed_at IS NOT NULL AND w.enabled=true ORDER BY w.tg_chat_id`
	callbackMemberQuery = `SELECT EXISTS(SELECT 1 FROM app_user u JOIN membership m ON m.user_id=u.id
		JOIN workspace w ON w.id=m.workspace_id WHERE u.tg_user_id=$1 AND u.private_chat_id=$2
		AND m.workspace_id=$3 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true)`
	deactivateMemberQuery = `UPDATE membership SET status='INACTIVE' WHERE workspace_id=$1
		AND user_id=(SELECT id FROM app_user WHERE tg_user_id=$2)`
	setDMQuery = `UPDATE membership SET dm_opt_in=$1 WHERE workspace_id=$2
		AND user_id=(SELECT id FROM app_user WHERE tg_user_id=$3 AND private_chat_id=$4)`
	subscriptionQuery = `SELECT w.id,w.title,w.tg_chat_id,m.dm_opt_in,m.subscription_paused,
		m.subscription_events,m.subscription_categories,m.dm_quiet_enabled,
		m.dm_quiet_start_minute,m.dm_quiet_end_minute FROM membership m
		JOIN workspace w ON w.id=m.workspace_id WHERE m.user_id=$1 AND w.id=$2
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true`
	toggleEventQuery = `UPDATE membership SET subscription_events=CASE WHEN $3=ANY(subscription_events)
		THEN array_remove(subscription_events,$3) ELSE array_append(subscription_events,$3) END
		WHERE workspace_id=$1 AND user_id=$2 AND status='ACTIVE' AND observed_at IS NOT NULL`
	toggleCategoryQuery = `UPDATE membership SET subscription_categories=CASE
		WHEN $3='all' AND 'all'=ANY(subscription_categories) THEN '{}'::text[]
		WHEN $3='all' THEN ARRAY['all']::text[]
		WHEN $3=ANY(subscription_categories) THEN array_remove(subscription_categories,$3)
		ELSE array_append(array_remove(subscription_categories,'all'),$3) END
		WHERE workspace_id=$1 AND user_id=$2 AND status='ACTIVE' AND observed_at IS NOT NULL`
	togglePauseQuery = `UPDATE membership SET subscription_paused=NOT subscription_paused
		WHERE workspace_id=$1 AND user_id=$2 AND status='ACTIVE' AND observed_at IS NOT NULL`
	setSubscriptionQuietQuery = `UPDATE membership SET dm_quiet_enabled=$3,
		dm_quiet_start_minute=$4,dm_quiet_end_minute=$5 WHERE workspace_id=$1 AND user_id=$2
		AND status='ACTIVE' AND observed_at IS NOT NULL`
	userIDQuery       = `SELECT id FROM app_user WHERE tg_user_id=$1`
	callbackChatQuery = `SELECT w.tg_chat_id FROM app_user u JOIN membership m ON m.user_id=u.id
		JOIN workspace w ON w.id=m.workspace_id WHERE u.tg_user_id=$1 AND u.private_chat_id=$2
		AND w.id=$3 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true`
	workspaceEnabledQuery = `UPDATE workspace SET enabled=$1 WHERE id=$2`
	enqueueQuery          = `INSERT INTO telegram_outbound(bot_id,update_id,purpose,method,chat_id,message_thread_id,payload)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,0),$7) ON CONFLICT(bot_id,update_id,purpose) DO NOTHING`
)

type IdentityStore struct{ pool *pgxpool.Pool }

func NewIdentityStore(pool *pgxpool.Pool) *IdentityStore { return &IdentityStore{pool: pool} }

func (s *IdentityStore) Begin(ctx context.Context) (identity.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &identityTx{tx: tx}, nil
}

func (s *IdentityStore) CallbackChat(ctx context.Context, userID, privateChatID int64, workspaceID string) (int64, error) {
	var chatID int64
	err := s.pool.QueryRow(ctx, callbackChatQuery, userID, privateChatID, workspaceID).Scan(&chatID)
	return chatID, err
}

type identityTx struct{ tx pgx.Tx }

func (t *identityTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *identityTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (t *identityTx) Workspace(ctx context.Context, chatID int64, includeDisabled bool) (id string, found bool, err error) {
	err = t.tx.QueryRow(ctx, workspaceQuery, chatID, includeDisabled).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

func (t *identityTx) CreateWorkspace(ctx context.Context, chatID int64, zone string) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, createWorkspaceQuery, chatID, zone).Scan(&id)
	return id, err
}

func (t *identityTx) BootstrapUser(ctx context.Context, tgUserID int64) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, bootstrapUserQuery, tgUserID).Scan(&id)
	return id, err
}

func (t *identityTx) GrantAdmin(ctx context.Context, workspaceID, userID string) error {
	_, err := t.tx.Exec(ctx, grantAdminQuery, workspaceID, userID)
	return err
}

func (t *identityTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var inserted int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *identityTx) UpsertUser(ctx context.Context, tgUserID int64, name string, privateChatID *int64) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, upsertUserQuery, tgUserID, name, privateChatID).Scan(&id)
	return id, err
}

func (t *identityTx) MigrateChat(ctx context.Context, workspaceID string, oldChatID, newChatID int64) error {
	if _, err := t.tx.Exec(ctx, migrateChatQuery, newChatID, workspaceID); err != nil {
		return err
	}
	_, err := t.tx.Exec(ctx, chatAliasQuery, oldChatID, workspaceID)
	return err
}

func (t *identityTx) SetWorkspaceTitle(ctx context.Context, workspaceID, title string) error {
	_, err := t.tx.Exec(ctx, workspaceTitleQuery, workspaceID, title)
	return err
}

func (t *identityTx) ObserveMember(ctx context.Context, workspaceID, userID, status string) error {
	_, err := t.tx.Exec(ctx, memberObservedQuery, workspaceID, userID, status)
	return err
}

func (t *identityTx) Settings(ctx context.Context, userID string) ([]identity.Setting, error) {
	rows, err := t.tx.Query(ctx, settingsQuery, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var settings []identity.Setting
	for rows.Next() {
		var setting identity.Setting
		if err := rows.Scan(&setting.WorkspaceID, &setting.Title, &setting.ChatID, &setting.DMOptIn); err != nil {
			return nil, err
		}
		settings = append(settings, setting)
	}
	return settings, rows.Err()
}

func (t *identityTx) CallbackMember(ctx context.Context, userID, privateChatID int64, workspaceID string) (bool, error) {
	var allowed bool
	err := t.tx.QueryRow(ctx, callbackMemberQuery, userID, privateChatID, workspaceID).Scan(&allowed)
	return allowed, err
}

func (t *identityTx) DeactivateMember(ctx context.Context, workspaceID string, userID int64) error {
	_, err := t.tx.Exec(ctx, deactivateMemberQuery, workspaceID, userID)
	return err
}

func (t *identityTx) SetDM(ctx context.Context, workspaceID string, userID, privateChatID int64, enabled bool) error {
	tag, err := t.tx.Exec(ctx, setDMQuery, enabled, workspaceID, userID, privateChatID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("membership not found")
	}
	return nil
}

func (t *identityTx) Subscription(ctx context.Context, userID, workspaceID string) (identity.Subscription, error) {
	var s identity.Subscription
	err := t.tx.QueryRow(ctx, subscriptionQuery, userID, workspaceID).Scan(&s.WorkspaceID, &s.Title,
		&s.ChatID, &s.DMOptIn, &s.Paused, &s.Events, &s.Categories,
		&s.QuietEnabled, &s.QuietStart, &s.QuietEnd)
	return s, err
}

func (t *identityTx) ToggleSubscription(ctx context.Context, userID, workspaceID, kind, value string) error {
	query := toggleEventQuery
	args := []any{workspaceID, userID, value}
	switch kind {
	case "event":
	case "category":
		query = toggleCategoryQuery
	case "pause":
		query = togglePauseQuery
		args = args[:2]
	default:
		return fmt.Errorf("unknown subscription setting")
	}
	tag, err := t.tx.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("membership not found")
	}
	return nil
}

func (t *identityTx) SetSubscriptionQuiet(ctx context.Context, userID, workspaceID string, enabled bool, start, end int) error {
	tag, err := t.tx.Exec(ctx, setSubscriptionQuietQuery, workspaceID, userID, enabled, start, end)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("membership not found")
	}
	return nil
}

func (t *identityTx) UserID(ctx context.Context, tgUserID int64) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, userIDQuery, tgUserID).Scan(&id)
	return id, err
}

func (t *identityTx) SetWorkspaceEnabled(ctx context.Context, workspaceID string, enabled bool) error {
	_, err := t.tx.Exec(ctx, workspaceEnabledQuery, enabled, workspaceID)
	return err
}

func (t *identityTx) Enqueue(ctx context.Context, botID, updateID int64, purpose, method string, chatID, threadID int64, payload []byte) error {
	_, err := t.tx.Exec(ctx, enqueueQuery, botID, updateID, purpose, method, chatID, threadID, payload)
	return err
}
