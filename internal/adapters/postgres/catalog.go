package postgres

import (
	"context"
	"errors"
	"time"

	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	catalogActorWorkspaceQuery = `SELECT id FROM workspace WHERE tg_chat_id=$1 AND enabled=true`
	catalogActorMemberQuery    = `INSERT INTO membership(workspace_id,user_id,status,observed_at)
		VALUES($1,$2,'ACTIVE',now()) ON CONFLICT(workspace_id,user_id)
		DO UPDATE SET status='ACTIVE',observed_at=now() RETURNING role`
	catalogExistingActorQuery = `SELECT u.id,m.role FROM app_user u JOIN membership m ON m.user_id=u.id
		WHERE u.tg_user_id=$1 AND m.workspace_id=$2 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL`
	catalogFields = `id,workspace_id,name,category,tags,harvest_year,season,region,producer,
		description,source_url,photo_file_id,status,version`
	catalogFindQuery     = `SELECT ` + catalogFields + ` FROM tea_item WHERE workspace_id=$1 AND id=$2`
	catalogFindLockQuery = catalogFindQuery + ` FOR UPDATE`
	catalogListQuery     = `SELECT ` + catalogFields + ` FROM tea_item WHERE workspace_id=$1
		AND status<>'ARCHIVED' AND (NOT $3 OR status='AVAILABLE')
		AND ($2='' OR name ILIKE '%'||$2||'%' OR category ILIKE '%'||$2||'%'
		OR EXISTS (SELECT 1 FROM unnest(tags) AS tag(value) WHERE value ILIKE '%'||$2||'%'))
		ORDER BY name,id LIMIT $4 OFFSET $5`
	catalogEligibleQuery = `SELECT ` + catalogFields + ` FROM tea_item WHERE workspace_id=$1
		AND status='AVAILABLE' AND ($2='' OR lower(category)=lower($2)) ORDER BY id`
	catalogCreateQuery = `INSERT INTO tea_item(workspace_id,name,category,tags,harvest_year,season,region,
		producer,description,source_url,photo_file_id,created_by)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`
	catalogSaveDetailsQuery = `UPDATE tea_item SET name=$3,category=$4,tags=$5,harvest_year=$6,season=$7,
		region=$8,producer=$9,description=$10,source_url=$11,photo_file_id=$12,
		version=version+1,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND version=$13`
	catalogSaveStatusQuery = `UPDATE tea_item SET status=$3,version=$4,updated_at=now()
		WHERE workspace_id=$1 AND id=$2 AND version=$5`
	catalogAuditQuery = `INSERT INTO tea_availability_audit
		(workspace_id,tea_item_id,actor_id,old_status,new_status,reason,item_version)
		VALUES($1,$2,$3,$4,$5,$6,$7)`
	catalogEventQuery = `INSERT INTO outbox_event(type,schema_version,workspace_id,aggregate_id,
		aggregate_version,occurred_at,correlation_id,payload) VALUES($1,1,$2,$3,$4,$5,$6,'{}')
		ON CONFLICT(type,aggregate_id,aggregate_version) DO NOTHING`
	catalogReplyQuery = `INSERT INTO telegram_outbound(bot_id,update_id,purpose,method,chat_id,message_thread_id,payload)
		VALUES($1,$2,'catalog_reply','send',$3,NULLIF($4,0),$5)
		ON CONFLICT(bot_id,update_id,purpose) DO NOTHING`
)

type CatalogStore struct{ pool *pgxpool.Pool }

func NewCatalogStore(pool *pgxpool.Pool) *CatalogStore { return &CatalogStore{pool: pool} }

func (s *CatalogStore) Begin(ctx context.Context) (catalogapp.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &catalogTx{tx: tx}, nil
}

type catalogTx struct{ tx pgx.Tx }

func (t *catalogTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *catalogTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }

func (t *catalogTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var id int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *catalogTx) Actor(ctx context.Context, chatID, telegramID int64, name string, observe bool) (catalogapp.Actor, error) {
	var actor catalogapp.Actor
	err := t.tx.QueryRow(ctx, catalogActorWorkspaceQuery, chatID).Scan(&actor.WorkspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, catalogapp.ErrNotFound
	}
	if err != nil {
		return actor, err
	}
	if !observe {
		err = t.tx.QueryRow(ctx, catalogExistingActorQuery, telegramID, actor.WorkspaceID).Scan(&actor.UserID, &actor.Role)
		if errors.Is(err, pgx.ErrNoRows) {
			return actor, catalogapp.ErrNotFound
		}
		return actor, err
	}
	if err := t.tx.QueryRow(ctx, sessionObserveUserQuery, telegramID, name).Scan(&actor.UserID); err != nil {
		return actor, err
	}
	err = t.tx.QueryRow(ctx, catalogActorMemberQuery, actor.WorkspaceID, actor.UserID).Scan(&actor.Role)
	return actor, err
}

func catalogScan(row pgx.Row) (domain.Item, error) {
	var item domain.Item
	err := row.Scan(&item.ID, &item.WorkspaceID, &item.Name, &item.Category, &item.Tags,
		&item.HarvestYear, &item.Season, &item.Region, &item.Producer, &item.Description,
		&item.SourceURL, &item.PhotoFileID, &item.Status, &item.Version)
	return item, err
}

func (t *catalogTx) Find(ctx context.Context, workspaceID, id string, lock bool) (domain.Item, error) {
	query := catalogFindQuery
	if lock {
		query = catalogFindLockQuery
	}
	item, err := catalogScan(t.tx.QueryRow(ctx, query, workspaceID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, catalogapp.ErrNotFound
	}
	return item, err
}

func (t *catalogTx) List(ctx context.Context, workspaceID, query string, availableOnly bool, limit, offset int) ([]domain.Item, error) {
	rows, err := t.tx.Query(ctx, catalogListQuery, workspaceID, query, availableOnly, limit, offset)
	return catalogItems(rows, err)
}

func (t *catalogTx) Eligible(ctx context.Context, workspaceID, category string) ([]domain.Item, error) {
	rows, err := t.tx.Query(ctx, catalogEligibleQuery, workspaceID, category)
	return catalogItems(rows, err)
}

func catalogItems(rows pgx.Rows, err error) ([]domain.Item, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []domain.Item
	for rows.Next() {
		item, err := catalogScan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (t *catalogTx) Create(ctx context.Context, actor catalogapp.Actor, details domain.Details) (domain.Item, error) {
	item := domain.Item{WorkspaceID: actor.WorkspaceID, Details: details, Status: domain.Unavailable, Version: 1}
	if item.Tags == nil {
		item.Tags = []string{}
	}
	err := t.tx.QueryRow(ctx, catalogCreateQuery, actor.WorkspaceID, details.Name, details.Category,
		item.Tags, details.HarvestYear, details.Season, details.Region, details.Producer,
		details.Description, details.SourceURL, details.PhotoFileID, actor.UserID).Scan(&item.ID)
	return item, err
}

func (t *catalogTx) SaveDetails(ctx context.Context, item domain.Item, expectedVersion int64) error {
	if item.Tags == nil {
		item.Tags = []string{}
	}
	tag, err := t.tx.Exec(ctx, catalogSaveDetailsQuery, item.WorkspaceID, item.ID, item.Name,
		item.Category, item.Tags, item.HarvestYear, item.Season, item.Region, item.Producer,
		item.Description, item.SourceURL, item.PhotoFileID, expectedVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return catalogapp.ErrConflict
	}
	return nil
}

func (t *catalogTx) SaveStatus(ctx context.Context, item domain.Item, expectedVersion int64) error {
	tag, err := t.tx.Exec(ctx, catalogSaveStatusQuery, item.WorkspaceID, item.ID, item.Status, item.Version, expectedVersion)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return catalogapp.ErrConflict
	}
	return nil
}

func (t *catalogTx) AuditAvailability(ctx context.Context, actor catalogapp.Actor, item domain.Item, old domain.Status, reason string) error {
	_, err := t.tx.Exec(ctx, catalogAuditQuery, actor.WorkspaceID, item.ID, actor.UserID, old, item.Status, reason, item.Version)
	return err
}

func (t *catalogTx) Event(ctx context.Context, typ string, item domain.Item, correlation string, now time.Time) error {
	_, err := t.tx.Exec(ctx, catalogEventQuery, typ, item.WorkspaceID, item.ID, item.Version, now, correlation)
	return err
}

func (t *catalogTx) Reply(ctx context.Context, botID, updateID, chatID, threadID int64, payload []byte) error {
	_, err := t.tx.Exec(ctx, catalogReplyQuery, botID, updateID, chatID, threadID, payload)
	return err
}
