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

func Timers(ctx context.Context, store *postgres.CardStore, log *slog.Logger, now func() time.Time, clients ...*telegram.Client) {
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
		case len(clients) > 0 && clients[0] != nil:
			err = deliverReminder(ctx, store, clients[0], job, now().UTC())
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
	case "request_expiry", "poll_close", "water", "brew", "pour", "planned_start", "ready_group":
		return true
	default:
		return false
	}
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
