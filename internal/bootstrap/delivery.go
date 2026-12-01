package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/jackc/pgx/v5"
)

func Deliver(ctx context.Context, store *postgres.OutboundStore, client *telegram.Client, log *slog.Logger) {
	for ctx.Err() == nil {
		item, err := store.Claim(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			pause(ctx, time.Second)
			continue
		}
		if err != nil {
			log.Error("outbound claim failed", "operation", "telegram_delivery", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		deliverOne(ctx, store, client, log, item)
	}
}

func deliverOne(ctx context.Context, store *postgres.OutboundStore, client *telegram.Client, log *slog.Logger, item postgres.OutboundItem) {
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := sendOutbound(sendCtx, client, item)
	cancel()
	if err == nil {
		if err := store.Finish(ctx, item, "SENT", 0, ""); err != nil {
			log.Error("outbound completion failed", "operation", "telegram_delivery", "outbound_id", item.ID, "error", err)
		}
		return
	}
	var apiErr *telegram.APIError
	if errors.As(err, &apiErr) && apiErr.MigrateChatID != 0 {
		if migrationErr := store.MigrateChat(ctx, item, apiErr.MigrateChatID); migrationErr != nil {
			log.Error("chat migration failed", "operation", "telegram_delivery", "outbound_id", item.ID, "error", migrationErr)
		}
		return
	}
	if errors.As(err, &apiErr) && apiErr.Code == 403 {
		if markErr := store.MarkUnreachable(ctx, item.ChatID); markErr != nil {
			log.Error("DM suppression failed", "operation", "telegram_delivery", "outbound_id", item.ID, "error", markErr)
		}
		_ = store.Finish(ctx, item, "FAILED", 0, "recipient unavailable")
		return
	}
	if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != 429 {
		_ = store.Finish(ctx, item, "FAILED", 0, "Telegram rejected message")
		return
	}
	if item.Attempts >= 6 {
		_ = store.Finish(ctx, item, "FAILED", 0, "retry limit reached")
		return
	}
	delay := time.Duration(1<<min(item.Attempts, 6)) * time.Second
	if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
		delay = time.Duration(apiErr.RetryAfter) * time.Second
	}
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	if err := store.Finish(ctx, item, "PENDING", delay, "temporary delivery failure"); err != nil {
		log.Error("outbound retry update failed", "operation", "telegram_delivery", "outbound_id", item.ID, "error", err)
	}
}

func sendOutbound(ctx context.Context, client *telegram.Client, item postgres.OutboundItem) error {
	switch item.Method {
	case "send":
		var request telegram.SendMessageRequest
		if err := json.Unmarshal(item.Payload, &request); err != nil {
			return err
		}
		return client.SendMessage(ctx, request)
	case "edit":
		var request telegram.EditMessageRequest
		if err := json.Unmarshal(item.Payload, &request); err != nil {
			return err
		}
		return client.EditMessage(ctx, request)
	default:
		return errors.New("unknown outbound method")
	}
}
