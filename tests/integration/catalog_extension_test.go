//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

//nolint:gocognit,gocyclo // One database lifecycle covers the editor, selection, and timer scenario.
func TestCatalogEditorPhotoAndSessionSelection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("catalog_extension_test"),
		postgres.WithUsername("catalog_extension_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	if err := identity.New(adapterpostgres.NewIdentityStore(pool), 777,
		map[int64]int64{-2001: 11, -2002: 22}, "Europe/Moscow").Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	catalog := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, time.Now)
	sessions := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, time.Now)
	group := func(updateID, userID, chatID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{
			From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: cmd}}
	}
	processCatalog := func(update identity.Update) {
		t.Helper()
		if _, err := catalog.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	processSession := func(update identity.Update) {
		t.Helper()
		if _, err := sessions.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	for _, userID := range []int64{11, 12, 13} {
		processCatalog(group(userID, userID, -2001, "/stock"))
	}
	processSession(group(20, 11, -2001, "/role 12 CATALOG_EDITOR"))
	processCatalog(group(21, 12, -2001, "/teaadd Шу | шу"))
	var teaID string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_item WHERE name='Шу'`).Scan(&teaID); err != nil {
		t.Fatal(err)
	}
	edit := fmt.Sprintf("/teaedit %s | 1 | Шуха | шу | прессованный, выдержанный | 2020 | весна | Юньнань | Мастер | Тест | https://example.test/tea", teaID)
	processCatalog(group(22, 12, -2001, edit))
	assertCatalogReply(ctx, t, pool, 22, "версия 2")
	processCatalog(group(23, 12, -2001, edit))
	assertCatalogReply(ctx, t, pool, 23, "Чай изменился")
	photo := group(24, 12, -2001, "")
	photo.Message.Caption = fmt.Sprintf("/teaphoto %s 2", teaID)
	photo.Message.Photo = []identity.PhotoSize{{FileID: "test-photo"}}
	processCatalog(photo)
	assertCatalogReply(ctx, t, pool, 24, "версия 3")
	item, err := catalog.GetItem(ctx, -2001, 13, teaID)
	if err != nil || item.PhotoFileID != "test-photo" || item.HarvestYear == nil || *item.HarvestYear != 2020 || len(item.Tags) != 2 {
		t.Fatalf("metadata lost: %+v %v", item, err)
	}
	for i := 0; i < 11; i++ {
		if _, err := catalog.CreateItem(ctx, -2001, 12, "Editor", domain.Details{Name: fmt.Sprintf("Тест%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	processCatalog(group(40, 13, -2001, "/catalog --page 2"))
	assertCatalogReply(ctx, t, pool, 40, "Тест10")
	page, err := catalog.ListItems(ctx, -2001, 13, "", false, 10)
	if err != nil || len(page) != 2 {
		t.Fatalf("second catalog page: %d %v", len(page), err)
	}
	processCatalog(group(25, 13, -2001, fmt.Sprintf("/teastatus %s available", teaID)))
	assertCatalogReply(ctx, t, pool, 25, "редактор")
	processCatalog(group(26, 12, -2001, fmt.Sprintf("/teastatus %s available", teaID)))
	processSession(group(27, 12, -2001, "/shu"))
	var sessionID string
	var version int64
	if err := pool.QueryRow(ctx, `SELECT id,version FROM tea_session WHERE chat_id=-2001`).Scan(&sessionID, &version); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.SelectTea(ctx, -2001, 13, sessionID, teaID, version); !errors.Is(err, sessionapp.ErrForbidden) {
		t.Fatalf("non-master selected tea: %v", err)
	}
	selected, err := sessions.SelectTea(ctx, -2001, 12, sessionID, teaID, version)
	if err != nil || selected.TeaItemID != teaID || selected.Title != "Шуха" || selected.TeaType != "шу" {
		t.Fatalf("catalog selection: %+v %v", selected, err)
	}
	if _, err := sessions.SelectTea(ctx, -2001, 12, sessionID, teaID, version); !errors.Is(err, sessionapp.ErrConflict) {
		t.Fatalf("stale selection: %v", err)
	}
	processCatalog(group(41, 12, -2001,
		fmt.Sprintf("/recipeadd %s | 95 | 6 | 100 | gongfu | 10,20 | shared", teaID)))
	var recipeID string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_recipe WHERE tea_item_id=$1`, teaID).Scan(&recipeID); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.StartRecipeTimer(ctx, -2001, 12, sessionID, recipeID, 99, selected.Version); !errors.Is(err, sessionapp.ErrNotFound) {
		t.Fatalf("invalid infusion scheduled: %v", err)
	}
	timed, err := sessions.StartRecipeTimer(ctx, -2001, 12, sessionID, recipeID, 1, selected.Version)
	if err != nil || timed.Version != selected.Version+1 || timed.Status != preparingStatus {
		t.Fatalf("manual recipe timer: %+v %v", timed, err)
	}
	processSession(group(42, 12, -2001, "/timerrecipe "+recipeID+" 2"))
	var generation int
	if err := pool.QueryRow(ctx, `SELECT generation FROM timer_job WHERE session_id=$1 AND kind='pour'`, sessionID).Scan(&generation); err != nil || generation != 2 {
		t.Fatalf("recipe timer not replaced: generation=%d %v", generation, err)
	}
	if err := pool.QueryRow(ctx, `SELECT version FROM tea_session WHERE id=$1`, sessionID).Scan(&selected.Version); err != nil {
		t.Fatal(err)
	}
	processSession(group(28, 22, -2002, "/now"))
	if _, err := sessions.SelectTea(ctx, -2002, 22, sessionID, teaID, selected.Version); !errors.Is(err, sessionapp.ErrNotFound) {
		t.Fatalf("foreign workspace selected tea: %v", err)
	}
	processCatalog(group(29, 12, -2001, fmt.Sprintf("/teastatus %s archived", teaID)))
	if _, err := catalog.GetItem(ctx, -2001, 13, teaID); !errors.Is(err, catalogapp.ErrNotFound) {
		t.Fatalf("archived tea visible to member: %v", err)
	}
	if _, err := sessions.SelectTea(ctx, -2001, 12, sessionID, teaID, selected.Version); !errors.Is(err, sessionapp.ErrNotFound) {
		t.Fatalf("archived tea selected: %v", err)
	}
	var linkedID string
	if err := pool.QueryRow(ctx, `SELECT tea_item_id FROM tea_session WHERE id=$1`, sessionID).Scan(&linkedID); err != nil || linkedID != teaID {
		t.Fatalf("historical catalog reference lost: %s %v", linkedID, err)
	}
	processCatalog(group(30, 12, -2001, "/stock"))
	assertCatalogReply(ctx, t, pool, 30, "Чаи не найдены")
	if _, err := catalog.ChangeAvailability(ctx, -2002, 22, "Foreign", teaID, 4, domain.Available, ""); !errors.Is(err, catalogapp.ErrNotFound) {
		t.Fatalf("cross-workspace availability: %v", err)
	}
}
