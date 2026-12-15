//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/bootstrap"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestShadowObservationReviewAndRetention(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("shadow_test"),
		postgres.WithUsername("shadow_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	service := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, func() time.Time { return now })
	group := func(updateID, userID, messageID int64, text string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{MessageID: messageID,
			Date: now.Unix(), Chat: identity.Chat{ID: -2001, Type: groupType},
			From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)}, Text: text}}
	}
	process := func(u identity.Update) identity.Result {
		t.Helper()
		result, err := service.Process(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	process(group(1, 11, 101, "шуууу"))
	assertShadowCount(ctx, t, pool, 0)
	process(group(2, 12, 102, "/nlp shadow"))
	var mode string
	if err := pool.QueryRow(ctx, `SELECT nlp_mode FROM workspace WHERE tg_chat_id=-2001`).Scan(&mode); err != nil || mode != "OFF" {
		t.Fatalf("non-admin changed mode: %s %v", mode, err)
	}
	process(group(3, 11, 103, "/nlp shadow"))
	handler := bootstrap.Webhook(testSecret, identityService, nil, slog.Default(), &bootstrap.Metrics{}, service)
	data, err := json.Marshal(group(4, 12, 104, "шуууу"))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/telegram/webhook", bytes.NewReader(data))
	request.Header.Set("X-Telegram-Bot-Api-Secret-Token", testSecret)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("webhook: %d %s", response.Code, response.Body.String())
	}
	process(group(4, 12, 104, "шуууу"))
	forward := group(5, 12, 105, "заливаю")
	forward.Message.ForwardOrigin = &struct{}{}
	process(forward)
	process(group(6, 12, 106, "просто чай"))
	assertShadowCount(ctx, t, pool, 3)
	var candidate, reason string
	if err := pool.QueryRow(ctx, `SELECT candidate,reason_code FROM intent_observation WHERE message_id=105`).Scan(&candidate, &reason); err != nil || candidate != "NO_ACTION" || reason != "excluded_origin" {
		t.Fatalf("forward candidate: %s %s %v", candidate, reason, err)
	}
	var sessions, events int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_session),(SELECT count(*) FROM outbox_event)`).Scan(&sessions, &events); err != nil || sessions != 0 || events != 1 {
		t.Fatalf("shadow mutated sessions/events: %d %d %v", sessions, events, err)
	}
	// An admin must have opened the DM; group membership alone does not grant a delivery target.
	process(group(7, 11, 107, "/nlp off"))
	process(group(8, 12, 108, "шуууу"))
	assertShadowCount(ctx, t, pool, 3)
	if _, err := identityService.Process(ctx, identity.Update{UpdateID: 9, Message: &identity.Message{
		Chat: identity.Chat{ID: 11, Type: privateType}, From: &identity.User{ID: 11, FirstName: testAdminName}, Text: "/start"}}); err != nil {
		t.Fatal(err)
	}
	adminReview := identity.Update{UpdateID: 10, Message: &identity.Message{Chat: identity.Chat{ID: 11, Type: privateType},
		From: &identity.User{ID: 11}, Text: "/shadow"}}
	process(adminReview)
	var payload string
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=10`).Scan(&payload); err != nil ||
		!strings.Contains(payload, "sh:") || !strings.Contains(payload, "сообщение 106") || strings.Contains(payload, "шуууу") {
		t.Fatalf("review payload: %v %v", payload, err)
	}
	var observationID string
	if err := pool.QueryRow(ctx, `SELECT id FROM intent_observation WHERE message_id=104`).Scan(&observationID); err != nil {
		t.Fatal(err)
	}
	callback := func(updateID, userID int64) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
			From: identity.User{ID: userID}, Message: &identity.Message{Chat: identity.Chat{ID: userID, Type: privateType}},
			Data: "sh:" + observationID + ":c"}}
	}
	if result := process(callback(11, 12)); result.CallbackText != "Нет доступа или запись уже размечена" {
		t.Fatalf("non-admin callback: %+v", result)
	}
	if result := process(callback(12, 11)); result.CallbackText != "Размечено" {
		t.Fatalf("admin callback: %+v", result)
	}
	if result := process(callback(13, 11)); result.CallbackText != "Нет доступа или запись уже размечена" {
		t.Fatalf("duplicate label: %+v", result)
	}
	process(identity.Update{UpdateID: 14, Message: &identity.Message{Chat: identity.Chat{ID: 11, Type: privateType},
		From: &identity.User{ID: 11}, Text: "/shadow report"}})
	if err := pool.QueryRow(ctx, `SELECT payload::text FROM telegram_outbound WHERE bot_id=777 AND update_id=14`).Scan(&payload); err != nil || !strings.Contains(payload, "размечено 1") {
		t.Fatalf("report payload: %s %v", payload, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE intent_observation SET created_at=$1`, now.Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := adapterpostgres.NewRetentionStore(pool).Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	assertShadowCount(ctx, t, pool, 0)
}

func assertShadowCount(ctx context.Context, t *testing.T, pool *pgxpool.Pool, want int) {
	t.Helper()
	var got int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM intent_observation`).Scan(&got); err != nil || got != want {
		t.Fatalf("observations: got %d, want %d: %v", got, want, err)
	}
}
