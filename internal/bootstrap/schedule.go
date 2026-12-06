package bootstrap

import (
	"context"
	"log/slog"
	"time"
)

type ScheduleMaterializer interface {
	Materialize(context.Context) (int, error)
}

func MaterializeSchedules(ctx context.Context, materializer ScheduleMaterializer, log *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		count, err := materializer.Materialize(ctx)
		if err != nil && ctx.Err() == nil {
			log.Error("schedule materialization failed", "operation", "materialize_schedule", "error", err)
		} else if err == nil && count > 0 {
			log.Info("schedule materialized", "operation", "materialize_schedule", "occurrences", count)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
