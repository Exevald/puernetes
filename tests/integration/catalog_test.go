//go:build integration

package integration_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestCatalogAvailabilityScopeAndVersions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("catalog_test"),
		postgres.WithUsername("catalog_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	message := func(updateID, userID, chatID int64, command string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: command}}
	}
	process := func(update identity.Update) identity.Result {
		t.Helper()
		result, err := service.Process(ctx, update)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	process(message(1, 12, -2001, "/teaadd Нельзя | шу"))
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_item`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("member added tea: %d %v", count, err)
	}
	add := message(2, 11, -2001, "/teaadd Шуха | шу")
	process(add)
	process(add)
	var itemID, workspaceID, status string
	var version int64
	if err := pool.QueryRow(ctx, `SELECT id,workspace_id,status,version FROM tea_item`).Scan(&itemID, &workspaceID, &status, &version); err != nil {
		t.Fatal(err)
	}
	if status != "UNAVAILABLE" || version != 1 {
		t.Fatalf("unsafe default: %s v%d", status, version)
	}
	process(message(3, 12, -2001, "/stock"))
	assertCatalogReply(ctx, t, pool, 3, "Чаи не найдены")
	process(message(4, 12, -2001, "/catalog"))
	assertCatalogReply(ctx, t, pool, 4, "Шуха")
	assertCatalogCallbacks(t, process, itemID)
	process(message(9, 12, -2001, "/stock"))
	assertCatalogReply(ctx, t, pool, 9, "Шуха")
	year := 2020
	newName := domain.Details{Name: " Шуха 2020 ", Category: "шу", Tags: []string{"прессованный"},
		HarvestYear: &year, Season: "весна", Region: "Юньнань", Producer: "Мастер",
		Description: "Тестовая позиция", SourceURL: "https://example.test/tea", PhotoFileID: "test-file-id"}
	if _, err := service.UpdateItem(ctx, -2001, 12, "Member", itemID, 2, newName); !errors.Is(err, catalogapp.ErrForbidden) {
		t.Fatalf("member edited metadata: %v", err)
	}
	if _, err := service.UpdateItem(ctx, -2002, 22, "Admin2", itemID, 2, newName); !errors.Is(err, catalogapp.ErrNotFound) {
		t.Fatalf("foreign workspace edited metadata: %v", err)
	}
	updated, err := service.UpdateItem(ctx, -2001, 11, "Admin1", itemID, 2, newName)
	if err != nil || updated.Version != 3 {
		t.Fatalf("metadata update: %+v %v", updated, err)
	}
	if updated.Name != "Шуха 2020" || updated.HarvestYear == nil || *updated.HarvestYear != year {
		t.Fatalf("metadata normalization: %+v", updated)
	}
	if _, err := service.UpdateItem(ctx, -2001, 11, "Admin1", itemID, 2, newName); !errors.Is(err, catalogapp.ErrConflict) {
		t.Fatalf("stale metadata edit: %v", err)
	}
	process(message(15, 22, -2002, "/catalog"))
	if list, err := service.ListItems(ctx, -2002, 22, "Шуха", true, 0); err != nil || len(list) != 0 {
		t.Fatalf("cross-workspace list: %v %v", list, err)
	}
	if list, err := service.ListItems(ctx, -2001, 12, "прессованный", true, 0); err != nil || len(list) != 1 || list[0].ID != itemID {
		t.Fatalf("tag search: %v %v", list, err)
	}
	archived, err := service.ChangeAvailability(ctx, -2001, 11, "Admin1", itemID, 3, domain.Archived, "закончили")
	if err != nil || archived.Version != 4 {
		t.Fatalf("archive: %+v %v", archived, err)
	}
	process(message(10, 12, -2001, "/catalog"))
	assertCatalogReply(ctx, t, pool, 10, "Чаи не найдены")
	assertCatalogAudit(ctx, t, pool, workspaceID, itemID)
}

func assertCatalogCallbacks(t *testing.T, process func(identity.Update) identity.Result, itemID string) {
	t.Helper()
	callback := func(updateID, userID, chatID int64, value string, version int64) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
			From: identity.User{ID: userID}, Message: &identity.Message{Chat: identity.Chat{ID: chatID, Type: groupType}},
			Data: fmt.Sprintf("cat:%s:%s:%d", value, itemID, version)}}
	}
	for _, test := range []struct {
		updateID, userID, chatID int64
		value, want              string
	}{
		{5, 12, -2001, "a", "Каталог меняет администратор или редактор"},
		{6, 11, -2002, "a", "Нет доступа"},
		{7, 11, -2001, "a", "Статус обновлён"},
		{8, 11, -2001, "u", testStaleButton},
	} {
		result := process(callback(test.updateID, test.userID, test.chatID, test.value, 1))
		if result.CallbackText != test.want {
			t.Fatalf("callback %d: %+v; want %q", test.updateID, result, test.want)
		}
	}
}

func assertCatalogAudit(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workspaceID, itemID string) {
	t.Helper()
	var audits, events int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_availability_audit WHERE workspace_id=$1),
		(SELECT count(*) FROM outbox_event WHERE workspace_id=$1 AND type LIKE 'Tea%')`, workspaceID).Scan(&audits, &events); err != nil {
		t.Fatal(err)
	}
	if audits != 3 || events != 4 {
		t.Fatalf("audit/outbox mismatch: %d/%d", audits, events)
	}
	var dbVersion int64
	if err := pool.QueryRow(ctx, `SELECT version FROM tea_item WHERE id=$1`, itemID).Scan(&dbVersion); err != nil || dbVersion != 4 {
		t.Fatalf("wrong final version: %d %v", dbVersion, err)
	}
}

func assertCatalogReply(ctx context.Context, t *testing.T, pool *pgxpool.Pool, updateID int64, want string) {
	t.Helper()
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=$1`, updateID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var reply identity.SendMessageRequest
	if err := json.Unmarshal(payload, &reply); err != nil || !strings.Contains(reply.Text, want) {
		t.Fatalf("reply %d: %+v %v", updateID, reply, err)
	}
}
