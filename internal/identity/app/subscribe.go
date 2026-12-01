package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var categoryLabels = []struct{ Key, Label string }{
	{"all", "Все"}, {"shu", "Шу"}, {"sheng", "Шэн"}, {"gaba", "Габа"},
	{"oolong", "Улуны"}, {"heicha", "Хэйча"}, {"white", "Белый"},
	{"red", "Красный"}, {"green", "Зелёный"}, {"yellow", "Жёлтый"}, {"other", "Прочие"},
}

func subscriptionWorkspace(data string) (string, bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 && len(parts) != 4 {
		return "", false
	}
	id := parts[len(parts)-1]
	_, err := uuid.Parse(id)
	return id, parts[0] == "sub" && err == nil
}

func (s *Service) subscriptionMenu(ctx context.Context, tx Tx, userID string, chatID int64) (SendMessageRequest, error) {
	settings, err := tx.Settings(ctx, userID)
	if err != nil {
		return SendMessageRequest{}, err
	}
	if len(settings) == 0 {
		return SendMessageRequest{ChatID: chatID, Text: "Сначала напишите /help в разрешённой группе."}, nil
	}
	if len(settings) == 1 {
		return subscriptionRequest(ctx, tx, userID, chatID, settings[0].WorkspaceID)
	}
	menu := &Markup{}
	for _, setting := range settings {
		name := setting.Title
		if name == "" {
			name = fmt.Sprintf("Группа %d", setting.ChatID)
		}
		menu.InlineKeyboard = append(menu.InlineKeyboard, []Button{{Text: name, Data: "sub:open:" + setting.WorkspaceID}})
	}
	return SendMessageRequest{ChatID: chatID, Text: "Выберите группу для подписки.", ReplyMarkup: menu}, nil
}

func subscriptionRequest(ctx context.Context, tx Tx, userID string, chatID int64, workspaceID string) (SendMessageRequest, error) {
	sub, err := tx.Subscription(ctx, userID, workspaceID)
	if err != nil {
		return SendMessageRequest{}, err
	}
	name := sub.Title
	if name == "" {
		name = fmt.Sprintf("Группа %d", sub.ChatID)
	}
	state := "DM выключены"
	if sub.DMOptIn {
		state = "DM включены"
	}
	if sub.Paused {
		state += ", подписка на паузе"
	}
	text := fmt.Sprintf("🍵 Подписка · %s\n%s. Для доставки включите DM в /settings и выберите событие.\nТихие часы: %02d:%02d–%02d:%02d", name, state,
		sub.QuietStart/60, sub.QuietStart%60, sub.QuietEnd/60, sub.QuietEnd%60)
	if !sub.QuietEnabled {
		text += " (выключены)"
	}
	text += "\nИзменить: /subscribe quiet 23:00-07:00 или /subscribe quiet off."
	markup := &Markup{}
	for _, event := range []struct{ Key, Label string }{{"announced", "Объявление"}, {"ready", "Готово"}} {
		label := event.Label
		if slices.Contains(sub.Events, event.Key) {
			label = "✓ " + label
		}
		markup.InlineKeyboard = append(markup.InlineKeyboard, []Button{{Text: label, Data: "sub:event:" + event.Key + ":" + workspaceID}})
	}
	for _, category := range categoryLabels {
		label := category.Label
		if slices.Contains(sub.Categories, category.Key) {
			label = "✓ " + label
		}
		markup.InlineKeyboard = append(markup.InlineKeyboard, []Button{{Text: label, Data: "sub:category:" + category.Key + ":" + workspaceID}})
	}
	pauseLabel := "Пауза"
	if sub.Paused {
		pauseLabel = "Возобновить"
	}
	quietLabel := "Выключить тихие часы"
	if !sub.QuietEnabled {
		quietLabel = "Включить тихие часы"
	}
	markup.InlineKeyboard = append(markup.InlineKeyboard,
		[]Button{{Text: pauseLabel, Data: "sub:pause:" + workspaceID}},
		[]Button{{Text: quietLabel, Data: "sub:quiet:" + workspaceID}})
	return SendMessageRequest{ChatID: chatID, Text: text, ReplyMarkup: markup}, nil
}

func (s *Service) subscriptionCallback(ctx context.Context, tx Tx, updateID int64, cb CallbackQuery, memberLeft bool) (string, error) {
	workspaceID, valid := subscriptionWorkspace(cb.Data)
	if !valid {
		return staleSettingButton, nil
	}
	allowed, err := tx.CallbackMember(ctx, cb.From.ID, cb.Message.Chat.ID, workspaceID)
	if err != nil {
		return "", err
	}
	if !allowed || memberLeft {
		if memberLeft {
			return noGroupAccess, tx.DeactivateMember(ctx, workspaceID, cb.From.ID)
		}
		return noGroupAccess, nil
	}
	parts := strings.Split(cb.Data, ":")
	userID, err := tx.UserID(ctx, cb.From.ID)
	if err != nil {
		return "", err
	}
	switch parts[1] {
	case "open":
	case "pause":
		err = tx.ToggleSubscription(ctx, userID, workspaceID, "pause", "")
	case "event":
		if len(parts) != 4 || (parts[2] != "announced" && parts[2] != "ready") {
			return staleSettingButton, nil
		}
		err = tx.ToggleSubscription(ctx, userID, workspaceID, "event", parts[2])
	case "category":
		if len(parts) != 4 || !validCategory(parts[2]) {
			return staleSettingButton, nil
		}
		err = tx.ToggleSubscription(ctx, userID, workspaceID, "category", parts[2])
	case "quiet":
		sub, loadErr := tx.Subscription(ctx, userID, workspaceID)
		if loadErr != nil {
			return "", loadErr
		}
		err = tx.SetSubscriptionQuiet(ctx, userID, workspaceID, !sub.QuietEnabled, sub.QuietStart, sub.QuietEnd)
	default:
		return staleSettingButton, nil
	}
	if err != nil {
		return "", err
	}
	req, err := subscriptionRequest(ctx, tx, userID, cb.Message.Chat.ID, workspaceID)
	if err != nil {
		return "", err
	}
	if cb.Message.MessageID > 0 {
		edit := EditMessageRequest{ChatID: req.ChatID, MessageID: cb.Message.MessageID, Text: req.Text, ReplyMarkup: req.ReplyMarkup}
		if err := s.enqueueEdit(ctx, tx, updateID, edit); err != nil {
			return "", err
		}
	}
	return "Настройки сохранены", nil
}

func validCategory(value string) bool {
	for _, category := range categoryLabels {
		if value == category.Key {
			return true
		}
	}
	return false
}

func (s *Service) subscriptionQuietCommand(ctx context.Context, tx Tx, updateID int64, userID string, chatID int64, args []string) error {
	usage := func() error {
		return s.enqueue(ctx, tx, updateID, "subscribe_usage", SendMessageRequest{ChatID: chatID,
			Text: "Формат: /subscribe quiet HH:MM-HH:MM или /subscribe quiet off. Для нескольких групп добавьте chat_id перед quiet."})
	}
	settings, err := tx.Settings(ctx, userID)
	if err != nil {
		return err
	}
	var workspaceID string
	if len(settings) == 1 {
		workspaceID = settings[0].WorkspaceID
	} else if len(args) == 3 {
		selected, parseErr := strconv.ParseInt(args[0], 10, 64)
		if parseErr == nil {
			for _, setting := range settings {
				if setting.ChatID == selected {
					workspaceID = setting.WorkspaceID
				}
			}
		}
		args = args[1:]
	}
	if workspaceID == "" || len(args) != 2 || args[0] != "quiet" {
		return usage()
	}
	sub, err := tx.Subscription(ctx, userID, workspaceID)
	if err != nil {
		return err
	}
	enabled, start, end := true, sub.QuietStart, sub.QuietEnd
	if args[1] == "off" {
		enabled = false
	} else {
		first, second, found := strings.Cut(args[1], "-")
		if !found {
			return usage()
		}
		startTime, err1 := time.Parse("15:04", first)
		endTime, err2 := time.Parse("15:04", second)
		if err1 != nil || err2 != nil || first == second {
			return usage()
		}
		start = startTime.Hour()*60 + startTime.Minute()
		end = endTime.Hour()*60 + endTime.Minute()
	}
	if err := tx.SetSubscriptionQuiet(ctx, userID, workspaceID, enabled, start, end); err != nil {
		return err
	}
	return s.enqueue(ctx, tx, updateID, "subscribe_quiet", SendMessageRequest{ChatID: chatID, Text: "Тихие часы подписки обновлены."})
}
