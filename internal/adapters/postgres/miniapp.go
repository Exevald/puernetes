package postgres

import (
	"context"
	"errors"

	miniapp "github.com/Exevald/puernetes/internal/miniapp/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These SQL constants contain no credentials; the linter mistakes workspace membership checks for secrets.
// #nosec G101
const (
	miniAppWorkspacesQuery = `SELECT w.id,COALESCE(w.title,''),m.role,w.tg_chat_id FROM workspace w
		JOIN membership m ON m.workspace_id=w.id AND m.status='ACTIVE' AND m.observed_at IS NOT NULL
		JOIN app_user u ON u.id=m.user_id WHERE u.tg_user_id=$1 AND w.enabled=true ORDER BY w.id`
	miniAppWorkspaceQuery = `SELECT w.id,COALESCE(w.title,''),m.role,w.tg_chat_id FROM workspace w
		JOIN membership m ON m.workspace_id=w.id AND m.status='ACTIVE' AND m.observed_at IS NOT NULL
		JOIN app_user u ON u.id=m.user_id WHERE u.tg_user_id=$1 AND w.id=$2 AND w.enabled=true`
)

type MiniAppStore struct{ pool *pgxpool.Pool }

func NewMiniAppStore(pool *pgxpool.Pool) *MiniAppStore { return &MiniAppStore{pool: pool} }

func (s *MiniAppStore) Workspaces(ctx context.Context, telegramID int64) ([]miniapp.Workspace, error) {
	rows, err := s.pool.Query(ctx, miniAppWorkspacesQuery, telegramID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	workspaces := make([]miniapp.Workspace, 0)
	for rows.Next() {
		var workspace miniapp.Workspace
		if err := rows.Scan(&workspace.ID, &workspace.Title, &workspace.Role, &workspace.ChatID); err != nil {
			return nil, err
		}
		workspaces = append(workspaces, workspace)
	}
	return workspaces, rows.Err()
}

func (s *MiniAppStore) Workspace(ctx context.Context, telegramID int64, id string) (miniapp.Workspace, error) {
	var workspace miniapp.Workspace
	err := s.pool.QueryRow(ctx, miniAppWorkspaceQuery, telegramID, id).Scan(
		&workspace.ID, &workspace.Title, &workspace.Role, &workspace.ChatID)
	if errors.Is(err, pgx.ErrNoRows) {
		return workspace, miniapp.ErrNoAccess
	}
	return workspace, err
}
