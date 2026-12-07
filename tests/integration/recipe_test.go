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
	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestRecipesRespectScopeAndPrivacy(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("recipe_test"),
		postgres.WithUsername("recipe_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	service := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, time.Now)
	group := func(updateID, userID, chatID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{
			From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: cmd}}
	}
	private := func(updateID, userID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{
			From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: userID, Type: "private"}, Text: cmd}}
	}
	process := func(update identity.Update) {
		t.Helper()
		if _, err := service.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	for _, member := range []int64{11, 12, 13} {
		process(group(member, member, -2001, "/stock"))
		if _, err := identityService.Process(ctx, private(100+member, member, "/start")); err != nil {
			t.Fatal(err)
		}
	}
	process(group(22, 22, -2002, "/stock"))
	item, err := service.CreateItem(ctx, -2001, 11, testAdminName, domain.Details{Name: "Шу", Category: "шу"})
	if err != nil {
		t.Fatal(err)
	}
	command := func(scope string) string {
		return fmt.Sprintf("/recipeadd %s | 95 | 6.5 | 100 | gongfu | 10,15,20 | %s | Автор | источник | заметка", item.ID, scope)
	}
	process(group(30, 12, -2001, command("shared")))
	assertCatalogReply(ctx, t, pool, 30, "Общий рецепт добавляет администратор")
	process(group(31, 11, -2001, command("personal")))
	assertCatalogReply(ctx, t, pool, 31, "Личный рецепт добавляйте")
	process(group(32, 11, -2001, command("shared")))
	process(group(32, 11, -2001, command("shared")))
	process(private(33, 12, command("personal")))
	process(group(34, 13, -2001, "/recipe "+item.ID))
	assertCatalogReply(ctx, t, pool, 34, "SHARED")
	assertRecipeReplyExcludes(ctx, t, pool, 34, "PERSONAL")
	process(private(35, 12, "/recipe "+item.ID))
	assertCatalogReply(ctx, t, pool, 35, "PERSONAL")
	process(private(36, 13, "/recipe "+item.ID))
	assertCatalogReply(ctx, t, pool, 36, "SHARED")
	assertRecipeReplyExcludes(ctx, t, pool, 36, "PERSONAL")
	var count, privateCount, events, jobs, sessions int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_recipe),
		(SELECT count(*) FROM tea_recipe WHERE scope='PERSONAL'),
		(SELECT count(*) FROM outbox_event WHERE type='TeaRecipeCreated'),
		(SELECT count(*) FROM timer_job),(SELECT count(*) FROM tea_session)`).Scan(
		&count, &privateCount, &events, &jobs, &sessions); err != nil {
		t.Fatal(err)
	}
	if count != 2 || privateCount != 1 || events != 2 || jobs != 0 || sessions != 0 {
		t.Fatalf("recipe side effects: recipes=%d private=%d events=%d jobs=%d sessions=%d",
			count, privateCount, events, jobs, sessions)
	}
	process(group(37, 22, -2002, "/recipe "+item.ID))
	assertCatalogReply(ctx, t, pool, 37, "Чай не найден")
	process(private(38, 22, "/recipe "+item.ID))
	assertCatalogReply(ctx, t, pool, 38, "Нет доступа")
}

func assertRecipeReplyExcludes(ctx context.Context, t *testing.T, pool *pgxpool.Pool, updateID int64, excluded string) {
	t.Helper()
	var payload []byte
	if err := pool.QueryRow(ctx, `SELECT payload FROM telegram_outbound WHERE bot_id=777 AND update_id=$1`,
		updateID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var reply identity.SendMessageRequest
	if err := json.Unmarshal(payload, &reply); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(reply.Text, excluded) {
		t.Fatalf("reply %d leaked %q: %s", updateID, excluded, reply.Text)
	}
}
