package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
)

func statsWindow(now time.Time, zone *time.Location, period string) (from, to time.Time, ok bool) {
	local := now.In(zone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	switch period {
	case "today", "":
		return start.UTC(), start.AddDate(0, 0, 1).UTC(), true
	case "week":
		start = start.AddDate(0, 0, -(int(start.Weekday())+6)%7)
		return start.UTC(), start.AddDate(0, 0, 7).UTC(), true
	case "month":
		start = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, zone)
		return start.UTC(), start.AddDate(0, 1, 0).UTC(), true
	default:
		return time.Time{}, time.Time{}, false
	}
}

func (s *Service) stats(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message) error {
	period := strings.TrimSpace(arguments(msg.Text))
	zone, err := time.LoadLocation(actor.Timezone)
	if err != nil {
		return err
	}
	from, to, ok := statsWindow(s.now(), zone, period)
	if !ok {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /stats today|week|month")
	}
	stats, err := tx.Stats(ctx, actor.WorkspaceID, from, to, s.now().UTC().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	if stats.Announced == 0 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "За выбранный период нет данных.")
	}
	text := fmt.Sprintf("🍵 Статистика · %s\nОбъявлено: %d · завершено: %d · отменено: %d · без подтверждения: %d\nШу: %d · шэн: %d · улуны: %d · хэйча: %d\nБелый: %d · красный: %d · зелёный: %d · жёлтый: %d · прочие: %d · неизвестно: %d · габа (тег): %d\nПодтверждённых посещений: %d · RSVP «иду»: %d", periodOrToday(period), stats.Announced, stats.Completed, stats.Canceled, stats.Unconfirmed, stats.Shu, stats.Sheng, stats.Oolong, stats.Heicha, stats.White, stats.Red, stats.Green, stats.Yellow, stats.Other, stats.Unknown, stats.Gaba, stats.Attended, stats.Going)
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, text)
}

func periodOrToday(period string) string {
	if period == "" {
		return "today"
	}
	return period
}

func (s *Service) status(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message) error {
	current, err := tx.CurrentSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	planned, err := tx.PlannedSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
		fmt.Sprintf("🍵 Сейчас в чайной\nАктивные чаепития: %d\nЗапланировано: %d\n\n/now — карточки · /schedule — расписание", len(current), len(planned)))
}
