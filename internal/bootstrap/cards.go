package bootstrap

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	pollDomain "github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/jackc/pgx/v5"
)

func Cards(ctx context.Context, store *postgres.CardStore, client *telegram.Client, log *slog.Logger, botUsername ...string) {
	username := ""
	if len(botUsername) > 0 {
		username = botUsername[0]
	}
	for ctx.Err() == nil {
		release, acquired, err := store.Leadership(ctx)
		if err != nil {
			log.Error("card leadership failed", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		if !acquired {
			pause(ctx, time.Second)
			continue
		}
		runCards(ctx, store, client, log, username)
		release()
	}
}

func runCards(ctx context.Context, store *postgres.CardStore, client *telegram.Client, log *slog.Logger, botUsername string) {
	for ctx.Err() == nil {
		event, err := store.ClaimEvent(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			pause(ctx, time.Second)
			continue
		}
		if err != nil {
			log.Error("card event claim failed", "error", err)
			pause(ctx, 2*time.Second)
			continue
		}
		cardCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = deliverCard(cardCtx, store, client, event, botUsername)
		cancel()
		if err == nil {
			err = store.FinishEvent(ctx, event, "SENT", 0)
		} else {
			var apiErr *telegram.APIError
			terminal := event.Attempts >= 6 || (errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code < 500 && apiErr.Code != 429)
			status, delay := "PENDING", retryDelay(event.Attempts, apiErr)
			if terminal {
				status, delay = "FAILED", 0
			}
			if finishErr := store.FinishEvent(ctx, event, status, delay); finishErr != nil {
				log.Error("card event completion failed", "error", finishErr)
			}
			log.Warn("card delivery failed", "event_id", event.ID, "type", event.Type, "error", err)
		}
		if err != nil {
			log.Error("card event processing failed", "event_id", event.ID, "error", err)
		}
	}
}

func retryDelay(attempts int, apiErr *telegram.APIError) time.Duration {
	if apiErr != nil && apiErr.RetryAfter > 0 {
		return min(time.Duration(apiErr.RetryAfter)*time.Second, 5*time.Minute)
	}
	base := time.Duration(1<<min(attempts, 6)) * time.Second
	jitter, err := rand.Int(rand.Reader, big.NewInt(int64(base/4)+1))
	if err != nil {
		return base
	}
	return min(base+time.Duration(jitter.Int64()), 5*time.Minute)
}

func deliverCard(ctx context.Context, store *postgres.CardStore, client *telegram.Client, event postgres.CardEvent, botUsername string) error {
	if !strings.HasPrefix(event.Type, "Tea") && !strings.HasPrefix(event.Type, "Session") && event.Type != "ParticipationChanged" && event.Type != "AttendanceConfirmed" {
		return nil
	}
	if strings.HasPrefix(event.Type, "TeaPoll") {
		poll, err := store.PollCard(ctx, event)
		if err != nil {
			return err
		}
		if poll.AppliedVersion >= poll.Version && poll.MessageID != 0 {
			return nil
		}
		text, markup := renderPoll(poll)
		messageID, err := publishCard(ctx, client, poll.ChatID, poll.ThreadID, poll.MessageID, text, markup)
		if err != nil {
			return err
		}
		return store.SavePollRef(ctx, event, messageID, poll.Version)
	}
	if strings.HasPrefix(event.Type, "TeaRequest") {
		card, err := store.RequestCard(ctx, event)
		if err != nil {
			return err
		}
		if card.AppliedVersion >= card.Request.Version && card.Request.MessageID != 0 {
			return nil
		}
		text, markup := renderRequest(card)
		messageID, err := publishCard(ctx, client, card.Request.ChatID, card.Request.ThreadID, card.Request.MessageID, text, markup)
		if err != nil {
			return err
		}
		return store.SaveRequestRef(ctx, event, messageID, card.Request.Version)
	}
	card, err := store.SessionCard(ctx, event)
	if err != nil {
		return err
	}
	if card.AppliedVersion >= card.Session.Version && card.Session.CardMessageID != 0 {
		return store.QueueSubscribers(ctx, event, card.Session)
	}
	text, markup := renderSession(card, botUsername)
	messageID, err := publishCard(ctx, client, card.Session.ChatID, card.Session.ThreadID, card.Session.CardMessageID, text, markup)
	if err != nil {
		return err
	}
	if err := store.SaveSessionRef(ctx, event, messageID, card.Session.Version); err != nil {
		return err
	}
	return store.QueueSubscribers(ctx, event, card.Session)
}

func renderPoll(poll pollDomain.Poll) (text string, buttons *telegram.Markup) {
	lines := []string{"🍵 <b>Что заварим?</b>"}
	markup := &telegram.Markup{}
	for _, option := range poll.Options {
		lines = append(lines, fmt.Sprintf("%d. %s — %d", option.Position, html.EscapeString(option.Title), option.Votes))
		if poll.Status == pollDomain.OpenStatus {
			markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{
				Text: option.Title, Data: fmt.Sprintf("p:v:%s:%d", poll.ID, option.Position),
			}})
		}
	}
	if poll.Status == pollDomain.OpenStatus {
		lines = append(lines, "Голос можно изменить до закрытия.")
		return strings.Join(lines, "\n"), markup
	}
	if poll.Winner != 0 {
		lines = append(lines, fmt.Sprintf("Предложение: %s. Чаепитие не создано.", html.EscapeString(poll.Options[poll.Winner-1].Title)))
		return strings.Join(lines, "\n"), nil
	}
	ties := poll.Tied()
	if len(ties) == 0 {
		lines = append(lines, "Голосов не было. Победителя нет.")
		return strings.Join(lines, "\n"), nil
	}
	lines = append(lines, "Ничья. Создатель или администратор может выбрать вариант.")
	for _, position := range ties {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{
			Text: "Выбрать " + poll.Options[position-1].Title, Data: fmt.Sprintf("p:c:%s:%d", poll.ID, position),
		}})
	}
	markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{
		Text: "Рулетка между лидерами", Data: fmt.Sprintf("p:r:%s:0", poll.ID),
	}})
	return strings.Join(lines, "\n"), markup
}

func publishCard(ctx context.Context, client *telegram.Client, chatID, threadID, messageID int64, text string, markup *telegram.Markup) (int64, error) {
	if messageID != 0 {
		err := client.EditMessage(ctx, telegram.EditMessageRequest{ChatID: chatID, MessageID: messageID, Text: text, ParseMode: "HTML", ReplyMarkup: markup})
		if err == nil {
			return messageID, nil
		}
		var apiErr *telegram.APIError
		if errors.As(err, &apiErr) {
			switch {
			case strings.Contains(apiErr.Description, "message is not modified"):
				return messageID, nil
			case strings.Contains(apiErr.Description, "message to edit not found"), strings.Contains(apiErr.Description, "message can't be edited"):
				// The previous message cannot be reused. A replacement becomes the current card.
			default:
				return 0, err
			}
		} else {
			return 0, err
		}
	}
	return client.SendMessageRef(ctx, telegram.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID, Text: text, ParseMode: "HTML", ReplyMarkup: markup})
}

func renderSession(card postgres.SessionCard, botUsername string) (text string, markup *telegram.Markup) {
	s := card.Session
	title := s.Title
	if title == "" {
		title = "Чай пока не выбран"
	}
	name := card.MasterName
	if name == "" {
		name = "Участник"
	}
	status := map[domain.Status]string{domain.Planned: "Запланировано", domain.Preparing: "Готовим", domain.Brewing: "Завариваем", domain.Ready: "Чай готов", domain.Completed: "Завершено", domain.Canceled: "Отменено"}[s.Status]
	lines := []string{"🍵 <b>" + html.EscapeString(title) + "</b>", "<b>" + status + "</b> · Мастер: " + html.EscapeString(name)}
	if s.PlannedAt != nil {
		zone, err := time.LoadLocation(card.Timezone)
		if err == nil {
			lines = append(lines, "Время: "+s.PlannedAt.In(zone).Format("02.01 15:04"))
		}
	}
	if s.Place != "" {
		lines = append(lines, "Место: "+html.EscapeString(s.Place))
	}
	format := map[string]string{"gongfu": "Гунфу", "mugs": "Кружки", "unspecified": "Не указан"}[s.Format]
	lines = append(lines, "Формат: "+format)
	lines = append(lines, fmt.Sprintf("Идут: %d · позже: %d · оставьте кружку: %d", card.Counts.Going, card.Counts.Later, card.Counts.SaveCup))
	if s.Capacity != nil {
		lines = append(lines, fmt.Sprintf("Мест: %d/%d", card.Counts.Reserved, *s.Capacity))
	}
	if s.Status == domain.Canceled {
		return strings.Join(lines, "\n"), nil
	}
	markup = &telegram.Markup{}
	add := func(label, action string) {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{Text: label, Data: fmt.Sprintf("s:%s:%s:%d", action, s.ID, s.Version)}})
	}
	if s.Status == domain.Completed {
		add("Я пил чай", "checkin")
		if botUsername != "" {
			markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{Text: "⭐ Оценить в личном чате", URL: "https://t.me/" + botUsername + "?start=rate_" + s.ID}})
		}
		return strings.Join(lines, "\n"), markup
	}
	markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{
		{Text: "Иду · забронировать", Data: fmt.Sprintf("s:going:%s:%d", s.ID, s.Version)},
		{Text: "Позже · забронировать", Data: fmt.Sprintf("s:later:%s:%d", s.ID, s.Version)},
	})
	markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{
		{Text: "Оставьте кружку", Data: fmt.Sprintf("s:cup:%s:%d", s.ID, s.Version)},
		{Text: "Пропущу", Data: fmt.Sprintf("s:skip:%s:%d", s.ID, s.Version)},
		{Text: "Отменить ответ", Data: fmt.Sprintf("s:unreserve:%s:%d", s.ID, s.Version)},
	})
	if s.Status == domain.Planned {
		add("Начать", "begin")
	}
	if s.Status == domain.Preparing {
		add("Заливаю", "brew")
		add("Таймер воды", "water")
	}
	if s.Status == domain.Preparing || s.Status == domain.Brewing {
		add("Чай готов", "ready")
	}
	if s.Status == domain.Ready {
		add("Я пил чай", "checkin")
		if botUsername != "" {
			markup.InlineKeyboard = append(markup.InlineKeyboard, []telegram.Button{{Text: "⭐ Оценить в личном чате", URL: "https://t.me/" + botUsername + "?start=rate_" + s.ID}})
		}
		add("Завершить", "finish")
	}
	add("Выбрать чай", "settea")
	add("Изменить время", "time")
	add("Отменить чаепитие", "cancel")
	return strings.Join(lines, "\n"), markup
}

func renderRequest(card postgres.RequestCard) (text string, markup *telegram.Markup) {
	r := card.Request
	text = "🍵 <b>Кто готов заварить?</b>"
	if r.TeaType != "" {
		text += "\nЧай: " + html.EscapeString(r.TeaType)
	}
	if r.Status != "OPEN" {
		return text + "\n" + map[string]string{"ACCEPTED": "Мастер найден", "CANCELED": "Запрос отменён", "EXPIRED": "Время вышло"}[r.Status], nil
	}
	zone, err := time.LoadLocation(card.Timezone)
	if err == nil {
		text += "\nДо: " + r.ExpiresAt.In(zone).Format("15:04")
	}
	return text, &telegram.Markup{InlineKeyboard: [][]telegram.Button{{{Text: "Возьму на себя", Data: fmt.Sprintf("r:accept:%s:%d", r.ID, r.Version)}},
		{{Text: "Отменить запрос", Data: fmt.Sprintf("r:cancel:%s:%d", r.ID, r.Version)}}}}
}
