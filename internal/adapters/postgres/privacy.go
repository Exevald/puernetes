package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

const (
	exportPersonalQuery = `SELECT jsonb_pretty(jsonb_build_object(
		'user',jsonb_build_object('telegram_id',u.tg_user_id,'display_name',u.display_name,'created_at',u.created_at),
		'membership',COALESCE((SELECT jsonb_agg(jsonb_build_object('workspace_id',m.workspace_id,
			'role',m.role,'status',m.status,'dm_opt_in',m.dm_opt_in,
			'subscription_events',m.subscription_events,'subscription_categories',m.subscription_categories,
			'subscription_paused',m.subscription_paused,'quiet_enabled',m.dm_quiet_enabled,
			'quiet_start',m.dm_quiet_start_minute,'quiet_end',m.dm_quiet_end_minute))
			FROM membership m WHERE m.user_id=u.id),'[]'::jsonb),
		'mastered_sessions',COALESCE((SELECT jsonb_agg(jsonb_build_object('id',s.id,'workspace_id',s.workspace_id,
			'title',s.title,'status',s.status,'created_at',s.created_at,'completed_at',s.completed_at))
			FROM tea_session s WHERE s.master_id=u.id),'[]'::jsonb),
		'participation',COALESCE((SELECT jsonb_agg(jsonb_build_object('session_id',p.session_id,
			'workspace_id',p.workspace_id,'rsvp',p.rsvp,'reserved_at',p.reserved_at,
			'attended_at',p.attended_at)) FROM participation p WHERE p.user_id=u.id),'[]'::jsonb),
		'tea_reviews',COALESCE((SELECT jsonb_agg(jsonb_build_object('session_id',r.session_id,
			'workspace_id',r.workspace_id,'tea_item_id',r.tea_item_id,'tea_name',r.tea_name,
			'score',r.score,'notes',r.notes,'tags',r.tags,'updated_at',r.updated_at))
			FROM tea_review r WHERE r.user_id=u.id),'[]'::jsonb),
		'tea_favorites',COALESCE((SELECT jsonb_agg(jsonb_build_object('tea_item_id',f.tea_item_id,
			'workspace_id',f.workspace_id,'created_at',f.created_at))
			FROM tea_favorite f WHERE f.user_id=u.id),'[]'::jsonb),
		'tea_requests',COALESCE((SELECT jsonb_agg(jsonb_build_object('id',r.id,'workspace_id',r.workspace_id,
			'status',r.status,'created_at',r.created_at)) FROM tea_request r
			WHERE r.requester_id=u.id OR r.accepted_by=u.id),'[]'::jsonb),
		'notification_deliveries',COALESCE((SELECT jsonb_agg(jsonb_build_object('session_id',d.session_id,
			'kind',d.kind,'status',d.status,'created_at',d.created_at))
			FROM notification_delivery d WHERE d.user_id=u.id),'[]'::jsonb),
		'audit',COALESCE((SELECT jsonb_agg(jsonb_build_object('workspace_id',a.workspace_id,
			'setting',a.setting,'old_value',a.old_value,'new_value',a.new_value,
			'changed_at',a.changed_at)) FROM workspace_audit a
			WHERE a.actor_id=u.id OR a.subject_id=u.id),'[]'::jsonb),
		'privacy_requests',COALESCE((SELECT jsonb_agg(jsonb_build_object('kind',p.kind,
			'status',p.status,'created_at',p.created_at)) FROM privacy_request p
			WHERE p.user_id=u.id),'[]'::jsonb)))
		FROM app_user u WHERE u.id=$1`
	createDeleteRequestQuery = `INSERT INTO privacy_request(user_id,kind,expires_at)
		VALUES($1,'DELETE',now()+interval '15 minutes') RETURNING id`
	lockDeleteRequestQuery = `SELECT p.user_id FROM privacy_request p JOIN app_user u ON u.id=p.user_id
		WHERE p.id=$1 AND p.kind='DELETE' AND p.status='PENDING' AND p.expires_at>now()
		AND u.tg_user_id=$2 AND u.private_chat_id=$3 FOR UPDATE OF p,u`
	anonymizeUserQuery = `UPDATE app_user SET tg_user_id=NULL,display_name='',private_chat_id=NULL,
		dm_unreachable=false,updated_at=now() WHERE id=$1`
	deletePersonalReviewsQuery   = `DELETE FROM tea_review WHERE user_id=$1`
	deletePersonalFavoritesQuery = `DELETE FROM tea_favorite WHERE user_id=$1`
	anonymizeMembershipQuery     = `UPDATE membership SET status='INACTIVE',dm_opt_in=false,
		subscription_events='{}',subscription_categories='{}',subscription_paused=true,observed_at=NULL
		WHERE user_id=$1`
	skipPersonalNotificationsQuery = `UPDATE notification_delivery SET status='SKIPPED',lease_until=NULL
		WHERE user_id=$1 AND status IN ('PENDING','LEASED')`
	clearPersonalOutboundQuery = `UPDATE telegram_outbound SET status='FAILED',payload='{}'::jsonb,last_error='personal data deleted',lease_until=NULL
		WHERE chat_id=$1 AND status IN ('PENDING','LEASED')`
	finishDeleteRequestQuery = `UPDATE privacy_request SET status='DONE' WHERE id=$1`
)

func (t *identityTx) ExportPersonalData(ctx context.Context, userID string) (string, error) {
	var result string
	err := t.tx.QueryRow(ctx, exportPersonalQuery, userID).Scan(&result)
	return result, err
}

func (t *identityTx) CreateDeleteRequest(ctx context.Context, userID string) (string, error) {
	var id string
	err := t.tx.QueryRow(ctx, createDeleteRequestQuery, userID).Scan(&id)
	return id, err
}

func (t *identityTx) ConfirmDeleteRequest(ctx context.Context, requestID string, telegramID, privateChatID int64) (bool, error) {
	var userID string
	err := t.tx.QueryRow(ctx, lockDeleteRequestQuery, requestID, telegramID, privateChatID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, operation := range []struct {
		query string
		arg   any
	}{
		{deletePersonalReviewsQuery, userID},
		{deletePersonalFavoritesQuery, userID},
		{anonymizeMembershipQuery, userID},
		{skipPersonalNotificationsQuery, userID},
		{clearPersonalOutboundQuery, privateChatID},
		{anonymizeUserQuery, userID},
		{finishDeleteRequestQuery, requestID},
	} {
		if _, err := t.tx.Exec(ctx, operation.query, operation.arg); err != nil {
			return false, err
		}
	}
	return true, nil
}
