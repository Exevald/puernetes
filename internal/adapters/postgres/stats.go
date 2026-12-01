package postgres

import (
	"context"
	"time"

	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
)

const sessionStatsQuery = `WITH raw AS (
	SELECT status,planned_at,started_at,created_at,lower(btrim(COALESCE(NULLIF(tea_type,''),title))) AS tea
	FROM tea_session WHERE workspace_id=$1 AND created_at >= $2 AND created_at < $3
), categorized AS (
	SELECT status,planned_at,started_at,created_at,
		tea ~ '(^|[^[:alpha:]])габа([^[:alpha:]]|$)' AS gaba,CASE
	WHEN tea='шу' OR tea LIKE 'шу %' THEN 'shu'
	WHEN tea='шэн' OR tea LIKE 'шэн %' THEN 'sheng'
	WHEN tea='улун' OR tea LIKE 'улун %' THEN 'oolong'
	WHEN tea='хэйча' OR tea LIKE 'хэйча %' THEN 'heicha'
	WHEN tea='белый' OR tea LIKE 'белый %' THEN 'white'
	WHEN tea='красный' OR tea LIKE 'красный %' THEN 'red'
	WHEN tea='зелёный' OR tea LIKE 'зелёный %' THEN 'green'
	WHEN tea='жёлтый' OR tea LIKE 'жёлтый %' THEN 'yellow'
	WHEN tea='прочий' OR tea LIKE 'прочий %' THEN 'other'
	ELSE 'unknown' END AS category FROM raw
)
	SELECT count(*)::int,
	count(*) FILTER (WHERE status='COMPLETED')::int,
	count(*) FILTER (WHERE status='CANCELED')::int,
	count(*) FILTER (WHERE status IN ('PLANNED','PREPARING','BREWING','READY')
		AND COALESCE(planned_at,started_at,created_at)<$4)::int,
	count(*) FILTER (WHERE category='shu')::int,
	count(*) FILTER (WHERE category='sheng')::int,
	count(*) FILTER (WHERE gaba)::int,
	count(*) FILTER (WHERE category='oolong')::int,
	count(*) FILTER (WHERE category='heicha')::int,
	count(*) FILTER (WHERE category='white')::int,
	count(*) FILTER (WHERE category='red')::int,
	count(*) FILTER (WHERE category='green')::int,
	count(*) FILTER (WHERE category='yellow')::int,
	count(*) FILTER (WHERE category='other')::int,
	count(*) FILTER (WHERE category='unknown')::int,
	(SELECT count(*)::int FROM participation p JOIN tea_session s ON s.id=p.session_id AND s.workspace_id=p.workspace_id
	 WHERE s.workspace_id=$1 AND s.created_at >= $2 AND s.created_at < $3 AND p.attended_at IS NOT NULL),
	(SELECT count(*)::int FROM participation p JOIN tea_session s ON s.id=p.session_id AND s.workspace_id=p.workspace_id
	 WHERE s.workspace_id=$1 AND s.created_at >= $2 AND s.created_at < $3 AND p.rsvp='GOING')
	FROM categorized`

func (t *sessionTx) Stats(ctx context.Context, workspaceID string, from, to, staleBefore time.Time) (sessionapp.Stats, error) {
	var s sessionapp.Stats
	err := t.tx.QueryRow(ctx, sessionStatsQuery, workspaceID, from, to, staleBefore).Scan(
		&s.Announced, &s.Completed, &s.Canceled, &s.Unconfirmed,
		&s.Shu, &s.Sheng, &s.Gaba, &s.Oolong, &s.Heicha, &s.White, &s.Red,
		&s.Green, &s.Yellow, &s.Other, &s.Unknown, &s.Attended, &s.Going)
	return s, err
}
