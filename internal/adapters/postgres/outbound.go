package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	claimOutboundQuery = `WITH due AS (
		SELECT id FROM telegram_outbound WHERE (status='PENDING' OR (status='LEASED' AND lease_until<now()))
		AND next_attempt_at<=now() ORDER BY next_attempt_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE telegram_outbound o SET status='LEASED',lease_until=now()+interval '30 seconds',attempts=attempts+1
	FROM due WHERE o.id=due.id RETURNING o.id,o.chat_id,o.attempts,o.method,o.payload,o.lease_until`
	finishOutboundQuery = `UPDATE telegram_outbound SET status=$2,lease_until=NULL,
		next_attempt_at=now()+$3::interval,last_error=NULLIF($4,'')
		WHERE id=$1 AND status='LEASED' AND lease_until=$5`
	markUnreachableQuery      = `UPDATE app_user SET dm_unreachable=true WHERE private_chat_id=$1`
	migrateWorkspaceChatQuery = `UPDATE workspace SET tg_chat_id=$2 WHERE tg_chat_id=$1 RETURNING id`
	migrateAliasQuery         = `INSERT INTO telegram_chat_alias(old_chat_id,workspace_id) VALUES($1,$2)
		ON CONFLICT(old_chat_id) DO NOTHING`
	migrateOutboundQuery = `UPDATE telegram_outbound SET chat_id=$2,
		payload=jsonb_set(payload,'{chat_id}',to_jsonb($2::bigint)),status='PENDING',lease_until=NULL,
		next_attempt_at=now() WHERE id=$1 AND status='LEASED' AND lease_until=$3`
)

type OutboundItem struct {
	ID         string
	ChatID     int64
	Attempts   int
	Method     string
	Payload    []byte
	LeaseUntil time.Time
}

type OutboundStore struct{ pool *pgxpool.Pool }

func NewOutboundStore(pool *pgxpool.Pool) *OutboundStore { return &OutboundStore{pool: pool} }

func (s *OutboundStore) Claim(ctx context.Context) (OutboundItem, error) {
	var item OutboundItem
	err := s.pool.QueryRow(ctx, claimOutboundQuery).Scan(&item.ID, &item.ChatID, &item.Attempts,
		&item.Method, &item.Payload, &item.LeaseUntil)
	return item, err
}

func (s *OutboundStore) Finish(ctx context.Context, item OutboundItem, status string, delay time.Duration, reason string) error {
	tag, err := s.pool.Exec(ctx, finishOutboundQuery, item.ID, status,
		fmt.Sprintf("%d seconds", int64(delay.Seconds())), reason, item.LeaseUntil)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("outbound lease expired")
	}
	return nil
}

func (s *OutboundStore) MarkUnreachable(ctx context.Context, chatID int64) error {
	_, err := s.pool.Exec(ctx, markUnreachableQuery, chatID)
	return err
}

func (s *OutboundStore) MigrateChat(ctx context.Context, item OutboundItem, newChatID int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var workspaceID string
	err = tx.QueryRow(ctx, migrateWorkspaceChatQuery, item.ChatID, newChatID).Scan(&workspaceID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if _, err = tx.Exec(ctx, migrateAliasQuery, item.ChatID, workspaceID); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, migrateOutboundQuery, item.ID, newChatID, item.LeaseUntil)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("outbound lease expired")
	}
	return tx.Commit(ctx)
}
