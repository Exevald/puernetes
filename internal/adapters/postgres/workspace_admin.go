package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const (
	workspaceSettingsLockQuery = `SELECT timezone,default_place,dm_notifications_enabled,retention_days,nlp_mode
		FROM workspace WHERE id=$1 AND enabled=true FOR UPDATE`
	setTimezoneQuery = `UPDATE workspace SET timezone=$2,settings_version=settings_version+1
		WHERE id=$1 RETURNING settings_version`
	setDefaultPlaceQuery = `UPDATE workspace SET default_place=$2,settings_version=settings_version+1
		WHERE id=$1 RETURNING settings_version`
	setDMFlagQuery = `UPDATE workspace SET dm_notifications_enabled=$2::boolean,settings_version=settings_version+1
		WHERE id=$1 RETURNING settings_version`
	setRetentionQuery = `UPDATE workspace SET retention_days=$2::integer,settings_version=settings_version+1
		WHERE id=$1 RETURNING settings_version`
	setNLPModeQuery = `UPDATE workspace SET nlp_mode=$2,settings_version=settings_version+1
		WHERE id=$1 RETURNING settings_version`
	memberRoleLockQuery = `SELECT m.role,m.user_id FROM membership m JOIN app_user u ON u.id=m.user_id
		WHERE m.workspace_id=$1 AND u.tg_user_id=$2 AND m.status='ACTIVE' AND m.observed_at IS NOT NULL FOR UPDATE`
	adminCountQuery     = `SELECT count(*) FROM membership WHERE workspace_id=$1 AND role='ADMIN' AND status='ACTIVE'`
	setMemberRoleQuery  = `UPDATE membership SET role=$3 WHERE workspace_id=$1 AND user_id=$2`
	workspaceAuditQuery = `INSERT INTO workspace_audit(workspace_id,actor_id,subject_id,setting,old_value,new_value)
		VALUES($1,$2,NULLIF($3,'')::uuid,$4,$5,$6)`
	workspaceRoleLockQuery        = `SELECT id FROM workspace WHERE id=$1 FOR UPDATE`
	incrementSettingsVersionQuery = `UPDATE workspace SET settings_version=settings_version+1 WHERE id=$1 RETURNING settings_version`
)

func (t *sessionTx) WorkspaceSetting(ctx context.Context, workspaceID, key, value string) (old string, version int64, err error) {
	var timezone, place string
	var dm bool
	var retention int
	var nlpMode string
	err = t.tx.QueryRow(ctx, workspaceSettingsLockQuery, workspaceID).Scan(&timezone, &place, &dm, &retention, &nlpMode)
	if err != nil {
		return "", 0, err
	}
	query := ""
	switch key {
	case "timezone":
		old, query = timezone, setTimezoneQuery
	case "default_place":
		old, query = place, setDefaultPlaceQuery
	case "dm_enabled":
		old, query = fmt.Sprint(dm), setDMFlagQuery
	case "retention_days":
		old, query = fmt.Sprint(retention), setRetentionQuery
	case "nlp_mode":
		old, query = nlpMode, setNLPModeQuery
	default:
		return "", 0, errors.New("unknown workspace setting")
	}
	if old == value {
		return old, 0, nil
	}
	err = t.tx.QueryRow(ctx, query, workspaceID, value).Scan(&version)
	return old, version, err
}

func (t *sessionTx) SetMemberRole(ctx context.Context, workspaceID string, telegramID int64, role string) (old, userID string, version int64, err error) {
	var lockedID string
	if err := t.tx.QueryRow(ctx, workspaceRoleLockQuery, workspaceID).Scan(&lockedID); err != nil {
		return "", "", 0, err
	}
	err = t.tx.QueryRow(ctx, memberRoleLockQuery, workspaceID, telegramID).Scan(&old, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", 0, errors.New("participant not observed in this group")
	}
	if err != nil || old == role {
		return old, userID, 0, err
	}
	if old == "ADMIN" && role != "ADMIN" {
		var count int
		if err := t.tx.QueryRow(ctx, adminCountQuery, workspaceID).Scan(&count); err != nil {
			return "", "", 0, err
		}
		if count <= 1 {
			return "", "", 0, errors.New("last administrator cannot be removed")
		}
	}
	if _, err := t.tx.Exec(ctx, setMemberRoleQuery, workspaceID, userID, role); err != nil {
		return "", "", 0, err
	}
	err = t.tx.QueryRow(ctx, incrementSettingsVersionQuery, workspaceID).Scan(&version)
	return old, userID, version, err
}

func (t *sessionTx) AuditSetting(ctx context.Context, workspaceID, actorID, subjectID, key, old, value string) error {
	_, err := t.tx.Exec(ctx, workspaceAuditQuery, workspaceID, actorID, subjectID, key, old, value)
	return err
}
