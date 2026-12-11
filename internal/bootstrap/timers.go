package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/jackc/pgx/v5"
)

const factDailyKind = "daily_fact"
const factManualKind = "manual_fact"

func Timers(ctx context.Context, store *postgres.CardStore, log *slog.Logger, now func() time.Time, clients ...*telegram.Client) {
	var client *telegram.Client
	if len(clients) > 0 {
		client = clients[0]
	}
	runTimers(ctx, store, nil, log, now, client, false)
}

func TimersWithFacts(ctx context.Context, store *postgres.CardStore, facts *postgres.FactStore,
	log *slog.Logger, now func() time.Time, client *telegram.Client, enabled bool) {
	runTimers(ctx, store, facts, log, now, client, enabled)
}

func runTimers(ctx context.Context, store *postgres.CardStore, facts *postgres.FactStore,
	log *slog.Logger, now func() time.Time, client *telegram.Client, enabled bool) {
	for ctx.Err() == nil {
		job, err := store.ClaimTimer(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			pause(ctx, time.Second)
			continue
		}
		if err != nil {
			log.Error("timer claim failed", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		switch {
		case job.Kind == "request_expiry":
			err = store.ExpireRequest(ctx, job, now().UTC())
		case job.Kind == "poll_close":
			err = store.ClosePoll(ctx, job, now().UTC())
		case job.Kind == factDailyKind || job.Kind == factManualKind:
			if facts == nil {
				err = errors.New("fact store unavailable")
			} else {
				err = DeliverFact(ctx, facts, client, job, now().UTC(), enabled)
			}
		case client != nil:
			err = deliverReminder(ctx, store, client, job, now().UTC())
		default:
			err = errors.New("timer transport unavailable")
		}
		if err == nil {
			continue
		}
		var apiErr *telegram.APIError
		terminal := job.Attempts >= 6 || !knownTimerKind(job.Kind) || (errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != 429)
		if retryErr := store.RetryTimer(ctx, job, retryDelay(job.Attempts, apiErr), terminal); retryErr != nil {
			log.Error("timer retry failed", "job_id", job.ID, "error", retryErr)
		}
		log.Warn("timer failed", "job_id", job.ID, "kind", job.Kind, "error", err)
	}
}

func knownTimerKind(kind string) bool {
	switch kind {
	case "request_expiry", "poll_close", "water", "brew", "pour", "planned_start", "ready_group", factDailyKind, factManualKind:
		return true
	default:
		return false
	}
}

func DeliverFact(ctx context.Context, store *postgres.FactStore, client *telegram.Client,
	job postgres.TimerJob, now time.Time, enabled bool) error {
	if enabled {
		available, err := store.ReassignJob(ctx, job)
		if err != nil {
			return err
		}
		if !available {
			return store.FinishJob(ctx, job, "SKIPPED", 0, now)
		}
	}
	message, err := store.LoadJob(ctx, job)
	if err != nil {
		return err
	}
	if message.Status != "PENDING" || !enabled || !message.Publishable || !message.WorkspaceEnabled ||
		(job.Kind == factDailyKind && !message.DailyEnabled) ||
		(job.ExpiresAt != nil && now.After(*job.ExpiresAt)) {
		return store.FinishJob(ctx, job, "SKIPPED", 0, now)
	}
	if job.Kind == factDailyKind {
		zone, err := time.LoadLocation(message.Timezone)
		if err != nil {
			return err
		}
		if now.In(zone).Format("2006-01-02") != message.LocalDate.Format("2006-01-02") {
			return store.FinishJob(ctx, job, "SKIPPED", 0, now)
		}
	}
	if client == nil {
		return errors.New("fact transport unavailable")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	label := "🍵 Факт дня\n\n"
	if job.Kind == factManualKind {
		label = "🍵 Чайный факт\n\n"
	}
	messageID, err := client.SendMessageRef(sendCtx, telegram.SendMessageRequest{
		ChatID: message.ChatID, MessageThreadID: message.ThreadID, Text: label + message.Text + "\n\n↗ Источник: " + message.SourceURL})
	cancel()
	if err == nil {
		return store.FinishJob(ctx, job, "SENT", messageID, now)
	}
	var apiErr *telegram.APIError
	if errors.As(err, &apiErr) && apiErr.Code == 429 {
		return err
	}
	status := "UNCERTAIN"
	if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 {
		status = "FAILED"
	}
	return store.FinishJob(ctx, job, status, 0, now)
}

func deliverReminder(ctx context.Context, store *postgres.CardStore, client *telegram.Client, job postgres.TimerJob, now time.Time) error {
	if !knownTimerKind(job.Kind) {
		return errors.New("unknown timer kind")
	}
	reminder, skip, err := store.Reminder(ctx, job, now)
	if err != nil {
		return err
	}
	if skip {
		return store.FinishTimer(ctx, job, "DONE")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = client.SendMessage(sendCtx, telegram.SendMessageRequest{ChatID: reminder.ChatID, MessageThreadID: reminder.ThreadID, Text: reminder.Text})
	cancel()
	if err != nil {
		return err
	}
	return store.FinishTimer(ctx, job, "DONE")
}
