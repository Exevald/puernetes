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
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestRandomAvailableTeaScopeAndFilters(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("random_test"),
		postgres.WithUsername("random_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	chosenFrom := 0
	service := catalogapp.New(adapterpostgres.NewCatalogStore(pool), 777, time.Now,
		func(n int) int { chosenFrom = n; return n - 1 })
	process := func(updateID, userID, chatID int64, cmd string) {
		t.Helper()
		update := identity.Update{UpdateID: updateID, Message: &identity.Message{
			From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: cmd}}
		if _, err := service.Process(ctx, update); err != nil {
			t.Fatal(err)
		}
	}
	process(1, 11, -2001, "/stock")
	process(2, 22, -2002, "/stock")
	if _, err := service.RandomItem(ctx, -2001, 11, ""); !errors.Is(err, catalogapp.ErrNoEligible) {
		t.Fatalf("empty catalog: %v", err)
	}
	availableA := createRandomTea(ctx, t, service, -2001, 11, "А", "шу", domain.Available)
	availableB := createRandomTea(ctx, t, service, -2001, 11, "Б", "шу", domain.Available)
	createRandomTea(ctx, t, service, -2001, 11, "В", "шу", domain.Unavailable)
	createRandomTea(ctx, t, service, -2001, 11, "Г", "шу", domain.Archived)
	createRandomTea(ctx, t, service, -2002, 22, "Чужой", "шу", domain.Available)
	if _, err := service.RandomItem(ctx, -2001, 11, "шен"); !errors.Is(err, catalogapp.ErrNoEligible) {
		t.Fatalf("empty category: %v", err)
	}
	before := catalogStateCounts(ctx, t, pool)
	process(3, 12, -2001, "/random ШУ")
	result, err := service.RandomItem(ctx, -2001, 12, "шу")
	if err != nil || result.EligibleCount != 2 || chosenFrom != 2 || result.Category != "шу" {
		t.Fatalf("random result: %+v, n=%d: %v", result, chosenFrom, err)
	}
	wantID := availableA.ID
	if availableB.ID > wantID {
		wantID = availableB.ID
	}
	if result.Item.ID != wantID || result.Item.Status != domain.Available {
		t.Fatalf("selected ineligible or wrong item: %+v; want %s", result.Item, wantID)
	}
	assertCatalogReply(ctx, t, pool, 3, result.Item.Name)
	process(4, 12, -2001, "/random шен")
	assertCatalogReply(ctx, t, pool, 4, "Доступных чаёв")
	if _, err := service.RandomItem(ctx, -2002, 12, "шу"); !errors.Is(err, catalogapp.ErrNotFound) {
		t.Fatalf("foreign workspace accepted caller: %v", err)
	}
	after := catalogStateCounts(ctx, t, pool)
	if before != after {
		t.Fatalf("random mutated catalog/session/audit: before %+v after %+v", before, after)
	}
}

func createRandomTea(ctx context.Context, t *testing.T, service *catalogapp.Service, chatID, userID int64,
	name, category string, status domain.Status) domain.Item {
	t.Helper()
	item, err := service.CreateItem(ctx, chatID, userID, testAdminName, domain.Details{Name: name, Category: category})
	if err != nil {
		t.Fatal(err)
	}
	if status != domain.Unavailable {
		item, err = service.ChangeAvailability(ctx, chatID, userID, testAdminName, item.ID, item.Version, status, "fixture")
		if err != nil {
			t.Fatal(err)
		}
	}
	return item
}

type catalogCounts struct{ tea, audit, session int }

func catalogStateCounts(ctx context.Context, t *testing.T, pool *pgxpool.Pool) catalogCounts {
	t.Helper()
	var counts catalogCounts
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_item),
		(SELECT count(*) FROM tea_availability_audit),(SELECT count(*) FROM tea_session)`).Scan(
		&counts.tea, &counts.audit, &counts.session); err != nil {
		t.Fatal(err)
	}
	return counts
}
