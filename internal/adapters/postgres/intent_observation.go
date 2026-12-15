package postgres

import (
	"context"
	"errors"
	"time"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5"
)

const (
	shadowContextQuery = `SELECT w.id,w.nlp_mode,COALESCE(u.id::text,'') FROM workspace w
		LEFT JOIN app_user u ON u.tg_user_id=$2
		WHERE w.tg_chat_id=$1 AND w.enabled=true`
	intentSessionsQuery = `SELECT ` + sessionFields + ` FROM tea_session
		WHERE workspace_id=$1 AND chat_id=$2 AND thread_id=$3
		AND status IN ('PLANNED','PREPARING','BREWING','READY') ORDER BY created_at DESC LIMIT 50`
	reserveIntentCallQuery = `INSERT INTO intent_usage(workspace_id,usage_date,calls)
		VALUES($1,$2,1) ON CONFLICT(workspace_id,usage_date) DO UPDATE SET calls=intent_usage.calls+1
		WHERE intent_usage.calls<$3 RETURNING calls`
	insertIntentObservationQuery = `INSERT INTO intent_observation
		(workspace_id,chat_id,thread_id,message_id,source_at,candidate,reason_code,created_at,evaluator_version)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(workspace_id,chat_id,message_id) DO NOTHING`
	intentAutoGateQuery = `SELECT
		count(*) FILTER(WHERE candidate='CREATE_SESSION' AND expected='CREATE_SESSION')::int,
		count(*) FILTER(WHERE candidate='CREATE_SESSION' AND expected<>'CREATE_SESSION')::int,
		count(*) FILTER(WHERE expected='NO_ACTION')::int
		FROM intent_observation WHERE workspace_id=$1 AND evaluator_version=2
		AND expected IS NOT NULL AND created_at>=$2`
	nextIntentObservationQuery = `SELECT o.id,o.workspace_id,o.chat_id,o.thread_id,o.message_id,o.source_at,
		o.candidate,o.reason_code,o.created_at FROM intent_observation o
		JOIN membership m ON m.workspace_id=o.workspace_id
		JOIN app_user u ON u.id=m.user_id
		JOIN workspace w ON w.id=o.workspace_id
		WHERE u.tg_user_id=$1 AND u.private_chat_id=$1 AND m.role='ADMIN'
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true
		AND o.expected IS NULL AND o.created_at >= $2 ORDER BY o.source_at DESC,o.message_id DESC,o.id DESC LIMIT 1`
	labelIntentObservationQuery = `UPDATE intent_observation o SET expected=$3,labeled_at=$4::timestamptz
		FROM membership m JOIN app_user u ON u.id=m.user_id
		JOIN workspace w ON w.id=m.workspace_id
		WHERE o.id=$2 AND o.workspace_id=m.workspace_id AND u.tg_user_id=$1
		AND u.private_chat_id=$1 AND m.role='ADMIN' AND m.status='ACTIVE'
		AND m.observed_at IS NOT NULL AND w.enabled=true AND o.expected IS NULL
		AND o.created_at >= $4::timestamptz - interval '7 days'`
	intentScoresQuery = `SELECT k.kind,
		count(*) FILTER(WHERE o.candidate=k.kind AND o.expected=k.kind)::int,
		count(*) FILTER(WHERE o.candidate=k.kind AND o.expected<>k.kind)::int,
		count(*) FILTER(WHERE o.candidate<>k.kind AND o.expected=k.kind)::int,
		count(*) FILTER(WHERE o.expected=k.kind)::int
		FROM (VALUES ('NO_ACTION'),('CREATE_SESSION'),('START_PREPARATION'),('MARK_BREWING'),('MARK_READY')) k(kind)
		LEFT JOIN intent_observation o ON o.expected IS NOT NULL AND o.created_at >= $2
		AND EXISTS (SELECT 1 FROM membership m JOIN app_user u ON u.id=m.user_id
		JOIN workspace w ON w.id=m.workspace_id WHERE m.workspace_id=o.workspace_id
		AND u.tg_user_id=$1 AND u.private_chat_id=$1 AND m.role='ADMIN'
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true)
		GROUP BY k.kind ORDER BY k.kind`
	intentUnlabeledQuery = `SELECT count(*)::int FROM intent_observation o
		WHERE o.expected IS NULL AND o.created_at >= $2 AND EXISTS
		(SELECT 1 FROM membership m JOIN app_user u ON u.id=m.user_id
		JOIN workspace w ON w.id=m.workspace_id WHERE m.workspace_id=o.workspace_id
		AND u.tg_user_id=$1 AND u.private_chat_id=$1 AND m.role='ADMIN'
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND w.enabled=true)`
)

func (t *sessionTx) ShadowContext(ctx context.Context, chatID, telegramID int64) (workspaceID, actorID, mode string, err error) {
	err = t.tx.QueryRow(ctx, shadowContextQuery, chatID, telegramID).Scan(&workspaceID, &mode, &actorID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", sessionapp.ErrNotFound
	}
	return workspaceID, actorID, mode, err
}

func (t *sessionTx) IntentSessions(ctx context.Context, workspaceID string, chatID, threadID int64) ([]domain.Session, error) {
	return t.sessionList(ctx, intentSessionsQuery, workspaceID, chatID, threadID)
}

func (t *sessionTx) ReserveIntentCall(ctx context.Context, workspaceID string, now time.Time, limit int) (bool, error) {
	var calls int
	err := t.tx.QueryRow(ctx, reserveIntentCallQuery, workspaceID, now.UTC().Format(time.DateOnly), limit).Scan(&calls)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *sessionTx) IntentAutoGate(ctx context.Context, workspaceID string, cutoff time.Time) (truePositive, falsePositive, negatives int, err error) {
	err = t.tx.QueryRow(ctx, intentAutoGateQuery, workspaceID, cutoff).Scan(&truePositive, &falsePositive, &negatives)
	return truePositive, falsePositive, negatives, err
}

func (t *sessionTx) SaveIntentObservation(ctx context.Context, o sessionapp.IntentObservation) (bool, error) {
	tag, err := t.tx.Exec(ctx, insertIntentObservationQuery, o.WorkspaceID, o.ChatID, o.ThreadID,
		o.MessageID, o.SourceAt, o.Candidate, o.ReasonCode, o.CreatedAt, o.EvaluatorVersion)
	return tag.RowsAffected() == 1, err
}

func (t *sessionTx) NextIntentObservation(ctx context.Context, telegramID int64, cutoff time.Time) (sessionapp.IntentObservation, error) {
	var o sessionapp.IntentObservation
	err := t.tx.QueryRow(ctx, nextIntentObservationQuery, telegramID, cutoff).Scan(&o.ID, &o.WorkspaceID,
		&o.ChatID, &o.ThreadID, &o.MessageID, &o.SourceAt, &o.Candidate, &o.ReasonCode, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, sessionapp.ErrNotFound
	}
	return o, err
}

func (t *sessionTx) LabelIntentObservation(ctx context.Context, telegramID int64, id string, kind sessionapp.IntentKind, now time.Time) (bool, error) {
	tag, err := t.tx.Exec(ctx, labelIntentObservationQuery, telegramID, id, kind, now)
	return tag.RowsAffected() == 1, err
}

func (t *sessionTx) IntentScores(ctx context.Context, telegramID int64, cutoff time.Time) ([]sessionapp.IntentScore, int, error) {
	rows, err := t.tx.Query(ctx, intentScoresQuery, telegramID, cutoff)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var scores []sessionapp.IntentScore
	for rows.Next() {
		var score sessionapp.IntentScore
		if err := rows.Scan(&score.Kind, &score.TruePositive, &score.FalsePositive, &score.FalseNegative, &score.Support); err != nil {
			return nil, 0, err
		}
		scores = append(scores, score)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var unlabeled int
	err = t.tx.QueryRow(ctx, intentUnlabeledQuery, telegramID, cutoff).Scan(&unlabeled)
	return scores, unlabeled, err
}
