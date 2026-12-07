//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestCatalogOrderPreviewAndIdempotentConfirmation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("import_test"),
		postgres.WithUsername("import_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
		map[int64]int64{-2001: 11, -2002: 22}, "Europe/Moscow")
	if err := identityService.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	service := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, func() time.Time { return now })
	process := func(update identity.Update) identity.Result {
		t.Helper()
		result, err := service.Process(ctx, update)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	message := func(updateID, userID, chatID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{
			Chat: identity.Chat{ID: chatID, Type: groupType}, From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)}, Text: cmd}}
	}
	process(message(1, 12, -2001, "/teaimport\nШу | 1 | 100 ₽"))
	assertImportCounts(ctx, t, pool, 0, 0)
	process(message(2, 11, -2001, "/teaadd Шу | шу"))
	process(message(3, 22, -2002, "/catalog"))
	process(message(4, 11, -2001, "/teaimport\n1. «Шу» — 2 шт × 100 ₽\n2) неразборчиво"))
	malformedID := importDraftID(ctx, t, pool, 4)
	assertImportPreview(ctx, t, pool, 4, false, "Строка 2")
	if result := process(importCallback(5, 11, -2001, malformedID)); result.CallbackText != "Исправьте заказ или создайте новый предпросмотр" {
		t.Fatalf("malformed confirmed: %+v", result)
	}
	process(message(6, 11, -2001, "/teaimport\n1. «Шу» — 2 шт × 100 ₽\n2) Габа | 1 | 349,50 ₽\n3) Габа | 2 | 350 ₽"))
	draftID := importDraftID(ctx, t, pool, 6)
	assertImportPreview(ctx, t, pool, 6, true, "возможный дубль")
	if result := process(importCallback(7, 12, -2001, draftID)); result.CallbackText != "Импортирует администратор или редактор" {
		t.Fatalf("member confirmed: %+v", result)
	}
	if result := process(importCallback(8, 22, -2002, draftID)); result.CallbackText != "Предпросмотр недоступен" {
		t.Fatalf("foreign confirmed: %+v", result)
	}
	if result := process(importCallback(9, 11, -2001, draftID)); result.CallbackText != "Импортировано: 1" {
		t.Fatalf("confirmation: %+v", result)
	}
	if result := process(importCallback(10, 11, -2001, draftID)); result.CallbackText != "Уже импортировано: 1" {
		t.Fatalf("repeat confirmation: %+v", result)
	}
	assertImportCounts(ctx, t, pool, 2, 2)
	var status, name string
	var year *int
	if err := pool.QueryRow(ctx, `SELECT name,status,harvest_year FROM tea_item WHERE name='Габа'`).Scan(&name, &status, &year); err != nil || status != "UNAVAILABLE" || year != nil {
		t.Fatalf("imported stock/metadata: %s %s %v %v", name, status, year, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_import_draft SET expires_at=$1`, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := adapterpostgres.NewRetentionStore(pool).Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	assertImportCounts(ctx, t, pool, 2, 0)
}

func importCallback(updateID, userID, chatID int64, id string) identity.Update {
	return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
		From: identity.User{ID: userID}, Message: &identity.Message{Chat: identity.Chat{ID: chatID, Type: groupType}},
		Data: "cat:import:" + id}}
}

func importDraftID(ctx context.Context, t *testing.T, pool *pgxpool.Pool, updateID int64) string {
	t.Helper()
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE update_id=$1`, updateID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var reply identity.SendMessageRequest
	if err := json.Unmarshal(payload, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.ReplyMarkup != nil {
		return strings.TrimPrefix(reply.ReplyMarkup.InlineKeyboard[0][0].Data, "cat:import:")
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_import_draft ORDER BY created_at ASC LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func assertImportPreview(ctx context.Context, t *testing.T, pool *pgxpool.Pool, updateID int64, hasButton bool, text string) {
	t.Helper()
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE update_id=$1`, updateID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var reply identity.SendMessageRequest
	if err := json.Unmarshal(payload, &reply); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(reply.Text, text) || (reply.ReplyMarkup != nil) != hasButton {
		t.Fatalf("preview: %+v", reply)
	}
}

func assertImportCounts(ctx context.Context, t *testing.T, pool *pgxpool.Pool, tea, draft int) {
	t.Helper()
	var gotTea, gotDraft int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_item), (SELECT count(*) FROM tea_import_draft)`).Scan(&gotTea, &gotDraft); err != nil {
		t.Fatal(err)
	}
	if gotTea != tea || gotDraft != draft {
		t.Fatalf("tea/draft count %d/%d, want %d/%d", gotTea, gotDraft, tea, draft)
	}
}
