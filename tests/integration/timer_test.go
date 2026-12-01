//go:build integration

package integration_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	adapterpostgres "github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/Exevald/puernetes/internal/bootstrap"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const timerDoneStatus = "DONE"

func TestTeaTimerGenerationAndDelivery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine", postgres.WithDatabase("timer_test"),
		postgres.WithUsername("timer_test"), postgres.WithPassword("test-only-password"), postgres.BasicWaitStrategies())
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
	if err := identity.New(adapterpostgres.NewIdentityStore(pool), 777, map[int64]int64{-3001: 11}, "Europe/Moscow").Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	service := sessionapp.New(adapterpostgres.NewSessionStore(pool), 777, time.Now)
	assertNonAdminCannotEnableReady(ctx, t, pool, service)
	updateID := int64(0)
	command := func(value string) {
		updateID++
		_, err := service.Process(ctx, identity.Update{UpdateID: updateID, Message: &identity.Message{Chat: identity.Chat{ID: -3001, Type: groupType},
			From: &identity.User{ID: 11, FirstName: "Master"}, Text: value}})
		if err != nil {
			t.Fatal(value, err)
		}
	}
	command("/tea")
	command("/timer 1s")
	var sessionID string
	var firstGeneration int64
	if err := pool.QueryRow(ctx, `SELECT session_id,generation FROM timer_job WHERE kind='water'`).Scan(&sessionID, &firstGeneration); err != nil {
		t.Fatal(err)
	}
	command("/timer 2s")
	var nextGeneration int64
	if err := pool.QueryRow(ctx, `SELECT generation FROM timer_job WHERE kind='water'`).Scan(&nextGeneration); err != nil || nextGeneration != firstGeneration+1 {
		t.Fatalf("replacement: %d %v", nextGeneration, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET due_at=now()-interval '1 second' WHERE kind='water'`); err != nil {
		t.Fatal(err)
	}
	store := adapterpostgres.NewCardStore(pool)
	claimed, err := store.ClaimTimer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	command("/timer cancel water")
	_, skip, err := store.Reminder(ctx, claimed, time.Now())
	if err != nil || !skip {
		t.Fatalf("canceled timer remained deliverable: %v %v", skip, err)
	}
	if err := store.FinishTimer(ctx, claimed, timerDoneStatus); !errors.Is(err, sessionapp.ErrConflict) {
		t.Fatalf("stale claim completed: %v", err)
	}
	verifyRescheduleInvalidatesTimer(ctx, t, pool, command)
	command("/timer pour 1s")
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET due_at=now()-interval '1 second' WHERE kind='pour'`); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":429,"parameters":{"retry_after":1}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		bootstrap.Timers(workerCtx, store, telegramTestLogger(), time.Now, telegram.NewClient("test-token", server.Client(), server.URL))
		close(done)
	}()
	waitFor(ctx, t, func() bool {
		var status string
		if err := pool.QueryRow(ctx, `SELECT status FROM timer_job WHERE kind='pour'`).Scan(&status); err != nil {
			t.Error(err)
			return false
		}
		return status == timerDoneStatus
	})
	stop()
	<-done
	if calls.Load() != 2 {
		t.Fatalf("expected 429 retry then one group reminder, got %d", calls.Load())
	}
	command("/ready")
	var readyJobs int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM timer_job WHERE kind='ready_group'`).Scan(&readyJobs); err != nil || readyJobs != 0 {
		t.Fatalf("READY push enabled by default: %d %v", readyJobs, err)
	}
	command("/finish")
	command("/notify ready on")
	local := time.Now().In(time.FixedZone("test", 3*3600))
	start := local.Hour()*60 + local.Minute()
	end := (start + 2) % 1440
	command(fmt.Sprintf("/quiet %02d:%02d-%02d:%02d", start/60, start%60, end/60, end%60))
	command("/tea")
	command("/ready")
	job, err := store.ClaimTimer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != "ready_group" {
		t.Fatalf("unexpected job: %s", job.Kind)
	}
	_, skip, err = store.Reminder(ctx, job, time.Now())
	if err != nil || !skip {
		t.Fatalf("quiet READY delivered: %v %v", skip, err)
	}
	if err := store.FinishTimer(ctx, job, timerDoneStatus); err != nil {
		t.Fatal(err)
	}
	verifyPlannedReminder(ctx, t, pool, store, command)
}

func assertNonAdminCannotEnableReady(ctx context.Context, t *testing.T, pool *pgxpool.Pool, service *sessionapp.Service) {
	t.Helper()
	_, err := service.Process(ctx, identity.Update{UpdateID: 999, Message: &identity.Message{Chat: identity.Chat{ID: -3001, Type: groupType},
		From: &identity.User{ID: 12, FirstName: "Member"}, Text: "/notify ready on"}})
	if err != nil {
		t.Fatal(err)
	}
	var enabled bool
	if err := pool.QueryRow(ctx, `SELECT ready_group_notification FROM workspace WHERE tg_chat_id=-3001`).Scan(&enabled); err != nil || enabled {
		t.Fatalf("member changed READY setting: %v %v", enabled, err)
	}
}

func verifyRescheduleInvalidatesTimer(ctx context.Context, t *testing.T, pool *pgxpool.Pool, command func(string)) {
	t.Helper()
	command("/timer water 5m")
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	command("/time " + time.Now().In(zone).Add(time.Hour).Format("2006-01-02 15:04"))
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM timer_job WHERE kind='water'`).Scan(&status); err != nil || status != timerDoneStatus {
		t.Fatalf("rescheduled session retained old timer: %s %v", status, err)
	}
}

func verifyPlannedReminder(ctx context.Context, t *testing.T, pool *pgxpool.Pool, store *adapterpostgres.CardStore, command func(string)) {
	t.Helper()
	command("/quiet off")
	command("/finish")
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().In(zone).Add(time.Hour)
	command("/tea в " + start.Format("2006-01-02 15:04"))
	var sessionID string
	var generation int64
	if err := pool.QueryRow(ctx, `SELECT session_id,generation FROM timer_job WHERE kind='planned_start' ORDER BY due_at DESC LIMIT 1`).Scan(&sessionID, &generation); err != nil {
		t.Fatal(err)
	}
	command("/time " + start.Add(time.Hour).Format("2006-01-02 15:04"))
	var next int64
	if err := pool.QueryRow(ctx, `SELECT generation FROM timer_job WHERE session_id=$1 AND kind='planned_start'`, sessionID).Scan(&next); err != nil || next != generation+1 {
		t.Fatalf("planned reminder not rescheduled: %d %v", next, err)
	}
	due := time.Now().Add(-time.Second).UTC()
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET due_at=$2,expires_at=$3 WHERE session_id=$1 AND kind='planned_start'`, sessionID, due, due.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE tea_session SET planned_at=$2 WHERE id=$1`, sessionID, due); err != nil {
		t.Fatal(err)
	}
	job := claimOneAndReclaim(ctx, t, pool, store)
	if job.ExpiresAt == nil {
		t.Fatal("missing reminder expiry")
	}
	if _, skip, err := store.Reminder(ctx, job, job.ExpiresAt.Add(time.Second)); err != nil || !skip {
		t.Fatalf("late reminder not suppressed: %v %v", skip, err)
	}
	reminder, skip, err := store.Reminder(ctx, job, time.Now())
	if err != nil || skip || reminder.Text == "" {
		t.Fatalf("planned reminder: %+v %v %v", reminder, skip, err)
	}
	if err := store.FinishTimer(ctx, job, timerDoneStatus); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET status='FAILED' WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RequeueFailed(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM timer_job WHERE id=$1`, job.ID).Scan(&status); err != nil || status != "PENDING" {
		t.Fatalf("operator requeue: %s %v", status, err)
	}
	command("/cancel")
	if err := pool.QueryRow(ctx, `SELECT status FROM timer_job WHERE id=$1`, job.ID).Scan(&status); err != nil || status != timerDoneStatus {
		t.Fatalf("cancel planned reminder: %s %v", status, err)
	}
	command("/tea")
	command("/ready")
	readyJob, err := store.ClaimTimer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reminder, skip, err = store.Reminder(ctx, readyJob, time.Now())
	if err != nil || skip || reminder.Text != "🍵 Чай готов." {
		t.Fatalf("enabled READY: %+v %v %v", reminder, skip, err)
	}
}

func claimOneAndReclaim(ctx context.Context, t *testing.T, pool *pgxpool.Pool, store *adapterpostgres.CardStore) adapterpostgres.TimerJob {
	t.Helper()
	type claim struct {
		job adapterpostgres.TimerJob
		err error
	}
	results := make(chan claim, 2)
	for range 2 {
		go func() { j, e := store.ClaimTimer(ctx); results <- claim{j, e} }()
	}
	a, b := <-results, <-results
	var job adapterpostgres.TimerJob
	switch {
	case a.err == nil && errors.Is(b.err, pgx.ErrNoRows):
		job = a.job
	case b.err == nil && errors.Is(a.err, pgx.ErrNoRows):
		job = b.job
	default:
		t.Fatalf("concurrent claims: %v %v", a.err, b.err)
	}
	if _, err := pool.Exec(ctx, `UPDATE timer_job SET lease_until=now()-interval '1 second' WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := store.ClaimTimer(ctx)
	if err != nil || reclaimed.ID != job.ID || reclaimed.Attempts != job.Attempts+1 {
		t.Fatalf("lease reclaim: %+v %v", reclaimed, err)
	}
	if _, skip, err := store.Reminder(ctx, job, time.Now()); err != nil || !skip {
		t.Fatalf("old lease remained valid: %v %v", skip, err)
	}
	return reclaimed
}

func telegramTestLogger() *slog.Logger { return slog.Default() }
