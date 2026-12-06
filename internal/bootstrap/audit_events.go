package bootstrap

import (
	"context"
	"log/slog"
	"time"
)

type AuditEventAcknowledger interface {
	Acknowledge(context.Context) (int64, error)
}

func AcknowledgeAuditEvents(ctx context.Context, store AuditEventAcknowledger, log *slog.Logger) {
	for ctx.Err() == nil {
		count, err := store.Acknowledge(ctx)
		if err != nil {
			log.Error("audit event acknowledgement failed", "operation", "ack_audit_events", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		if count == 0 {
			pause(ctx, time.Second)
		}
	}
}
