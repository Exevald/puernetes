//go:build integration

package integration_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/Exevald/puernetes/internal/bootstrap"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const (
	groupType   = "supergroup"
	privateType = "private"
	helpCommand = "/help"
	testSecret  = "test-secret"
)

func TestTelegramIdentityAndDedupe(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("telegram_test"),
		postgres.WithUsername("telegram_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	service := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-1001: 11}, "Europe/Moscow")
	if err := service.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	group := telegram.Update{UpdateID: 1, Message: &telegram.Message{Chat: telegram.Chat{ID: -1001, Type: groupType},
		From: &telegram.User{ID: 99, FirstName: "Участник"}, Text: helpCommand, MessageThreadID: 4}}
	if _, err := service.Process(ctx, group); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Process(ctx, group); err != nil {
		t.Fatal(err)
	}
	var appUser, outbound int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM app_user`).Scan(&appUser); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbound`).Scan(&outbound); err != nil {
		t.Fatal(err)
	}
	if appUser != 2 || outbound != 1 {
		t.Fatalf("dedupe failed: app_user=%d outbound=%d", appUser, outbound)
	}
	var threadID int64
	if err := pool.QueryRow(ctx, `SELECT message_thread_id FROM telegram_outbound WHERE update_id=1`).Scan(&threadID); err != nil || threadID != 4 {
		t.Fatalf("forum thread lost: id=%d err=%v", threadID, err)
	}
	unknown := telegram.Update{UpdateID: 2, Message: &telegram.Message{Chat: telegram.Chat{ID: -999, Type: groupType},
		From: &telegram.User{ID: 100}, Text: helpCommand}}
	if _, err := service.Process(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM app_user`).Scan(&appUser); err != nil || appUser != 2 {
		t.Fatalf("unknown group mutated app_user: %d %v", appUser, err)
	}
	dm := telegram.Update{UpdateID: 3, Message: &telegram.Message{Chat: telegram.Chat{ID: 99, Type: privateType},
		From: &telegram.User{ID: 99}, Text: "/start"}}
	if _, err := service.Process(ctx, dm); err != nil {
		t.Fatal(err)
	}
	var workspaceID string
	if err := pool.QueryRow(ctx, `SELECT id FROM workspace WHERE tg_chat_id=-1001`).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	callback := telegram.Update{UpdateID: 4, Callback: &telegram.CallbackQuery{ID: "cb", From: telegram.User{ID: 99},
		Message: &telegram.Message{MessageID: 123, Chat: telegram.Chat{ID: 99, Type: privateType}}, Data: "dm:on:" + workspaceID}}
	if _, err := service.Process(ctx, callback); err != nil {
		t.Fatal(err)
	}
	var optIn bool
	if err := pool.QueryRow(ctx, `SELECT dm_opt_in FROM membership m JOIN app_user u ON u.id=m.user_id WHERE u.tg_user_id=99`).Scan(&optIn); err != nil || !optIn {
		t.Fatalf("DM opt-in failed: %v %v", optIn, err)
	}
	assertSettingsEdit(ctx, t, pool)
	wrongScope := callback
	wrongScope.UpdateID = 5
	wrong := *callback.Callback
	wrong.Data = "dm:off:" + uuid.NewString()
	wrongScope.Callback = &wrong
	result, err := service.Process(ctx, wrongScope)
	if err != nil || result.CallbackText != "Нет доступа к этой группе" {
		t.Fatalf("scope: %+v %v", result, err)
	}
	if err := pool.QueryRow(ctx, `SELECT dm_opt_in FROM membership m JOIN app_user u ON u.id=m.user_id WHERE u.tg_user_id=99`).Scan(&optIn); err != nil || !optIn {
		t.Fatalf("foreign callback changed consent: %v %v", optIn, err)
	}
	migration := telegram.Update{UpdateID: 6, Message: &telegram.Message{Chat: telegram.Chat{ID: -1001, Type: "group"}, MigrateToChatID: -1002}}
	if _, err := service.Process(ctx, migration); err != nil {
		t.Fatal(err)
	}
	if err := service.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace`).Scan(&appUser); err != nil || appUser != 1 {
		t.Fatalf("migration created duplicate workspace: %d %v", appUser, err)
	}
	testConcurrentDedupe(ctx, t, pool, service)
	testWebhook(t, pool, service)
	testDeliveryFailures(ctx, t, pool, service)
	testMembershipRecheck(ctx, t, pool, workspaceID)
}

func assertSettingsEdit(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	var method string
	if err := pool.QueryRow(ctx, `SELECT method FROM telegram_outbound WHERE update_id=4`).Scan(&method); err != nil || method != "edit" {
		t.Fatalf("settings card edit missing: %s %v", method, err)
	}
}

type fixedChecker struct{}

func (fixedChecker) GetChatMember(context.Context, int64, int64) (string, error) { return "left", nil }

func testMembershipRecheck(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workspaceID string) {
	t.Helper()
	service := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-1001: 11}, "Europe/Moscow", fixedChecker{})
	update := telegram.Update{UpdateID: 11, Callback: &telegram.CallbackQuery{ID: "cb-left", From: telegram.User{ID: 99},
		Message: &telegram.Message{Chat: telegram.Chat{ID: 99, Type: privateType}}, Data: "dm:off:" + workspaceID}}
	result, err := service.Process(ctx, update)
	if err != nil || result.CallbackText != "Нет доступа к этой группе" {
		t.Fatalf("membership recheck: %+v %v", result, err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT m.status FROM membership m JOIN app_user u ON u.id=m.user_id WHERE u.tg_user_id=99`).Scan(&status); err != nil || status != "INACTIVE" {
		t.Fatalf("membership not deactivated: %s %v", status, err)
	}
}

func testConcurrentDedupe(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *identity.Service) {
	t.Helper()
	concurrent := telegram.Update{UpdateID: 8, Message: &telegram.Message{Chat: telegram.Chat{ID: -1002, Type: groupType},
		From: &telegram.User{ID: 99}, Text: helpCommand}}
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if _, err := service.Process(ctx, concurrent); err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()
	if _, err := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-1001: 11}, "Europe/Moscow").Process(ctx, concurrent); err != nil {
		t.Fatal(err)
	}
	var outbound int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbound WHERE update_id=8`).Scan(&outbound); err != nil || outbound != 1 {
		t.Fatalf("concurrent/restarted update duplicated response: %d %v", outbound, err)
	}
}

func testWebhook(t *testing.T, pool *pgxpool.Pool, service *identity.Service) {
	t.Helper()
	webhook := bootstrap.Handler(pool, bootstrap.Webhook(testSecret, service,
		telegram.NewClient("test-token", nil, ""), slog.Default(), &bootstrap.Metrics{}))
	for _, tt := range []struct {
		secret, body string
		want         int
	}{
		{"wrong", `{"update_id":7}`, http.StatusUnauthorized},
		{testSecret, `broken`, http.StatusBadRequest},
		{testSecret, `{}`, http.StatusBadRequest},
		{testSecret, `{"update_id":7}`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodPost, "/telegram/webhook", bytes.NewBufferString(tt.body))
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", tt.secret)
		response := httptest.NewRecorder()
		webhook.ServeHTTP(response, req)
		if response.Code != tt.want {
			t.Fatalf("webhook response=%d want=%d", response.Code, tt.want)
		}
	}
	large := httptest.NewRequest(http.MethodPost, "/telegram/webhook", bytes.NewBuffer(bytes.Repeat([]byte("x"), 1<<20+1)))
	large.Header.Set("X-Telegram-Bot-Api-Secret-Token", testSecret)
	response := httptest.NewRecorder()
	webhook.ServeHTTP(response, large)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large webhook body: %d", response.Code)
	}
}

func testDeliveryFailures(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *identity.Service) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":403}`))
	}))
	defer server.Close()
	client := telegram.NewClient("test-token", server.Client(), server.URL)
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		bootstrap.Deliver(workerCtx, adapterpostgres.NewOutboundStore(pool), client, slog.Default())
		close(done)
	}()
	waitFor(ctx, t, func() bool {
		var unreachable bool
		if err := pool.QueryRow(ctx, `SELECT dm_unreachable FROM app_user WHERE tg_user_id=99`).Scan(&unreachable); err != nil {
			t.Error(err)
			return false
		}
		return unreachable
	})
	stop()
	<-done
	var calls atomic.Int32
	rateLimitServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"parameters":{"retry_after":3}}`))
	}))
	defer rateLimitServer.Close()
	update := telegram.Update{UpdateID: 10, Message: &telegram.Message{Chat: telegram.Chat{ID: -1002, Type: groupType},
		From: &telegram.User{ID: 99}, Text: helpCommand}}
	if _, err := service.Process(ctx, update); err != nil {
		t.Fatal(err)
	}
	rateClient := telegram.NewClient("test-token", rateLimitServer.Client(), rateLimitServer.URL)
	workerCtx, stop = context.WithCancel(ctx)
	done = make(chan struct{})
	go func() {
		bootstrap.Deliver(workerCtx, adapterpostgres.NewOutboundStore(pool), rateClient, slog.Default())
		close(done)
	}()
	waitFor(ctx, t, func() bool {
		var status string
		var attempts int
		if err := pool.QueryRow(ctx, `SELECT status,attempts FROM telegram_outbound WHERE update_id=10`).Scan(&status, &attempts); err != nil {
			t.Error(err)
			return false
		}
		return status == "PENDING" && attempts == 1
	})
	stop()
	<-done
	if calls.Load() != 1 {
		t.Fatalf("429 retried too early: %d calls", calls.Load())
	}
}

func waitFor(ctx context.Context, t *testing.T, condition func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if condition() {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for delivery")
		case <-ticker.C:
		}
	}
}
