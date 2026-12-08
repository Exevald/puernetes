package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"time"

	facts "github.com/Exevald/puernetes/internal/facts/app"
	"github.com/Exevald/puernetes/internal/facts/gemini"
	"github.com/Exevald/puernetes/internal/facts/source"
)

type factSourceAdapter struct{ collector *source.Collector }

type FactPublisher interface {
	Materialize(context.Context) (int, error)
}

func (a factSourceAdapter) CollectRecords(ctx context.Context) ([]facts.SourceRecord, error) {
	records, err := a.collector.CollectRecords(ctx)
	out := make([]facts.SourceRecord, 0, len(records))
	for _, r := range records {
		out = append(out, facts.SourceRecord{Provider: r.Provider, ExternalID: r.ExternalID, SourceURL: r.URL, Category: r.Category, Revision: r.Revision, Fields: r.Fields})
	}
	return out, err
}

type factWriterAdapter struct{ client *gemini.Client }

func (a factWriterAdapter) Generate(ctx context.Context, r facts.SourceRecord) (facts.Draft, error) {
	d, err := a.client.Generate(ctx, gemini.Input{Provider: r.Provider, ExternalID: r.ExternalID, Category: r.Category, URL: r.SourceURL, Fields: r.Fields})
	if errors.Is(err, gemini.ErrInvalidDraft) || errors.Is(err, gemini.ErrRejected) {
		return facts.Draft{}, facts.ErrUnusableDraft
	}
	return convertDraft(d), err
}
func (a factWriterAdapter) Verify(ctx context.Context, r facts.SourceRecord, d facts.Draft) (bool, error) {
	evidence := make([]gemini.Evidence, 0, len(d.Evidence))
	for _, e := range d.Evidence {
		evidence = append(evidence, gemini.Evidence{Field: e.Field, Quote: e.Quote})
	}
	return a.client.Verify(ctx, gemini.Input{Provider: r.Provider, ExternalID: r.ExternalID, Category: r.Category, URL: r.SourceURL, Fields: r.Fields}, gemini.Draft{TextRU: d.TextRU, Evidence: evidence})
}
func convertDraft(d gemini.Draft) facts.Draft {
	evidence := make([]facts.Evidence, 0, len(d.Evidence))
	for _, e := range d.Evidence {
		evidence = append(evidence, facts.Evidence{Field: e.Field, Quote: e.Quote})
	}
	return facts.Draft{TextRU: d.TextRU, Evidence: evidence}
}

// EnrichedFacts refreshes public metadata daily; publication scheduling remains hourly.
func EnrichedFacts(ctx context.Context, publisher FactPublisher, enricher *facts.Enricher, log *slog.Logger, now func() time.Time) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var nextCollect time.Time
	for ctx.Err() == nil {
		if enricher != nil && !now().Before(nextCollect) {
			runCtx, cancel := context.WithTimeout(ctx, 40*time.Minute)
			accepted, rejected, err := enricher.Run(runCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Warn("fact enrichment failed", "operation", "enrich_facts", "accepted", accepted, "rejected", rejected, "error", err)
				nextCollect = now().Add(factRetryDelay(err))
			} else {
				log.Info("fact enrichment finished", "accepted", accepted, "rejected", rejected)
				nextCollect = now().Add(24 * time.Hour)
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

func factRetryDelay(err error) time.Duration {
	if errors.Is(err, gemini.ErrUnavailable) || errors.Is(err, gemini.ErrRateLimited) {
		return 5 * time.Minute
	}
	return time.Hour
}

func NewFactEnricher(collector *source.Collector, writer *gemini.Client, store facts.EnrichmentStore, now func() time.Time) *facts.Enricher {
	return facts.NewEnricher(factSourceAdapter{collector}, factWriterAdapter{writer}, store, now)
}
