package bootstrap

import (
	"context"
	"log/slog"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
)

func Retention(ctx context.Context, store *postgres.RetentionStore, log *slog.Logger, now func() time.Time) {
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		count, err := store.Prune(ctx, now().UTC())
		if err != nil && ctx.Err() == nil {
			log.Error("retention failed", "operation", "retention", "error", err)
		} else if err == nil && count > 0 {
			log.Info("retention completed", "operation", "retention", "sessions", count)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
