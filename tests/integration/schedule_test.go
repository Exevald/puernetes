//go:build integration

package integration_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	scheduleapp "github.com/Exevald/puernetes/internal/schedule/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestScheduleMaterializationDSTAndScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("schedule_test"),
		postgres.WithUsername("schedule_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	identityService := identity.New(adapterpostgres.NewIdentityStore(pool), 777,
		map[int64]int64{-2001: 11, -2002: 22}, "America/New_York")
	if err := identityService.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := identityService.Process(ctx, identity.Update{UpdateID: 1, Message: &identity.Message{
		Chat: identity.Chat{ID: -2001, Type: groupType}, From: &identity.User{ID: 11}, Text: "/help"}}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	service := scheduleapp.New(adapterpostgres.NewScheduleStore(pool), func() time.Time { return now }, 777)
	input := scheduleapp.CreateInput{ChatID: -2001, TelegramUserID: 11, Title: "Шу по воскресеньям",
		LocalTimeMinutes: 2*60 + 30, WeekdaysMask: 1, DurationMinutes: 20}
	if _, err := service.Create(ctx, scheduleapp.CreateInput{ChatID: -2002, TelegramUserID: 11,
		LocalTimeMinutes: 9 * 60, WeekdaysMask: 127}); !errors.Is(err, scheduleapp.ErrNotFound) {
		t.Fatalf("foreign workspace accepted: %v", err)
	}
	rule, err := service.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := service.List(ctx, -2001, 11)
	if err != nil || len(rules) != 1 || rules[0].ID != rule.ID {
		t.Fatalf("rules: %+v %v", rules, err)
	}
	if _, err := service.List(ctx, -2002, 11); !errors.Is(err, scheduleapp.ErrNotFound) {
		t.Fatalf("foreign list accepted: %v", err)
	}
	verifySpringSchedule(ctx, t, pool, service, rule.ID, rule.WorkspaceID)
	now = time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	verifyFoldSchedule(ctx, t, pool, service, input)
	verifyScheduleTelegram(ctx, t, pool, service, rule.WorkspaceID)
	verifyCombinedSchedule(ctx, t, pool, now)
	verifyScheduleOff(ctx, t, pool, service, now)
}

func verifyCombinedSchedule(ctx context.Context, t *testing.T, pool *pgxpool.Pool, now time.Time) {
	t.Helper()
	service := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, func() time.Time { return now })
	update := identity.Update{UpdateID: 40, Message: &identity.Message{Chat: identity.Chat{ID: -2001, Type: groupType},
		From: &identity.User{ID: 11}, Text: "/schedule"}}
	if _, err := service.Process(ctx, update); err != nil {
		t.Fatal(err)
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=40`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, "регулярно") || !strings.Contains(payload, "· 01.11 01:30 ·") {
		t.Fatalf("schedule did not combine occurrences and rules: %s", payload)
	}
	other := identity.Update{UpdateID: 41, Message: &identity.Message{Chat: identity.Chat{ID: -2002, Type: groupType},
		From: &identity.User{ID: 22}, Text: "/schedule"}}
	if _, err := service.Process(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=41`).Scan(&payload); err != nil || !strings.Contains(payload, "Запланированных чаепитий нет") || strings.Contains(payload, "регулярно") {
		t.Fatalf("empty foreign schedule changed: %s %v", payload, err)
	}
}

func verifySpringSchedule(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *scheduleapp.Service, ruleID, workspaceID string) {
	t.Helper()
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := service.Materialize(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_occurrence WHERE schedule_rule_id=$1`, ruleID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("spring DST created %d occurrences: %v", count, err)
	}
	var key string
	if err := pool.QueryRow(ctx, `SELECT occurrence_key FROM schedule_occurrence WHERE schedule_rule_id=$1`, ruleID).Scan(&key); err != nil || key != "2026-03-15T02:30@America/New_York" {
		t.Fatalf("spring key: %s %v", key, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_session WHERE workspace_id=$1`, workspaceID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate or missing sessions: %d %v", count, err)
	}
	if _, err := adapterpostgres.NewCardStore(pool).ClaimEvent(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("schedule events reached card worker: %v", err)
	}
}

func verifyFoldSchedule(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *scheduleapp.Service, input scheduleapp.CreateInput) {
	t.Helper()
	var count int
	input.LocalTimeMinutes = 90
	input.Title = "Осенний чай"
	fold, err := service.Create(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Materialize(ctx); err != nil {
		t.Fatal(err)
	}
	var start time.Time
	if err := pool.QueryRow(ctx, `SELECT scheduled_at FROM schedule_occurrence
		WHERE schedule_rule_id=$1 AND occurrence_key='2026-11-01T01:30@America/New_York'`, fold.ID).Scan(&start); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC); !start.Equal(want) {
		t.Fatalf("ambiguous hour: got %s want %s", start, want)
	}
	if _, err := pool.Exec(ctx, `UPDATE schedule_occurrence SET status='CANCELED'
		WHERE schedule_rule_id=$1 AND occurrence_key='2026-11-01T01:30@America/New_York'`, fold.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Materialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_occurrence WHERE schedule_rule_id=$1
		AND occurrence_key='2026-11-01T01:30@America/New_York'`, fold.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("canceled occurrence regenerated: %d %v", count, err)
	}
}

func verifyScheduleTelegram(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *scheduleapp.Service, workspaceID string) {
	t.Helper()
	var count int
	command := identity.Update{UpdateID: 30, Message: &identity.Message{Chat: identity.Chat{ID: -2001, Type: groupType},
		From: &identity.User{ID: 33, FirstName: "Новый мастер"}, Text: "/scheduleadd 09:15 weekdays Утренний шу"}}
	if !scheduleapp.Handles(command) {
		t.Fatal("schedule command not routed")
	}
	for range 2 {
		if _, err := service.Process(ctx, command); err != nil {
			t.Fatal(err)
		}
	}
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=30`).Scan(&payload); err != nil || !strings.Contains(payload, "Регулярное чаепитие сохранено") {
		t.Fatalf("schedule command reply: %s %v", payload, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schedule_rule WHERE workspace_id=$1`, workspaceID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("deduplicated rule count: %d %v", count, err)
	}
	list := identity.Update{UpdateID: 31, Message: &identity.Message{Chat: identity.Chat{ID: -2001, Type: groupType},
		From: &identity.User{ID: 33}, Text: "/schedulerules"}}
	if _, err := service.Process(ctx, list); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=31`).Scan(&payload); err != nil || !strings.Contains(payload, "Утренний шу") {
		t.Fatalf("schedule list reply: %s %v", payload, err)
	}
	var role string
	if err := pool.QueryRow(ctx, `SELECT m.role FROM membership m JOIN app_user u ON u.id=m.user_id
		WHERE m.workspace_id=$1 AND u.tg_user_id=33`, workspaceID).Scan(&role); err != nil || role != "MEMBER" {
		t.Fatalf("new master not observed: %s %v", role, err)
	}
}
