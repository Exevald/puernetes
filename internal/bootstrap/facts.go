package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	facts "github.com/Exevald/puernetes/internal/facts/app"
)

type FactCollector interface {
	Collect(context.Context) ([]facts.Candidate, error)
}

type FactPublisher interface {
	Ingest(context.Context, []facts.Candidate) (int, error)
	Materialize(context.Context) (int, error)
}

func Facts(ctx context.Context, publisher FactPublisher, collector FactCollector, log *slog.Logger, now func() time.Time) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	var nextCollect time.Time
	for ctx.Err() == nil {
		if !now().Before(nextCollect) {
			err := collectFacts(ctx, publisher, collector)
			if err != nil {
				log.Warn("fact collection failed", "operation", "collect_facts", "error", err)
				nextCollect = now().Add(time.Hour)
			} else {
				nextCollect = now().Add(7 * 24 * time.Hour)
			}
		}
		if count, err := publisher.Materialize(ctx); err != nil && ctx.Err() == nil {
			log.Warn("fact materialization failed", "operation", "materialize_facts", "error", err)
		} else if count > 0 {
			log.Info("fact releases scheduled", "count", count)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func collectFacts(ctx context.Context, publisher FactPublisher, collector FactCollector) error {
	collectCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	items, err := collector.Collect(collectCtx)
	cancel()
	if len(items) == 0 {
		return err
	}
	ingestCtx, ingestCancel := context.WithTimeout(ctx, 15*time.Second)
	defer ingestCancel()
	_, ingestErr := publisher.Ingest(ingestCtx, items)
	return errors.Join(err, ingestErr)
}
