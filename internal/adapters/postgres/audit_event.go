package postgres

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

const markAuditOnlyEventsQuery = `WITH due AS (
	SELECT id FROM outbox_event WHERE status='PENDING' AND type IN
		('TeaItemCreated','TeaItemUpdated','TeaAvailabilityChanged',
		 'ScheduleRuleCreated','ScheduleOccurrenceMaterialized',
		 'ScheduleRuleDisabled','ScheduleOccurrenceCanceled','TeaRecipeCreated',
		 'TeaProposalCreated','TeaProposalVoteChanged')
	ORDER BY occurred_at,id FOR UPDATE SKIP LOCKED LIMIT 100
) UPDATE outbox_event e SET status='SENT' FROM due WHERE e.id=due.id`

// AuditOnlyEventStore acknowledges persisted facts that currently have no delivery projection.
type AuditOnlyEventStore struct{ pool *pgxpool.Pool }

func NewAuditOnlyEventStore(pool *pgxpool.Pool) *AuditOnlyEventStore {
	return &AuditOnlyEventStore{pool: pool}
}

func (s *AuditOnlyEventStore) Acknowledge(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, markAuditOnlyEventsQuery)
	return tag.RowsAffected(), err
}
