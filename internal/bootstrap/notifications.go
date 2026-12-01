package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/jackc/pgx/v5"
)

func Notifications(ctx context.Context, store *postgres.NotificationStore, client *telegram.Client, log *slog.Logger) {
	for ctx.Err() == nil {
		n, err := store.Claim(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			pause(ctx, time.Second)
			continue
		}
		if err != nil {
			log.Error("notification claim failed", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		if err2 := deliverNotification(ctx, store, client, n); err2 != nil {
			log.Warn("notification delivery failed", "notification_id", n.ID, "error", err2)
		}
	}
}

type notificationDeliveryStore interface {
	Context(context.Context, postgres.Notification) (postgres.NotificationContext, error)
	Finish(context.Context, postgres.Notification, string, time.Duration) error
	MarkUnreachable(context.Context, int64) error
}

func deliverNotification(ctx context.Context, store notificationDeliveryStore, client *telegram.Client, n postgres.Notification) error {
	current, err := store.Context(ctx, n)
	if err != nil {
		return finishNotification(ctx, store, n, err)
	}
	if !notificationAllowed(n, current) {
		return store.Finish(ctx, n, "SKIPPED", 0)
	}
	zone, err := time.LoadLocation(current.Timezone)
	if err != nil {
		return finishNotification(ctx, store, n, err)
	}
	if current.QuietEnabled {
		if delay := quietDelay(time.Now(), zone, current.QuietStart, current.QuietEnd); delay > 0 {
			return store.Finish(ctx, n, "PENDING", delay)
		}
	}
	title := current.Title
	if title == "" {
		title = "Чай пока не выбран"
	}
	message := "🍵 Объявлено чаепитие: " + title
	if n.Kind == "ready" {
		message = "🍵 Чай готов: " + title
	}
	if len([]byte(message)) > 4096 {
		message = "🍵 Обновление чаепития"
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = client.SendMessage(sendCtx, telegram.SendMessageRequest{ChatID: *current.ChatID, Text: message})
	cancel()
	if err == nil {
		return store.Finish(ctx, n, "SENT", 0)
	}
	var apiErr *telegram.APIError
	if errors.As(err, &apiErr) && apiErr.Code == 403 {
		if markErr := store.MarkUnreachable(ctx, *current.ChatID); markErr != nil {
			return markErr
		}
		return store.Finish(ctx, n, "FAILED", 0)
	}
	if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != 429 {
		return store.Finish(ctx, n, "FAILED", 0)
	}
	if n.Attempts >= 6 || time.Since(n.CreatedAt) > 24*time.Hour {
		return store.Finish(ctx, n, "FAILED", 0)
	}
	delay := retryDelay(n.Attempts, apiErr)
	if finishErr := store.Finish(ctx, n, "PENDING", delay); finishErr != nil {
		return finishErr
	}
	return err
}

func finishNotification(ctx context.Context, store notificationDeliveryStore, n postgres.Notification, cause error) error {
	if err := store.Finish(ctx, n, "FAILED", 0); err != nil {
		return err
	}
	return cause
}

func notificationAllowed(n postgres.Notification, c postgres.NotificationContext) bool {
	if !c.WorkspaceEnabled || !c.DMEnabled || c.MemberStatus != "ACTIVE" || !c.DMOptIn || c.Paused || c.Unreachable || c.ChatID == nil {
		return false
	}
	if !slices.Contains(c.Events, n.Kind) || len(c.Categories) == 0 {
		return false
	}
	if !slices.Contains(c.Categories, "all") {
		category := postgres.TeaCategory(c.TeaType, c.Title)
		categoryMatch := category != "" && slices.Contains(c.Categories, category)
		gabaMatch := postgres.TeaHasGaba(c.TeaType, c.Title) && slices.Contains(c.Categories, "gaba")
		if !categoryMatch && !gabaMatch {
			return false
		}
	}
	if n.Kind == "ready" {
		return c.SessionStatus == "READY"
	}
	return c.SessionStatus != "CANCELED" && c.SessionStatus != "COMPLETED"
}

func quietDelay(now time.Time, zone *time.Location, start, end int) time.Duration {
	if start == end {
		return 0
	}
	local := now.In(zone)
	minute := local.Hour()*60 + local.Minute()
	quiet := false
	if start < end {
		quiet = minute >= start && minute < end
	} else {
		quiet = minute >= start || minute < end
	}
	if !quiet {
		return 0
	}
	endDay := local
	if start > end && minute >= start {
		endDay = endDay.AddDate(0, 0, 1)
	}
	wake := time.Date(endDay.Year(), endDay.Month(), endDay.Day(), end/60, end%60, 0, 0, zone)
	return max(wake.Sub(now), time.Second)
}
