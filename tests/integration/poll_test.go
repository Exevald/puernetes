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
	identity "github.com/Exevald/puernetes/internal/identity/app"
	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

//nolint:gocognit,gocyclo // One database lifecycle verifies vote deduplication through final resolution.
func TestTeaPollVotesCloseAndTie(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("poll_test"),
		postgres.WithUsername("poll_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	identityService := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-2001: 11, -2002: 22}, "Europe/Moscow")
	if err := identityService.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Hour)
	now := start
	service := pollapp.New(adapterpostgres.NewPollStore(pool), 777, func() time.Time { return now }, func(int) int { return 0 })
	message := func(updateID, userID, chatID int64, cmd string) identity.Update {
		return identity.Update{UpdateID: updateID, Message: &identity.Message{From: &identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Chat: identity.Chat{ID: chatID, Type: groupType}, Text: cmd}}
	}
	callback := func(updateID, userID, chatID, messageID int64, data string) identity.Update {
		return identity.Update{UpdateID: updateID, Callback: &identity.CallbackQuery{ID: fmt.Sprint(updateID),
			From:    identity.User{ID: userID, FirstName: fmt.Sprint(userID)},
			Message: &identity.Message{MessageID: messageID, Chat: identity.Chat{ID: chatID, Type: groupType}}, Data: data}}
	}
	process := func(update identity.Update) identity.Result {
		t.Helper()
		result, err := service.Process(ctx, update)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	create := message(1, 11, -2001, "/poll 1m | Шу | Шен")
	process(create)
	process(create)
	var id string
	if err := pool.QueryRow(ctx, `SELECT id FROM tea_poll`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var pollCount, jobCount, eventCount int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM tea_poll),
		(SELECT count(*) FROM timer_job WHERE kind='poll_close'),
		(SELECT count(*) FROM outbox_event WHERE type='TeaPollCreated')`).Scan(&pollCount, &jobCount, &eventCount); err != nil {
		t.Fatal(err)
	}
	if pollCount != 1 || jobCount != 1 || eventCount != 1 {
		t.Fatalf("duplicate create: %d %d %d", pollCount, jobCount, eventCount)
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_poll SET card_message_id=123 WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if got := process(callback(2, 12, -2001, 122, "p:v:"+id+":1")).CallbackText; got != testStaleButton {
		t.Fatalf("old card: %q", got)
	}
	if got := process(callback(3, 12, -2002, 123, "p:v:"+id+":1")).CallbackText; got != testStaleButton {
		t.Fatalf("foreign workspace: %q", got)
	}
	if got := process(callback(4, 12, -2001, 123, "p:v:"+id+":1")).CallbackText; got != testVoteAccepted {
		t.Fatalf("first vote: %q", got)
	}
	if got := process(callback(5, 12, -2001, 123, "p:v:"+id+":2")).CallbackText; got != testVoteAccepted {
		t.Fatalf("changed vote: %q", got)
	}
	if got := process(callback(6, 13, -2001, 123, "p:v:"+id+":1")).CallbackText; got != testVoteAccepted {
		t.Fatalf("tie vote: %q", got)
	}
	if got := process(callback(7, 13, -2001, 123, "p:v:"+id+":1")).CallbackText; got != "Вы уже выбрали этот вариант" {
		t.Fatalf("duplicate vote: %q", got)
	}
	var votes int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_vote`).Scan(&votes); err != nil || votes != 2 {
		t.Fatalf("unique votes %d: %v", votes, err)
	}
	apiList, err := service.List(ctx, -2001, 12)
	if err != nil || len(apiList) != 1 || apiList[0].Options[0].Votes != 1 || apiList[0].Options[1].Votes != 1 {
		t.Fatalf("list: %+v %v", apiList, err)
	}
	if _, err := service.Vote(ctx, -2002, 22, id, 1, apiList[0].Version); !errors.Is(err, pollapp.ErrNotFound) {
		t.Fatalf("foreign API vote: %v", err)
	}
	if _, err := service.Vote(ctx, -2001, 12, id, 1, 1); !errors.Is(err, pollapp.ErrConflict) {
		t.Fatalf("stale API vote: %v", err)
	}
	cardStore := adapterpostgres.NewCardStore(pool)
	job, err := cardStore.ClaimTimer(ctx)
	if err != nil || job.Kind != "poll_close" {
		t.Fatalf("claim: %+v %v", job, err)
	}
	now = start.Add(2 * time.Minute)
	if err := cardStore.ClosePoll(ctx, job, now); err != nil {
		t.Fatal(err)
	}
	if got := process(callback(8, 12, -2001, 123, "p:v:"+id+":1")).CallbackText; got != "Голосование закрыто или вариант недоступен" {
		t.Fatalf("late vote: %q", got)
	}
	if got := process(callback(9, 12, -2001, 123, "p:c:"+id+":1")).CallbackText; got != "Выбор делает создатель или администратор" {
		t.Fatalf("unauthorized resolution: %q", got)
	}
	if got := process(callback(10, 11, -2001, 123, "p:r:"+id+":0")).CallbackText; got != "Предложение выбрано" {
		t.Fatalf("roulette: %q", got)
	}
	var status string
	var winner int
	if err := pool.QueryRow(ctx, `SELECT status,winner_position FROM tea_poll WHERE id=$1`, id).Scan(&status, &winner); err != nil || status != "CLOSED" || winner != 1 {
		t.Fatalf("result: %s %d %v", status, winner, err)
	}
	var sessions int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tea_session`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("poll created session: %d %v", sessions, err)
	}
}

func TestTeaPollDomainNoVotesAndRepeatedClose(t *testing.T) {
	start := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	poll := domain.Poll{Status: "OPEN", ClosesAt: start, Options: []domain.Option{{Position: 1, Title: "Шу"}, {Position: 2, Title: "Шен"}}, Version: 1}
	if !poll.Close(start) || poll.Winner != 0 || poll.Status != "CLOSED" || poll.Close(start) {
		t.Fatalf("unexpected close: %+v", poll)
	}
	if err := poll.Resolve(1); !errors.Is(err, domain.ErrChoice) {
		t.Fatalf("zero-vote winner: %v", err)
	}
}
