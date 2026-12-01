//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestStage4SubscriptionPrivacyAndRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("stage4_test"),
		postgres.WithUsername("stage4_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := puernetes.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var gabaTag bool
	if err := pool.QueryRow(ctx, `SELECT 'улун габа' ~ '(^|[^[:alpha:]])габа([^[:alpha:]]|$)'`).Scan(&gabaTag); err != nil || !gabaTag {
		t.Fatalf("PostgreSQL GABA tag matching: %t %v", gabaTag, err)
	}
	id := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-4001: 11}, "Europe/Moscow")
	if err := id.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	group := func(updateID, userID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{Chat: identity.Chat{ID: -4001, Type: groupType},
			From: &identity.User{ID: userID, FirstName: "Test"}, Text: cmd}}
	}
	private := func(updateID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{Chat: identity.Chat{ID: 99, Type: privateType},
			From: &identity.User{ID: 99, FirstName: "Test"}, Text: cmd}}
	}
	callback := func(updateID int64, data string) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: "test", From: identity.User{ID: 99},
			Message: &identity.Message{MessageID: 100, Chat: identity.Chat{ID: 99, Type: privateType}}, Data: data}}
	}
	for _, update := range []identity.Update{group(1, 99, "/help"), private(2, "/start")} {
		if _, err := id.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	var workspaceID string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-4001`).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	for _, update := range []identity.Update{callback(3, "dm:on:"+workspaceID), callback(4, "sub:event:announced:"+workspaceID)} {
		if _, err := id.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	sessions := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, time.Now)
	if _, err := sessions.Process(ctx, group(5, 11, "/shu")); err != nil {
		t.Fatal(err)
	}
	var session domain.Session
	if err := pool.QueryRow(ctx, `SELECT id,title,tea_type,version FROM tea_session WHERE workspace_id=$1`, workspaceID).
		Scan(&session.ID, &session.Title, &session.TeaType, &session.Version); err != nil {
		t.Fatal(err)
	}
	session.Status = domain.Preparing
	cardStore := adapterpostgres.NewCardStore(pool)
	if err := cardStore.QueueSubscribers(ctx, adapterpostgres.CardEvent{Type: "TeaSessionCreated", WorkspaceID: workspaceID,
		AggregateID: session.ID, Version: session.Version}, session); err != nil {
		t.Fatal(err)
	}
	notifications := adapterpostgres.NewNotificationStore(pool)
	n, err := notifications.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	current, err := notifications.Context(ctx, n)
	if err != nil || !current.DMOptIn || len(current.Events) != 1 || current.ChatID == nil {
		t.Fatalf("subscription not queued: %+v %v", current, err)
	}
	if _, err := id.Process(ctx, callback(6, "dm:off:"+workspaceID)); err != nil {
		t.Fatal(err)
	}
	current, err = notifications.Context(ctx, n)
	if err != nil || current.DMOptIn {
		t.Fatalf("opt-out not visible at dispatch: %+v %v", current, err)
	}
	verifyReadySubscription(ctx, t, id, sessions, cardStore, notifications, callback, group, session, workspaceID)
	verifyStage4Admin(ctx, t, pool, sessions, group, workspaceID)
	if err := notifications.Finish(ctx, n, "SKIPPED", 0); err != nil {
		t.Fatal(err)
	}
	verifyStage4PrivacyRetention(ctx, t, pool, id, private, callback, session.ID, workspaceID)
}

func verifyReadySubscription(ctx context.Context, t *testing.T, id *identity.Service, sessions *sessionapp.Service,
	cardStore *adapterpostgres.CardStore, notifications *adapterpostgres.NotificationStore,
	callback func(int64, string) identity.Update, group func(int64, int64, string) identity.Update,
	session domain.Session, workspaceID string) {
	t.Helper()
	if _, err := id.Process(ctx, callback(14, "dm:on:"+workspaceID)); err != nil {
		t.Fatal(err)
	}
	if _, err := id.Process(ctx, callback(15, "sub:event:ready:"+workspaceID)); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.Process(ctx, group(16, 11, "/ready")); err != nil {
		t.Fatal(err)
	}
	session.Status = domain.Ready
	session.Version++
	if err := cardStore.QueueSubscribers(ctx, adapterpostgres.CardEvent{Type: "TeaSessionReady", WorkspaceID: workspaceID,
		AggregateID: session.ID, Version: session.Version}, session); err != nil {
		t.Fatal(err)
	}
	readyNotification, err := notifications.Claim(ctx)
	if err != nil || readyNotification.Kind != "ready" {
		t.Fatalf("ready subscription not queued: %+v %v", readyNotification, err)
	}
	if err := notifications.Finish(ctx, readyNotification, "SKIPPED", 0); err != nil {
		t.Fatal(err)
	}
}

func verifyStage4Admin(ctx context.Context, t *testing.T, pool *pgxpool.Pool, sessions *sessionapp.Service,
	group func(int64, int64, string) identity.Update, workspaceID string) {
	t.Helper()
	if _, err := sessions.Process(ctx, group(17, 11, "/role 11 MEMBER")); err != nil {
		t.Fatal(err)
	}
	var firstRole string
	if err := pool.QueryRow(ctx, `SELECT m.role FROM membership m JOIN app_user u ON u.id=m.user_id
		WHERE m.workspace_id=$1 AND u.tg_user_id=11`, workspaceID).Scan(&firstRole); err != nil || firstRole != "ADMIN" {
		t.Fatalf("last administrator was removed: %q %v", firstRole, err)
	}
	for _, update := range []identity.Update{group(10, 11, "/timezone Europe/Berlin"),
		group(11, 11, "/dmflag off"), group(12, 11, "/role 99 ADMIN"), group(13, 11, "/stats today")} {
		if _, err := sessions.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	var timezone string
	var dmEnabled bool
	if err := pool.QueryRow(ctx, `SELECT timezone,dm_notifications_enabled FROM workspace WHERE id=$1`, workspaceID).Scan(&timezone, &dmEnabled); err != nil || timezone != "Europe/Berlin" || dmEnabled {
		t.Fatalf("admin settings: %q %t %v", timezone, dmEnabled, err)
	}
	var auditCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace_audit WHERE workspace_id=$1`, workspaceID).Scan(&auditCount); err != nil || auditCount != 3 {
		t.Fatalf("admin audit: %d %v", auditCount, err)
	}
}

func verifyStage4PrivacyRetention(ctx context.Context, t *testing.T, pool *pgxpool.Pool, id *identity.Service,
	private func(int64, string) identity.Update, callback func(int64, string) identity.Update,
	sessionID, workspaceID string) {
	t.Helper()
	if _, err := id.Process(ctx, private(7, "/export")); err != nil {
		t.Fatal(err)
	}
	if _, err := id.Process(ctx, private(8, "/delete")); err != nil {
		t.Fatal(err)
	}
	var requestID string
	if err := pool.QueryRow(ctx, `SELECT id FROM privacy_request WHERE status='PENDING'`).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := id.Process(ctx, callback(9, "privacy:delete:"+requestID)); err != nil {
		t.Fatal(err)
	}
	if err := id.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	var personal int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM app_user WHERE id=(SELECT user_id FROM privacy_request WHERE id=$1)
		AND (tg_user_id IS NOT NULL OR private_chat_id IS NOT NULL OR display_name<>'')`, requestID).Scan(&personal); err != nil || personal != 0 {
		t.Fatalf("personal identity remained: %d %v", personal, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_session SET status='COMPLETED',created_at=now()-interval '400 days' WHERE id=$1`, sessionID); err != nil {
		t.Fatal(err)
	}
	count, err := adapterpostgres.NewRetentionStore(pool).Prune(ctx, time.Now())
	if err != nil || count != 1 {
		t.Fatalf("retention: %d %v", count, err)
	}
	var rolled int
	if err := pool.QueryRow(ctx, `SELECT sum(announced) FROM session_stat_daily WHERE workspace_id=$1`, workspaceID).Scan(&rolled); err != nil || rolled != 1 {
		t.Fatalf("rollup: %d %v", rolled, err)
	}
}
