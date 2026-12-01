//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/Exevald/puernetes/internal/bootstrap"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestSessionBookingsAndRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("session_test"),
		postgres.WithUsername("session_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	service := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, func() time.Time { return now })
	message := func(updateID, userID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{Chat: identity.Chat{ID: -2001, Type: groupType},
			From: &identity.User{ID: userID, FirstName: fmt.Sprintf("Member%d", userID)}, Text: cmd}}
	}
	for _, u := range []identity.Update{message(1, 11, "/tea"), message(2, 11, "/capacity 1"), message(3, 12, "/now"), message(4, 13, "/now")} {
		if _, err := service.Process(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.Process(ctx, message(10, 11, "/tea")); err != nil {
		t.Fatalf("conflicting session should produce a reply: %v", err)
	}
	var sessionID, workspaceID string
	var version int64
	if err := pool.QueryRow(ctx, `SELECT id,workspace_id,version FROM tea_session`).Scan(&sessionID, &workspaceID, &version); err != nil {
		t.Fatal(err)
	}
	callback := func(updateID, userID int64, kind, id, action string, v int64) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
			From: identity.User{ID: userID}, Message: &identity.Message{Chat: identity.Chat{ID: -2001, Type: groupType}, MessageID: 100},
			Data: fmt.Sprintf("%s:%s:%s:%d", kind, action, id, v)}}
	}
	result, err := service.Process(ctx, callback(12, 12, "s", sessionID, "cancel", version))
	assertCallbackText(t, result, err, "Только мастер или администратор")
	foreign := callback(13, 12, "s", sessionID, "going", version)
	foreign.Callback.Message.Chat.ID = -9999
	result, err = service.Process(ctx, foreign)
	assertCallbackText(t, result, err, "Нет доступа")
	var wg sync.WaitGroup
	for i, userID := range []int64{12, 13} {
		wg.Add(1)
		go func(i int, userID int64) {
			defer wg.Done()
			if _, err := service.Process(ctx, callback(int64(5+i), userID, "s", sessionID, "going", version)); err != nil {
				t.Error(err)
			}
		}(i, userID)
	}
	wg.Wait()
	var reserved int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM participation WHERE session_id=$1 AND rsvp='GOING'`, sessionID).Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if reserved != 1 {
		t.Fatalf("expected one booking, got %d", reserved)
	}
	if _, err := service.Process(ctx, callback(5, 12, "s", sessionID, "going", version)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM participation WHERE session_id=$1 AND rsvp='GOING'`, sessionID).Scan(&reserved); err != nil || reserved != 1 {
		t.Fatalf("dedupe failed: %d %v", reserved, err)
	}
	if _, err := service.Process(ctx, message(7, 12, "/request шен")); err != nil {
		t.Fatal(err)
	}
	var requestID string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_request`).Scan(&requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, callback(8, 13, "r", requestID, "accept", 1)); err != nil {
		t.Fatal(err)
	}
	var accepted int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_request WHERE id=$1 AND status='ACCEPTED' AND accepted_session_id IS NOT NULL`, requestID).Scan(&accepted); err != nil || accepted != 1 {
		t.Fatalf("request not accepted: %d %v", accepted, err)
	}
	if _, err := service.Process(ctx, callback(9, 12, "r", requestID, "accept", 1)); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_session WHERE workspace_id=$1`, workspaceID).Scan(&accepted); err != nil || accepted != 2 {
		t.Fatalf("duplicate acceptance: %d %v", accepted, err)
	}
	exerciseCardAndTimerWorkers(ctx, t, pool, requestID, service, message, sessionID)
}

func assertCallbackText(t *testing.T, result identity.Result, err error, want string) {
	t.Helper()
	if err != nil || result.CallbackText != want {
		t.Fatalf("callback: %+v %v; want %q", result, err, want)
	}
}

func exerciseCardAndTimerWorkers(ctx context.Context, t *testing.T, pool *pgxpool.Pool, requestID string,
	service *sessionapp.Service, message func(int64, int64, string) identity.Update, sessionID string) {
	t.Helper()
	var sent atomic.Int64
	var edited atomic.Int64
	var fallback atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			id := sent.Add(1)
			_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, id)
			return
		}
		if fallback.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`))
			return
		}
		edited.Add(1)
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	workerCtx, stop := context.WithCancel(ctx)
	cardStore := adapterpostgres.NewCardStore(pool)
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	done := make(chan struct{})
	go func() { bootstrap.Cards(workerCtx, cardStore, client, slog.Default()); close(done) }()
	waitFor(ctx, t, func() bool {
		var refs int
		if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_session WHERE card_message_id IS NOT NULL) + (SELECT count(*) FROM tea_request WHERE message_id IS NOT NULL)`).Scan(&refs); err != nil {
			t.Error(err)
			return false
		}
		return refs == 3
	})
	if _, err := service.Process(ctx, message(11, 11, "/ready #"+sessionID[:8])); err != nil {
		t.Fatal(err)
	}
	waitFor(ctx, t, func() bool {
		var applied, version int64
		if err := pool.QueryRow(ctx, `SELECT card_applied_version,version FROM tea_session WHERE id=$1`, sessionID).Scan(&applied, &version); err != nil {
			t.Error(err)
			return false
		}
		return applied == version && version > 2
	})
	var oldMessageID int64
	if err := pool.QueryRow(ctx, `SELECT card_message_id FROM tea_session WHERE id=$1`, sessionID).Scan(&oldMessageID); err != nil {
		t.Fatal(err)
	}
	fallback.Store(true)
	if _, err := service.Process(ctx, message(14, 11, "/settea #"+sessionID[:8]+" Проверочный чай")); err != nil {
		t.Fatal(err)
	}
	waitFor(ctx, t, func() bool {
		var messageID, applied, version int64
		if err := pool.QueryRow(ctx, `SELECT card_message_id,card_applied_version,version FROM tea_session WHERE id=$1`, sessionID).Scan(&messageID, &applied, &version); err != nil {
			t.Error(err)
			return false
		}
		return messageID != oldMessageID && applied == version
	})
	stop()
	<-done
	if sent.Load() != 4 {
		t.Fatalf("expected 4 card sends including replacement, got %d", sent.Load())
	}
	if edited.Load() == 0 {
		t.Fatal("card was not edited")
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_request SET status='OPEN',expires_at=now()-interval '1 minute',version=version+1 WHERE id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET due_at=now()-interval '1 minute' WHERE resource_id=$1`, requestID); err != nil {
		t.Fatal(err)
	}
	timerCtx, stopTimer := context.WithCancel(ctx)
	done = make(chan struct{})
	go func() { bootstrap.Timers(timerCtx, cardStore, slog.Default(), time.Now); close(done) }()
	waitFor(ctx, t, func() bool {
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM timer_job WHERE resource_id=$1`, requestID).Scan(&status); err != nil {
			t.Error(err)
			return false
		}
		return status == timerDoneStatus
	})
	stopTimer()
	<-done
}
