package postgres

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	queueSubscribersQuery = `INSERT INTO notification_delivery(workspace_id,session_id,user_id,kind)
		SELECT s.workspace_id,s.id,m.user_id,$3 FROM tea_session s
		JOIN membership m ON m.workspace_id=s.workspace_id
		JOIN app_user u ON u.id=m.user_id
		WHERE s.workspace_id=$1 AND s.id=$2 AND m.user_id<>s.master_id
		AND m.status='ACTIVE' AND m.observed_at IS NOT NULL AND m.dm_opt_in=true
		AND m.subscription_paused=false AND $3=ANY(m.subscription_events)
		AND ('all'=ANY(m.subscription_categories) OR ($4<>'' AND $4=ANY(m.subscription_categories))
			OR ($5 AND 'gaba'=ANY(m.subscription_categories)))
		AND u.private_chat_id IS NOT NULL AND u.dm_unreachable=false
		ON CONFLICT(session_id,user_id,kind) DO NOTHING`
	claimNotificationQuery = `WITH due AS (
		SELECT id FROM notification_delivery WHERE (status='PENDING' OR (status='LEASED' AND lease_until<now()))
		AND due_at<=now() ORDER BY due_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE notification_delivery d SET status='LEASED',lease_until=now()+interval '30 seconds',attempts=attempts+1
	FROM due WHERE d.id=due.id RETURNING d.id,d.workspace_id,d.session_id,d.user_id,d.kind,d.attempts,d.lease_until,d.created_at`
	notificationContextQuery = `SELECT s.status,s.title,s.tea_type,w.timezone,w.enabled,w.dm_notifications_enabled,
		m.status,m.dm_opt_in,m.subscription_paused,m.subscription_events,m.subscription_categories,
		m.dm_quiet_enabled,m.dm_quiet_start_minute,m.dm_quiet_end_minute,
		u.private_chat_id,u.dm_unreachable
		FROM notification_delivery d
		JOIN tea_session s ON s.workspace_id=d.workspace_id AND s.id=d.session_id
		JOIN workspace w ON w.id=d.workspace_id
		JOIN membership m ON m.workspace_id=d.workspace_id AND m.user_id=d.user_id
		JOIN app_user u ON u.id=d.user_id
		WHERE d.id=$1 AND d.status='LEASED' AND d.lease_until=$2`
	finishNotificationQuery = `UPDATE notification_delivery SET status=$2,lease_until=NULL,due_at=now()+$3::interval
		WHERE id=$1 AND status='LEASED' AND lease_until=$4`
)

type Notification struct {
	ID, WorkspaceID, SessionID, UserID, Kind string
	Attempts                                 int
	LeaseUntil                               time.Time
	CreatedAt                                time.Time
}

type NotificationContext struct {
	SessionStatus, Title, TeaType, Timezone, MemberStatus                   string
	WorkspaceEnabled, DMEnabled, DMOptIn, Paused, QuietEnabled, Unreachable bool
	Events, Categories                                                      []string
	QuietStart, QuietEnd                                                    int
	ChatID                                                                  *int64
}

type NotificationStore struct{ pool *pgxpool.Pool }

func NewNotificationStore(pool *pgxpool.Pool) *NotificationStore {
	return &NotificationStore{pool: pool}
}

func (s *CardStore) QueueSubscribers(ctx context.Context, e CardEvent, session domain.Session) error {
	kind := ""
	switch e.Type {
	case "TeaSessionCreated":
		if session.Status != domain.Canceled && session.Status != domain.Completed {
			kind = "announced"
		}
	case "TeaSessionReady", "TeaSessionStatusChanged":
		if session.Status == domain.Ready && session.Version == e.Version {
			kind = "ready"
		}
	}
	if kind == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, queueSubscribersQuery, e.WorkspaceID, e.AggregateID, kind,
		TeaCategory(session.TeaType, session.Title), TeaHasGaba(session.TeaType, session.Title))
	return err
}

func TeaCategory(teaType, title string) string {
	name := strings.ToLower(strings.TrimSpace(teaType))
	if name == "" {
		name = strings.ToLower(strings.TrimSpace(title))
	}
	for _, entry := range []struct{ Prefix, Category string }{
		{"шу ", "shu"}, {"шэн ", "sheng"},
		{"улун ", "oolong"}, {"хэйча ", "heicha"}, {"белый ", "white"},
		{"красный ", "red"}, {"зелёный ", "green"}, {"жёлтый ", "yellow"},
		{"прочий ", "other"},
	} {
		if strings.HasPrefix(name, entry.Prefix) || strings.TrimSpace(entry.Prefix) == name {
			return entry.Category
		}
	}
	return ""
}

func TeaHasGaba(teaType, title string) bool {
	name := teaType
	if name == "" {
		name = title
	}
	words := strings.FieldsFunc(strings.ToLower(name), func(char rune) bool { return !unicode.IsLetter(char) })
	for _, word := range words {
		if word == "габа" {
			return true
		}
	}
	return false
}

func (s *NotificationStore) Claim(ctx context.Context) (Notification, error) {
	var n Notification
	err := s.pool.QueryRow(ctx, claimNotificationQuery).Scan(&n.ID, &n.WorkspaceID, &n.SessionID, &n.UserID, &n.Kind, &n.Attempts, &n.LeaseUntil, &n.CreatedAt)
	return n, err
}

func (s *NotificationStore) Context(ctx context.Context, n Notification) (NotificationContext, error) {
	var c NotificationContext
	err := s.pool.QueryRow(ctx, notificationContextQuery, n.ID, n.LeaseUntil).Scan(
		&c.SessionStatus, &c.Title, &c.TeaType, &c.Timezone, &c.WorkspaceEnabled, &c.DMEnabled,
		&c.MemberStatus, &c.DMOptIn, &c.Paused, &c.Events, &c.Categories,
		&c.QuietEnabled, &c.QuietStart, &c.QuietEnd, &c.ChatID, &c.Unreachable)
	return c, err
}

func (s *NotificationStore) Finish(ctx context.Context, n Notification, status string, delay time.Duration) error {
	tag, err := s.pool.Exec(ctx, finishNotificationQuery, n.ID, status, interval(delay), n.LeaseUntil)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("notification lease expired")
	}
	return nil
}

func (s *NotificationStore) MarkUnreachable(ctx context.Context, chatID int64) error {
	_, err := s.pool.Exec(ctx, markUnreachableQuery, chatID)
	return err
}
