package postgres

import (
	"context"
	"errors"
	"time"

	tasting "github.com/Exevald/puernetes/internal/tasting/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	tastingUserQuery = `UPDATE app_user u SET private_chat_id=$2 WHERE u.tg_user_id=$1
		AND EXISTS(SELECT 1 FROM membership m JOIN workspace w ON w.id=m.workspace_id
		WHERE m.user_id=u.id AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true) RETURNING u.id`
	tastingGroupQuery = `SELECT w.id FROM workspace w JOIN membership m ON m.workspace_id=w.id
		JOIN app_user u ON u.id=m.user_id WHERE w.tg_chat_id=$1 AND u.tg_user_id=$2
		AND w.enabled=true AND m.status='ACTIVE' AND m.observed_at IS NOT NULL`
	tastingWorkspacesQuery = `SELECT w.id,COALESCE(NULLIF(w.title,''),'Чайная группа') FROM workspace w
		JOIN membership m ON m.workspace_id=w.id WHERE m.user_id=$1 AND m.status='ACTIVE'
		AND m.observed_at IS NOT NULL AND w.enabled=true ORDER BY w.title,w.id`
	tastingSessionFields = `s.id,s.workspace_id,COALESCE(NULLIF(w.title,''),'Чайная группа'),s.title,s.status,
		COALESCE(s.tea_item_id::text,''),s.ready_at,s.completed_at,COALESCE(r.score,0),COALESCE(r.notes,''),COALESCE(r.tags,'{}')`
	tastingEligibleQuery = `SELECT ` + tastingSessionFields + ` FROM tea_session s
		JOIN workspace w ON w.id=s.workspace_id JOIN participation p ON p.session_id=s.id AND p.user_id=$1
		JOIN membership m ON m.workspace_id=s.workspace_id AND m.user_id=$1
		LEFT JOIN tea_review r ON r.session_id=s.id AND r.user_id=$1
		WHERE p.attended_at IS NOT NULL AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true
		AND ((s.status='READY' AND s.ready_at<=$2 AND s.ready_at>$2::timestamptz-interval '7 days')
		OR (s.status='COMPLETED' AND s.completed_at<=$2 AND s.completed_at>$2::timestamptz-interval '7 days'))
		ORDER BY COALESCE(s.completed_at,s.ready_at) DESC LIMIT 10`
	tastingSessionQuery = `SELECT ` + tastingSessionFields + ` FROM tea_session s
		JOIN workspace w ON w.id=s.workspace_id JOIN participation p ON p.session_id=s.id AND p.user_id=$1
		JOIN membership m ON m.workspace_id=s.workspace_id AND m.user_id=$1
		LEFT JOIN tea_review r ON r.session_id=s.id AND r.user_id=$1
		WHERE s.id=$2 AND p.attended_at IS NOT NULL AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true
		AND ((s.status='READY' AND s.ready_at<=$3 AND s.ready_at>$3::timestamptz-interval '7 days')
		OR (s.status='COMPLETED' AND s.completed_at<=$3 AND s.completed_at>$3::timestamptz-interval '7 days')) FOR UPDATE OF s`
	tastingSaveReviewQuery = `INSERT INTO tea_review(workspace_id,session_id,user_id,tea_item_id,tea_name,score)
		VALUES($1,$2,$3,NULLIF($4,'')::uuid,$5,$6) ON CONFLICT(session_id,user_id)
		DO UPDATE SET score=EXCLUDED.score,updated_at=now()`
	tastingDeleteReviewQuery = `DELETE FROM tea_review WHERE session_id=$1 AND user_id=$2`
	tastingSetNotesQuery     = `UPDATE tea_review SET notes=CASE WHEN $3 THEN $4 ELSE notes END,
		tags=CASE WHEN $5 THEN $6 ELSE tags END,updated_at=now() WHERE session_id=$1 AND user_id=$2`
	tastingProfileAccessQuery = `SELECT COALESCE(NULLIF(w.title,''),'Чайная группа') FROM membership m JOIN workspace w ON w.id=m.workspace_id
		WHERE m.workspace_id=$1 AND m.user_id=$2 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true`
	tastingVisitedQuery = `SELECT count(DISTINCT s.tea_item_id),
		COALESCE(array_agg(DISTINCT t.category) FILTER (WHERE t.category<>''),'{}'),
		COALESCE(array_agg(DISTINCT t.region) FILTER (WHERE t.region<>''),'{}')
		FROM participation p JOIN tea_session s ON s.id=p.session_id AND s.workspace_id=p.workspace_id
		LEFT JOIN tea_item t ON t.id=s.tea_item_id AND t.workspace_id=s.workspace_id
		WHERE p.workspace_id=$1 AND p.user_id=$2 AND p.attended_at IS NOT NULL`
	tastingReviewsQuery = `SELECT r.session_id,r.tea_name,r.score,p.attended_at FROM tea_review r
		JOIN participation p ON p.session_id=r.session_id AND p.user_id=r.user_id
		WHERE r.workspace_id=$1 AND r.user_id=$2 ORDER BY p.attended_at DESC,r.session_id LIMIT 6 OFFSET $3`
	tastingVisitsQuery = `SELECT s.title,p.attended_at FROM participation p JOIN tea_session s
		ON s.id=p.session_id AND s.workspace_id=p.workspace_id
		WHERE p.workspace_id=$1 AND p.user_id=$2 AND p.attended_at IS NOT NULL
		ORDER BY p.attended_at DESC,s.id LIMIT 6 OFFSET $3`
	tastingTeasQuery = `SELECT t.id,t.name,f.tea_item_id IS NOT NULL FROM tea_item t
		LEFT JOIN tea_favorite f ON f.tea_item_id=t.id AND f.user_id=$2
		WHERE t.workspace_id=$1 AND (t.status='AVAILABLE' OR f.tea_item_id IS NOT NULL)
		ORDER BY f.tea_item_id IS NOT NULL DESC,t.name,t.id LIMIT 6 OFFSET $3`
	tastingFavoriteTeaQuery = `SELECT t.workspace_id FROM tea_item t JOIN membership m ON m.workspace_id=t.workspace_id
		JOIN workspace w ON w.id=t.workspace_id WHERE t.id=$1 AND m.user_id=$2
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true FOR UPDATE OF t`
	tastingFavoriteExistsQuery = `SELECT EXISTS(SELECT 1 FROM tea_favorite WHERE tea_item_id=$1 AND user_id=$2)`
	tastingFavoriteAddQuery    = `INSERT INTO tea_favorite(workspace_id,tea_item_id,user_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`
	tastingFavoriteDeleteQuery = `DELETE FROM tea_favorite WHERE tea_item_id=$1 AND user_id=$2`
	tastingTopQuery            = `SELECT t.name,round(avg(r.score)::numeric,1)::float8,count(*) FROM tea_review r
		JOIN tea_item t ON t.id=r.tea_item_id AND t.workspace_id=r.workspace_id
		WHERE r.workspace_id=$1 GROUP BY t.id,t.name HAVING count(*)>=3
		ORDER BY avg(r.score) DESC,count(*) DESC,t.name LIMIT 10`
	tastingReplyQuery = `INSERT INTO telegram_outbound(bot_id,update_id,purpose,method,chat_id,payload)
		VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(bot_id,update_id,purpose) DO NOTHING`
)

type TastingStore struct{ pool *pgxpool.Pool }

func NewTastingStore(pool *pgxpool.Pool) *TastingStore { return &TastingStore{pool: pool} }
func (s *TastingStore) Begin(ctx context.Context) (tasting.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &tastingTx{tx: tx}, nil
}

type tastingTx struct{ tx pgx.Tx }

func (t *tastingTx) Commit(ctx context.Context) error   { return t.tx.Commit(ctx) }
func (t *tastingTx) Rollback(ctx context.Context) error { return t.tx.Rollback(ctx) }
func (t *tastingTx) RecordUpdate(ctx context.Context, botID, updateID int64) (bool, error) {
	var id int64
	err := t.tx.QueryRow(ctx, recordUpdateQuery, botID, updateID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
func (t *tastingTx) User(ctx context.Context, telegramID, chatID int64) (string, error) {
	if telegramID != chatID {
		return "", tasting.ErrAccess
	}
	var id string
	err := t.tx.QueryRow(ctx, tastingUserQuery, telegramID, chatID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", tasting.ErrAccess
	}
	return id, err
}
func (t *tastingTx) Group(ctx context.Context, chatID, telegramID int64) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, tastingGroupQuery, chatID, telegramID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", tasting.ErrAccess
	}
	return id, err
}
func (t *tastingTx) Workspaces(ctx context.Context, userID string) ([]tasting.Workspace, error) {
	rows, err := t.tx.Query(ctx, tastingWorkspacesQuery, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []tasting.Workspace
	for rows.Next() {
		var item tasting.Workspace
		if err := rows.Scan(&item.ID, &item.Title); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
func scanTastingSession(row pgx.Row) (tasting.Session, error) {
	var item tasting.Session
	err := row.Scan(&item.ID, &item.WorkspaceID, &item.Group, &item.Title, &item.Status, &item.TeaItemID, &item.ReadyAt, &item.CompletedAt, &item.Score, &item.Notes, &item.Tags)
	return item, err
}
func (t *tastingTx) Eligible(ctx context.Context, userID string, now time.Time) ([]tasting.Session, error) {
	rows, err := t.tx.Query(ctx, tastingEligibleQuery, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []tasting.Session
	for rows.Next() {
		item, err := scanTastingSession(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
func (t *tastingTx) Session(ctx context.Context, userID, sessionID string, now time.Time) (tasting.Session, error) {
	item, err := scanTastingSession(t.tx.QueryRow(ctx, tastingSessionQuery, userID, sessionID, now))
	if errors.Is(err, pgx.ErrNoRows) {
		return item, tasting.ErrSession
	}
	return item, err
}
func (t *tastingTx) SaveReview(ctx context.Context, userID, sessionID string, item tasting.Session, score int) error {
	if item.Title == "" {
		item.Title = "Чай пока не выбран"
	}
	_, err := t.tx.Exec(ctx, tastingSaveReviewQuery, item.WorkspaceID, sessionID, userID, item.TeaItemID, item.Title, score)
	return err
}
func (t *tastingTx) DeleteReview(ctx context.Context, userID, sessionID string) error {
	_, err := t.tx.Exec(ctx, tastingDeleteReviewQuery, sessionID, userID)
	return err
}
func (t *tastingTx) SetNotes(ctx context.Context, userID, sessionID, notes string, tags []string) error {
	setText := tags == nil
	setTags := tags != nil
	if tags == nil {
		tags = []string{}
	}
	tag, err := t.tx.Exec(ctx, tastingSetNotesQuery, sessionID, userID, setText, notes, setTags, tags)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return tasting.ErrReview
	}
	return nil
}
func (t *tastingTx) Profile(ctx context.Context, userID, workspaceID string, page int) (tasting.Profile, error) {
	var profile tasting.Profile
	err := t.tx.QueryRow(ctx, tastingProfileAccessQuery, workspaceID, userID).Scan(&profile.Group)
	if errors.Is(err, pgx.ErrNoRows) {
		return profile, tasting.ErrAccess
	}
	if err != nil {
		return profile, err
	}
	if err := t.tx.QueryRow(ctx, tastingVisitedQuery, workspaceID, userID).Scan(&profile.Visited, &profile.Categories, &profile.Regions); err != nil {
		return profile, err
	}
	offset := page * tasting.ProfilePageSize
	rows, err := t.tx.Query(ctx, tastingReviewsQuery, workspaceID, userID, offset)
	if err != nil {
		return profile, err
	}
	for rows.Next() {
		var item tasting.Review
		if err := rows.Scan(&item.SessionID, &item.Title, &item.Score, &item.AttendedAt); err != nil {
			rows.Close()
			return profile, err
		}
		profile.Reviews = append(profile.Reviews, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return profile, err
	}
	if len(profile.Reviews) > tasting.ProfilePageSize {
		profile.HasMore = true
		profile.Reviews = profile.Reviews[:tasting.ProfilePageSize]
	}
	rows, err = t.tx.Query(ctx, tastingVisitsQuery, workspaceID, userID, offset)
	if err != nil {
		return profile, err
	}
	for rows.Next() {
		var item tasting.Visit
		if err := rows.Scan(&item.Title, &item.AttendedAt); err != nil {
			rows.Close()
			return profile, err
		}
		profile.Visits = append(profile.Visits, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return profile, err
	}
	if len(profile.Visits) > tasting.ProfilePageSize {
		profile.HasMore = true
		profile.Visits = profile.Visits[:tasting.ProfilePageSize]
	}
	rows, err = t.tx.Query(ctx, tastingTeasQuery, workspaceID, userID, offset)
	if err != nil {
		return profile, err
	}
	defer rows.Close()
	for rows.Next() {
		var item tasting.Tea
		if err := rows.Scan(&item.ID, &item.Name, &item.Favorite); err != nil {
			return profile, err
		}
		profile.Teas = append(profile.Teas, item)
	}
	if err := rows.Err(); err != nil {
		return profile, err
	}
	if len(profile.Teas) > tasting.ProfilePageSize {
		profile.HasMore = true
		profile.Teas = profile.Teas[:tasting.ProfilePageSize]
	}
	return profile, nil
}
func (t *tastingTx) ToggleFavorite(ctx context.Context, userID, teaID string) (string, error) {
	var workspaceID string
	err := t.tx.QueryRow(ctx, tastingFavoriteTeaQuery, teaID, userID).Scan(&workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", tasting.ErrAccess
	}
	if err != nil {
		return "", err
	}
	var exists bool
	if err := t.tx.QueryRow(ctx, tastingFavoriteExistsQuery, teaID, userID).Scan(&exists); err != nil {
		return "", err
	}
	query := tastingFavoriteAddQuery
	args := []any{workspaceID, teaID, userID}
	if exists {
		query = tastingFavoriteDeleteQuery
		args = []any{teaID, userID}
	}
	_, err = t.tx.Exec(ctx, query, args...)
	return workspaceID, err
}
func (t *tastingTx) Top(ctx context.Context, workspaceID string) ([]tasting.TopItem, error) {
	rows, err := t.tx.Query(ctx, tastingTopQuery, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []tasting.TopItem
	for rows.Next() {
		var item tasting.TopItem
		if err := rows.Scan(&item.Name, &item.Average, &item.Count); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}
func (t *tastingTx) Reply(ctx context.Context, botID, updateID int64, purpose, method string, chatID int64, payload []byte) error {
	_, err := t.tx.Exec(ctx, tastingReplyQuery, botID, updateID, purpose, method, chatID, payload)
	return err
}
