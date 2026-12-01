package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/jackc/pgx/v5"
)

func Timers(ctx context.Context, store *postgres.CardStore, log *slog.Logger, now func() time.Time) {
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
		if job.Kind == "request_expiry" {
			err = store.ExpireRequest(ctx, job, now().UTC())
		} else {
			err = errors.New("unknown timer kind")
		}
		if err == nil {
			continue
		}
		terminal := job.Attempts >= 6 || job.Kind != "request_expiry"
		if retryErr := store.RetryTimer(ctx, job, retryDelay(job.Attempts, nil), terminal); retryErr != nil {
			log.Error("timer retry failed", "job_id", job.ID, "error", retryErr)
		}
		log.Warn("timer failed", "job_id", job.ID, "kind", job.Kind, "error", err)
	}
}
