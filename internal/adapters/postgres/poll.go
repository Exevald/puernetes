package postgres

import (
	"context"
	"errors"
	"time"

	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	pollActorWorkspaceQuery = `SELECT id FROM workspace WHERE tg_chat_id=$1 AND enabled=true`
	pollActorExistingQuery  = `SELECT u.id,m.role FROM app_user u JOIN membership m ON m.user_id=u.id
		WHERE u.tg_user_id=$1 AND m.workspace_id=$2 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL`
	pollAvailableQuery = `SELECT id,name FROM tea_item WHERE workspace_id=$1 AND status='AVAILABLE'
		AND ($2='' OR lower(category)=lower($2)) ORDER BY name,id LIMIT 9`
	pollCatalogOptionQuery = `SELECT name FROM tea_item WHERE workspace_id=$1 AND id=$2 AND status='AVAILABLE'`
	pollCreateQuery        = `INSERT INTO tea_poll(workspace_id,creator_id,chat_id,thread_id,closes_at)
		VALUES($1,$2,$3,$4,$5) RETURNING id`
	pollCreateOptionQuery = `INSERT INTO tea_poll_option(workspace_id,poll_id,position,title,tea_item_id)
		VALUES($1,$2,$3,$4,NULLIF($5,'')::uuid)`
	pollFindQuery = `SELECT id,workspace_id,creator_id,chat_id,thread_id,status,closes_at,closed_at,
		COALESCE(winner_position,0),version,COALESCE(card_message_id,0),card_applied_version
		FROM tea_poll WHERE workspace_id=$1 AND id=$2`
	pollFindLockQuery = pollFindQuery + ` FOR UPDATE`
	pollOptionsQuery  = `SELECT o.position,o.title,COALESCE(o.tea_item_id::text,''),count(v.voter_id)
		FROM tea_poll_option o LEFT JOIN tea_vote v ON v.poll_id=o.poll_id AND v.position=o.position
		WHERE o.workspace_id=$1 AND o.poll_id=$2 GROUP BY o.position,o.title,o.tea_item_id ORDER BY o.position`
	pollListQuery = `SELECT id FROM tea_poll WHERE workspace_id=$1 ORDER BY created_at DESC,id LIMIT 20`
	pollVoteQuery = `INSERT INTO tea_vote(workspace_id,poll_id,voter_id,position) VALUES($1,$2,$3,$4)
		ON CONFLICT(poll_id,voter_id) DO UPDATE SET position=EXCLUDED.position,updated_at=now()
		WHERE tea_vote.position IS DISTINCT FROM EXCLUDED.position RETURNING position`
	pollSaveQuery = `UPDATE tea_poll SET status=$3,closed_at=$4,winner_position=NULLIF($5,0),version=$6
		WHERE workspace_id=$1 AND id=$2 AND version=$7`
	pollCloseJobQuery = `INSERT INTO timer_job(workspace_id,kind,resource_id,due_at,dedupe_key)
		VALUES($1,'poll_close',$2,$3,'poll_close:'||$2::uuid::text) ON CONFLICT(dedupe_key) DO NOTHING`
	pollEventQuery = `INSERT INTO outbox_event(type,schema_version,workspace_id,aggregate_id,
		aggregate_version,occurred_at,correlation_id,payload) VALUES($1,1,$2,$3,$4,$5,$6,'{}')
		ON CONFLICT(type,aggregate_id,aggregate_version) DO NOTHING`
	pollReplyQuery = `INSERT INTO telegram_outbound(bot_id,update_id,purpose,method,chat_id,message_thread_id,payload)
		VALUES($1,$2,'poll_reply','send',$3,NULLIF($4,0),$5) ON CONFLICT(bot_id,update_id,purpose) DO NOTHING`
)

type PollStore struct{ pool *pgxpool.Pool }

func NewPollStore(pool *pgxpool.Pool) *PollStore { return &PollStore{pool: pool} }

func (s *PollStore) Begin(ctx context.Context) (pollapp.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &pollTx{tx: tx}, nil
}

type pollTx struct{ tx pgx.Tx }

func (t *pollTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *pollTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (t *pollTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var id int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *pollTx) Actor(ctx context.Context, chatID, tgUserID int64, name string, observe bool) (pollapp.Actor, error) {
	var actor pollapp.Actor
	err := t.tx.QueryRow(ctx, pollActorWorkspaceQuery, chatID).Scan(&actor.WorkspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, pollapp.ErrNotFound
	}
	if err != nil {
		return actor, err
	}
	if observe {
		if err := t.tx.QueryRow(ctx, sessionObserveUserQuery, tgUserID, name).Scan(&actor.UserID); err != nil {
			return actor, err
		}
		return actor, t.tx.QueryRow(ctx, sessionObserveMemberQuery, actor.WorkspaceID, actor.UserID).Scan(&actor.Role)
	}
	err = t.tx.QueryRow(ctx, pollActorExistingQuery, tgUserID, actor.WorkspaceID).Scan(&actor.UserID, &actor.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, pollapp.ErrNotFound
	}
	return actor, err
}

func (t *pollTx) AvailableOptions(ctx context.Context, workspaceID, category string) ([]domain.Option, error) {
	rows, err := t.tx.Query(ctx, pollAvailableQuery, workspaceID, category)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var options []domain.Option
	for rows.Next() {
		var option domain.Option
		if err := rows.Scan(&option.TeaID, &option.Title); err != nil {
			return nil, err
		}
		option.Position = len(options) + 1
		options = append(options, option)
	}
	return options, rows.Err()
}

func (t *pollTx) CatalogOption(ctx context.Context, workspaceID, teaID string) (domain.Option, error) {
	var option domain.Option
	err := t.tx.QueryRow(ctx, pollCatalogOptionQuery, workspaceID, teaID).Scan(&option.Title)
	if errors.Is(err, pgx.ErrNoRows) {
		return option, pollapp.ErrNotFound
	}
	return option, err
}

func (t *pollTx) Create(ctx context.Context, poll domain.Poll) (domain.Poll, error) {
	err := t.tx.QueryRow(ctx, pollCreateQuery, poll.WorkspaceID, poll.CreatorID, poll.ChatID, poll.ThreadID, poll.ClosesAt).Scan(&poll.ID)
	if err != nil {
		return poll, err
	}
	for _, option := range poll.Options {
		if _, err := t.tx.Exec(ctx, pollCreateOptionQuery, poll.WorkspaceID, poll.ID, option.Position, option.Title, option.TeaID); err != nil {
			return poll, err
		}
	}
	return poll, nil
}

func scanPoll(row pgx.Row) (domain.Poll, error) {
	var poll domain.Poll
	err := row.Scan(&poll.ID, &poll.WorkspaceID, &poll.CreatorID, &poll.ChatID, &poll.ThreadID, &poll.Status,
		&poll.ClosesAt, &poll.ClosedAt, &poll.Winner, &poll.Version, &poll.MessageID, &poll.AppliedVersion)
	return poll, err
}

type pollQuerier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func pollOptions(ctx context.Context, db pollQuerier, workspaceID, pollID string) ([]domain.Option, error) {
	rows, err := db.Query(ctx, pollOptionsQuery, workspaceID, pollID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var options []domain.Option
	for rows.Next() {
		var option domain.Option
		if err := rows.Scan(&option.Position, &option.Title, &option.TeaID, &option.Votes); err != nil {
			return nil, err
		}
		options = append(options, option)
	}
	return options, rows.Err()
}

func (t *pollTx) Find(ctx context.Context, workspaceID, pollID string, lock bool) (domain.Poll, error) {
	query := pollFindQuery
	if lock {
		query = pollFindLockQuery
	}
	poll, err := scanPoll(t.tx.QueryRow(ctx, query, workspaceID, pollID))
	if errors.Is(err, pgx.ErrNoRows) {
		return poll, pollapp.ErrNotFound
	}
	if err != nil {
		return poll, err
	}
	poll.Options, err = pollOptions(ctx, t.tx, workspaceID, pollID)
	return poll, err
}

func (t *pollTx) List(ctx context.Context, workspaceID string) ([]domain.Poll, error) {
	rows, err := t.tx.Query(ctx, pollListQuery, workspaceID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	var polls []domain.Poll
	for _, id := range ids {
		poll, err := t.Find(ctx, workspaceID, id, false)
		if err != nil {
			return nil, err
		}
		polls = append(polls, poll)
	}
	return polls, nil
}

func (t *pollTx) Vote(ctx context.Context, poll domain.Poll, voterID string, position int) (bool, error) {
	var value int
	err := t.tx.QueryRow(ctx, pollVoteQuery, poll.WorkspaceID, poll.ID, voterID, position).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *pollTx) Save(ctx context.Context, poll domain.Poll, previousVersion int64) error {
	tag, err := t.tx.Exec(ctx, pollSaveQuery, poll.WorkspaceID, poll.ID, poll.Status, poll.ClosedAt, poll.Winner, poll.Version, previousVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pollapp.ErrConflict
	}
	return nil
}

func (t *pollTx) ScheduleClose(ctx context.Context, poll domain.Poll) error {
	_, err := t.tx.Exec(ctx, pollCloseJobQuery, poll.WorkspaceID, poll.ID, poll.ClosesAt)
	return err
}

func (t *pollTx) Event(ctx context.Context, typ string, poll domain.Poll, correlation string, now time.Time) error {
	_, err := t.tx.Exec(ctx, pollEventQuery, typ, poll.WorkspaceID, poll.ID, poll.Version, now, correlation)
	return err
}

func (t *pollTx) Reply(ctx context.Context, botID, updateID, chatID, threadID int64, payload []byte) error {
	_, err := t.tx.Exec(ctx, pollReplyQuery, botID, updateID, chatID, threadID, payload)
	return err
}
