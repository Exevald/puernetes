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
	proposalCreateQuery = `INSERT INTO tea_proposal(workspace_id,proposer_id,chat_id,thread_id,title,tea_item_id)
		VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::uuid) RETURNING id`
	proposalFindQuery = `SELECT id,workspace_id,proposer_id,chat_id,thread_id,title,
		COALESCE(tea_item_id::text,''),status,COALESCE(selected_session_id::text,''),version
		FROM tea_proposal WHERE workspace_id=$1 AND id=$2`
	proposalFindLockQuery = proposalFindQuery + ` FOR UPDATE`
	proposalCountQuery    = `SELECT count(*) FROM tea_proposal_vote WHERE proposal_id=$1`
	proposalListQuery     = `SELECT id FROM tea_proposal WHERE workspace_id=$1 AND chat_id=$2 AND thread_id=$3
		AND status='OPEN' ORDER BY created_at DESC,id LIMIT 10`
	proposalAddVoteQuery = `INSERT INTO tea_proposal_vote(workspace_id,proposal_id,voter_id)
		VALUES($1,$2,$3) ON CONFLICT(proposal_id,voter_id) DO NOTHING RETURNING voter_id`
	proposalRemoveVoteQuery = `DELETE FROM tea_proposal_vote WHERE workspace_id=$1 AND proposal_id=$2 AND voter_id=$3 RETURNING voter_id`
	proposalSaveQuery       = `UPDATE tea_proposal SET version=$3,status=$4,selected_session_id=NULLIF($5,'')::uuid
		WHERE workspace_id=$1 AND id=$2 AND version=$6`
	proposalEventQuery = `INSERT INTO outbox_event(type,schema_version,workspace_id,aggregate_id,
		aggregate_version,occurred_at,correlation_id,payload) VALUES($1,1,$2,$3,$4,$5,$6,'{}')
		ON CONFLICT(type,aggregate_id,aggregate_version) DO NOTHING`
)

func (t *pollTx) CreateProposal(ctx context.Context, p domain.Proposal) (domain.Proposal, error) {
	err := t.tx.QueryRow(ctx, proposalCreateQuery, p.WorkspaceID, p.ProposerID, p.ChatID, p.ThreadID, p.Title, p.TeaID).Scan(&p.ID)
	return p, err
}

func scanProposal(row pgx.Row) (domain.Proposal, error) {
	var p domain.Proposal
	err := row.Scan(&p.ID, &p.WorkspaceID, &p.ProposerID, &p.ChatID, &p.ThreadID, &p.Title, &p.TeaID,
		&p.Status, &p.SelectedSessionID, &p.Version)
	return p, err
}

func (t *pollTx) FindProposal(ctx context.Context, workspaceID, id string, lock bool) (domain.Proposal, error) {
	query := proposalFindQuery
	if lock {
		query = proposalFindLockQuery
	}
	p, err := scanProposal(t.tx.QueryRow(ctx, query, workspaceID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, pollapp.ErrNotFound
	}
	if err != nil {
		return p, err
	}
	err = t.tx.QueryRow(ctx, proposalCountQuery, id).Scan(&p.Votes)
	return p, err
}

func (t *pollTx) ListProposals(ctx context.Context, workspaceID string, chatID, threadID int64) ([]domain.Proposal, error) {
	rows, err := t.tx.Query(ctx, proposalListQuery, workspaceID, chatID, threadID)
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
	var proposals []domain.Proposal
	for _, id := range ids {
		p, err := t.FindProposal(ctx, workspaceID, id, false)
		if err != nil {
			return nil, err
		}
		proposals = append(proposals, p)
	}
	return proposals, nil
}

func (t *pollTx) ProposalVote(ctx context.Context, p domain.Proposal, voterID string, vote bool) (bool, error) {
	query := proposalAddVoteQuery
	if !vote {
		query = proposalRemoveVoteQuery
	}
	var id string
	err := t.tx.QueryRow(ctx, query, p.WorkspaceID, p.ID, voterID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *pollTx) SaveProposal(ctx context.Context, p domain.Proposal, previousVersion int64) error {
	tag, err := t.tx.Exec(ctx, proposalSaveQuery, p.WorkspaceID, p.ID, p.Version, p.Status, p.SelectedSessionID, previousVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return pollapp.ErrConflict
	}
	return nil
}

func (t *pollTx) ProposalEvent(ctx context.Context, typ string, p domain.Proposal, correlation string, now time.Time) error {
	_, err := t.tx.Exec(ctx, proposalEventQuery, typ, p.WorkspaceID, p.ID, p.Version, now, correlation)
	return err
}
