package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/jackc/pgx/v5"
)

const (
	catalogExistingNamesQuery = `SELECT lower(btrim(name)) FROM tea_item WHERE workspace_id=$1
		AND lower(btrim(name))=ANY($2::text[])`
	catalogImportCreateQuery = `INSERT INTO tea_import_draft
		(workspace_id,actor_id,chat_id,items,errors,expires_at) VALUES($1,$2,$3,$4,$5,$6) RETURNING id`
	catalogImportFindQuery = `SELECT id,workspace_id,actor_id,chat_id,items,errors,status,result_item_ids,expires_at
		FROM tea_import_draft WHERE workspace_id=$1 AND id=$2 FOR UPDATE`
	catalogImportConfirmQuery = `UPDATE tea_import_draft SET status='CONFIRMED',result_item_ids=$3,
		confirmed_at=$4 WHERE workspace_id=$1 AND id=$2 AND status='DRAFT' AND expires_at>$4`
)

func (t *catalogTx) ExistingTeaNames(ctx context.Context, workspaceID string, names []string) (map[string]bool, error) {
	rows, err := t.tx.Query(ctx, catalogExistingNamesQuery, workspaceID, names)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		result[strings.ToLower(name)] = true
	}
	return result, rows.Err()
}

func (t *catalogTx) CreateImportDraft(ctx context.Context, draft catalogapp.ImportDraft) (catalogapp.ImportDraft, error) {
	items, err := json.Marshal(draft.Items)
	if err != nil {
		return draft, err
	}
	issues, err := json.Marshal(draft.Issues)
	if err != nil {
		return draft, err
	}
	err = t.tx.QueryRow(ctx, catalogImportCreateQuery, draft.WorkspaceID, draft.ActorID,
		draft.ChatID, items, issues, draft.ExpiresAt).Scan(&draft.ID)
	return draft, err
}

func (t *catalogTx) FindImportDraft(ctx context.Context, workspaceID, id string) (catalogapp.ImportDraft, error) {
	var draft catalogapp.ImportDraft
	var items, issues []byte
	err := t.tx.QueryRow(ctx, catalogImportFindQuery, workspaceID, id).Scan(&draft.ID, &draft.WorkspaceID,
		&draft.ActorID, &draft.ChatID, &items, &issues, &draft.Status, &draft.ResultItemIDs, &draft.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return draft, catalogapp.ErrNotFound
	}
	if err != nil {
		return draft, err
	}
	if err := json.Unmarshal(items, &draft.Items); err != nil {
		return draft, err
	}
	return draft, json.Unmarshal(issues, &draft.Issues)
}

func (t *catalogTx) ConfirmImportDraft(ctx context.Context, draft catalogapp.ImportDraft, itemIDs []string, now time.Time) error {
	tag, err := t.tx.Exec(ctx, catalogImportConfirmQuery, draft.WorkspaceID, draft.ID, itemIDs, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return catalogapp.ErrConflict
	}
	return nil
}
