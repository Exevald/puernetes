package postgres

import (
	"context"
	"errors"
	"time"

	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/jackc/pgx/v5"
)

const (
	pollCardRefQuery = `UPDATE tea_poll SET card_message_id=$3,card_applied_version=$4
		WHERE workspace_id=$1 AND id=$2 AND card_applied_version<=$4`
	pollCloseLockQuery = `SELECT id,workspace_id,creator_id,chat_id,thread_id,status,closes_at,closed_at,
		COALESCE(winner_position,0),version,COALESCE(card_message_id,0),card_applied_version
		FROM tea_poll WHERE workspace_id=$1 AND id=$2 FOR UPDATE`
)

func (s *CardStore) PollCard(ctx context.Context, e CardEvent) (domain.Poll, error) {
	poll, err := scanPoll(s.pool.QueryRow(ctx, pollFindQuery, e.WorkspaceID, e.AggregateID))
	if err != nil {
		return poll, err
	}
	poll.Options, err = pollOptions(ctx, s.pool, e.WorkspaceID, e.AggregateID)
	return poll, err
}

func (s *CardStore) SavePollRef(ctx context.Context, e CardEvent, messageID, version int64) error {
	_, err := s.pool.Exec(ctx, pollCardRefQuery, e.WorkspaceID, e.AggregateID, messageID, version)
	return err
}

func (s *CardStore) ClosePoll(ctx context.Context, job TimerJob, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := closeDuePoll(ctx, tx, job, now); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, finishTimerQuery, job.ID, "DONE", "0 seconds", job.LeaseUntil, job.Generation)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pollapp.ErrConflict
	}
	return tx.Commit(ctx)
}

func closeDuePoll(ctx context.Context, tx pgx.Tx, job TimerJob, now time.Time) error {
	poll, err := scanPoll(tx.QueryRow(ctx, pollCloseLockQuery, job.WorkspaceID, job.ResourceID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	poll.Options, err = pollOptions(ctx, tx, job.WorkspaceID, job.ResourceID)
	if err != nil {
		return err
	}
	previousVersion := poll.Version
	if !poll.Close(now) {
		return nil
	}
	tag, err := tx.Exec(ctx, pollSaveQuery, poll.WorkspaceID, poll.ID, poll.Status,
		poll.ClosedAt, poll.Winner, poll.Version, previousVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pollapp.ErrConflict
	}
	_, err = tx.Exec(ctx, pollEventQuery, "TeaPollClosed", poll.WorkspaceID, poll.ID,
		poll.Version, now, "timer:"+job.ID)
	return err
}
