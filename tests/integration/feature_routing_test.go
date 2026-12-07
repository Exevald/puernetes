//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/bootstrap"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	scheduleapp "github.com/Exevald/puernetes/internal/schedule/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestCatalogAndScheduleWebhookRouting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("feature_route_test"),
		postgres.WithUsername("feature_route_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	identityService := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-2001: 11}, "Europe/Moscow")
	if err := identityService.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	sessions := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, func() time.Time { return now })
	catalog := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, func() time.Time { return now })
	schedule := scheduleapp.New(adapterpostgres.NewScheduleStore(pool), func() time.Time { return now }, 777)
	handler := bootstrap.WebhookWithHandlers(testSecret, identityService, nil, slog.Default(), &bootstrap.Metrics{},
		bootstrap.UpdateHandler{Handles: sessionapp.Handles, Process: sessions.Process},
		bootstrap.UpdateHandler{Handles: catalogapp.Handles, Process: catalog.Process},
		bootstrap.UpdateHandler{Handles: scheduleapp.Handles, Process: schedule.Process})
	post := func(updateID int64, command string) {
		t.Helper()
		update := identity.Update{UpdateID: updateID, Message: &identity.Message{MessageID: updateID, Date: now.Unix(),
			Chat: identity.Chat{ID: -2001, Type: groupType}, From: &identity.User{ID: 11, FirstName: testAdminName}, Text: command}}
		data, err := json.Marshal(update)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/telegram/webhook", bytes.NewReader(data))
		request.Header.Set("X-Telegram-Bot-Api-Secret-Token", testSecret)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", command, response.Code, response.Body.String())
		}
	}
	post(1, "/teaadd Шен | sheng")
	var teaID string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_item WHERE name='Шен'`).Scan(&teaID); err != nil {
		t.Fatal(err)
	}
	post(2, "/teastatus "+teaID+" available")
	post(3, "/stock")
	var reply string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE update_id=3`).Scan(&reply); err != nil || !strings.Contains(reply, "Шен") {
		t.Fatalf("stock reply: %s %v", reply, err)
	}
	post(4, "/scheduleadd 09:15 weekdays Шен")
	if _, err := schedule.Materialize(ctx); err != nil {
		t.Fatal(err)
	}
	var rules, occurrences, planned int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM schedule_rule),
		(SELECT count(*) FROM schedule_occurrence),(SELECT count(*) FROM tea_session WHERE status='PLANNED')`).Scan(&rules, &occurrences, &planned); err != nil {
		t.Fatal(err)
	}
	if rules != 1 || occurrences == 0 || occurrences != planned {
		t.Fatalf("schedule not materialized: rules=%d occurrences=%d planned=%d", rules, occurrences, planned)
	}
	if _, err := adapterpostgres.NewCardStore(pool).ClaimEvent(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("schedule/catalog event claimed as card: %v", err)
	}
	if _, err := adapterpostgres.NewAuditOnlyEventStore(pool).Acknowledge(ctx); err != nil {
		t.Fatal(err)
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_event WHERE status='PENDING'`).Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("audit-only events still pending: %d %v", pending, err)
	}
}
