package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/schedule/domain"
	"github.com/google/uuid"
)

const scheduleUsage = "Формат: /scheduleadd HH:MM daily|weekdays|mon,wed,fri [название]. По умолчанию длительность 20 минут."
const staleScheduleButton = "Кнопка устарела"

func Handles(update identity.Update) bool {
	if update.Callback != nil {
		return strings.HasPrefix(update.Callback.Data, "sc:off:")
	}
	if update.Message == nil || update.Message.Chat.Type == "private" {
		return false
	}
	switch scheduleCommand(update.Message.Text) {
	case "/scheduleadd", "/schedulerules", "/scheduleoff":
		return true
	default:
		return false
	}
}

func scheduleCommand(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return strings.SplitN(fields[0], "@", 2)[0]
}

func (s *Service) Process(ctx context.Context, update identity.Update) (identity.Result, error) {
	result := identity.Result{}
	if update.Callback != nil {
		result.CallbackID = update.Callback.ID
	}
	if !Handles(update) || (update.Message != nil && (update.Message.From == nil || update.Message.From.IsBot)) {
		return result, nil
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted, err := tx.RecordUpdate(ctx, s.botID, update.UpdateID)
	if err != nil {
		return result, err
	}
	if !inserted {
		result.CallbackText = "Уже обработано"
		return result, nil
	}
	if update.Callback != nil {
		result.CallbackText, err = s.handleScheduleOffCallback(ctx, tx, *update.Callback)
	} else {
		err = s.processScheduleMessage(ctx, tx, update.UpdateID, *update.Message)
	}
	if errors.Is(err, ErrNotFound) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (s *Service) processScheduleMessage(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	switch scheduleCommand(msg.Text) {
	case "/scheduleadd":
		return s.handleScheduleAdd(ctx, tx, updateID, msg)
	case "/schedulerules":
		actor, err := tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
		if err != nil {
			return err
		}
		rules, err := tx.Rules(ctx, actor.WorkspaceID)
		if err != nil {
			return err
		}
		return s.scheduleReply(ctx, tx, updateID, msg, renderScheduleRules(rules))
	case "/scheduleoff":
		return s.handleScheduleOffPreview(ctx, tx, updateID, msg)
	default:
		return nil
	}
}

func (s *Service) handleScheduleAdd(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	input, err := parseScheduleAdd(msg)
	if err != nil {
		return s.scheduleReply(ctx, tx, updateID, msg, scheduleUsage)
	}
	rule, err := s.createInTx(ctx, tx, input, true)
	if errors.Is(err, domain.ErrInvalidRule) {
		return s.scheduleReply(ctx, tx, updateID, msg, scheduleUsage)
	}
	if err != nil {
		return err
	}
	return s.scheduleReply(ctx, tx, updateID, msg, "Регулярное чаепитие сохранено: "+rule.ID)
}

func (s *Service) handleScheduleOffPreview(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	fields := strings.Fields(msg.Text)
	if len(fields) != 2 {
		return s.scheduleReply(ctx, tx, updateID, msg, "Формат: /scheduleoff <UUID правила>.")
	}
	if _, err := uuid.Parse(fields[1]); err != nil {
		return s.scheduleReply(ctx, tx, updateID, msg, "Укажите полный UUID правила из /schedulerules.")
	}
	preview, err := s.previewOffInTx(ctx, tx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true, fields[1])
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
		return s.scheduleReply(ctx, tx, updateID, msg, "Правило не найдено или нет доступа.")
	}
	if errors.Is(err, domain.ErrRuleConflict) {
		return s.scheduleReply(ctx, tx, updateID, msg, "Правило уже отключено.")
	}
	if err != nil {
		return err
	}
	if preview.HasBooking {
		return s.scheduleReply(ctx, tx, updateID, msg, "У будущих встреч этой серии есть брони. Сначала отмените их вручную; правило пока действует.")
	}
	text := fmt.Sprintf("Отключить правило «%s»? Будущих свободных встреч будет отменено: %d. Прошедшие и начатые встречи сохранятся.",
		preview.Rule.Title, preview.Future)
	button := identity.Button{Text: "Отключить правило", Data: fmt.Sprintf("sc:off:%s:%d", preview.Rule.ID, preview.Rule.Version)}
	return s.scheduleReplyMarkup(ctx, tx, updateID, msg, text, [][]identity.Button{{button}})
}

func (s *Service) handleScheduleOffCallback(ctx context.Context, tx Tx, cb identity.CallbackQuery) (string, error) {
	if cb.From.IsBot || cb.Message == nil || cb.Message.Chat.Type == "private" || len(cb.Data) > 64 {
		return "Кнопка недоступна", nil
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 4 || parts[0] != "sc" || parts[1] != "off" {
		return staleScheduleButton, nil
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return staleScheduleButton, nil
	}
	version, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || version < 1 {
		return staleScheduleButton, nil
	}
	count, err := s.disableInTx(ctx, tx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, true, parts[2], version)
	switch {
	case errors.Is(err, ErrBooked):
		return "Появились брони. Правило не отключено", nil
	case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotFound):
		return "Нет доступа к правилу", nil
	case errors.Is(err, domain.ErrRuleConflict):
		return staleScheduleButton, nil
	case err != nil:
		return "", err
	default:
		return fmt.Sprintf("Правило отключено, встреч отменено: %d", count), nil
	}
}

func parseScheduleAdd(msg identity.Message) (CreateInput, error) {
	parts := strings.Fields(msg.Text)
	if len(parts) < 3 || len(parts[1]) != 5 || parts[1][2] != ':' {
		return CreateInput{}, domain.ErrInvalidRule
	}
	hour, err := strconv.Atoi(parts[1][:2])
	if err != nil || hour < 0 || hour > 23 {
		return CreateInput{}, domain.ErrInvalidRule
	}
	minute, err := strconv.Atoi(parts[1][3:])
	if err != nil || minute < 0 || minute > 59 {
		return CreateInput{}, domain.ErrInvalidRule
	}
	mask, err := parseWeekdays(parts[2])
	if err != nil {
		return CreateInput{}, err
	}
	return CreateInput{ChatID: msg.Chat.ID, ThreadID: msg.MessageThreadID,
		TelegramUserID: msg.From.ID, ActorName: msg.From.FirstName, Title: strings.Join(parts[3:], " "),
		LocalTimeMinutes: hour*60 + minute, WeekdaysMask: mask}, nil
}

func parseWeekdays(value string) (int, error) {
	switch value {
	case "daily":
		return 127, nil
	case "weekdays":
		return 62, nil
	}
	days := map[string]time.Weekday{"sun": time.Sunday, "mon": time.Monday,
		"tue": time.Tuesday, "wed": time.Wednesday, "thu": time.Thursday,
		"fri": time.Friday, "sat": time.Saturday}
	mask := 0
	for _, value := range strings.Split(value, ",") {
		day, ok := days[value]
		if !ok || mask&(1<<day) != 0 {
			return 0, domain.ErrInvalidRule
		}
		mask |= 1 << day
	}
	return mask, nil
}

func renderScheduleRules(rules []domain.Rule) string {
	if len(rules) == 0 {
		return "Регулярных чаепитий пока нет."
	}
	lines := []string{"🍵 Регулярные чаепития:"}
	for i, rule := range rules {
		if i == 20 {
			lines = append(lines, "Показаны первые 20 правил.")
			break
		}
		title := rule.Title
		if title == "" {
			title = "Чай пока не выбран"
		}
		lines = append(lines, fmt.Sprintf("%s · %02d:%02d · дни %s · %s",
			title, rule.LocalTimeMinutes/60, rule.LocalTimeMinutes%60,
			weekdaysLabel(rule.WeekdaysMask), rule.ID))
	}
	return strings.Join(lines, "\n")
}

func weekdaysLabel(mask int) string {
	if mask == 127 {
		return "ежедневно"
	}
	if mask == 62 {
		return "будни"
	}
	labels := []string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"}
	var result []string
	for day, label := range labels {
		if mask&(1<<day) != 0 {
			result = append(result, label)
		}
	}
	return strings.Join(result, ",")
}

func (s *Service) scheduleReply(ctx context.Context, tx Tx, updateID int64, msg identity.Message, text string) error {
	return s.scheduleReplyMarkup(ctx, tx, updateID, msg, text, nil)
}

func (s *Service) scheduleReplyMarkup(ctx context.Context, tx Tx, updateID int64,
	msg identity.Message, text string, rows [][]identity.Button) error {
	request := identity.SendMessageRequest{ChatID: msg.Chat.ID, MessageThreadID: msg.MessageThreadID, Text: text}
	if len(rows) > 0 {
		request.ReplyMarkup = &identity.Markup{InlineKeyboard: rows}
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, "schedule_reply", msg.Chat.ID, msg.MessageThreadID, payload)
}
