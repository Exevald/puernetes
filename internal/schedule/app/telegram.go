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
)

const scheduleUsage = "Формат: /scheduleadd HH:MM daily|weekdays|mon,wed,fri [название]. По умолчанию длительность 20 минут."

func Handles(update identity.Update) bool {
	if update.Message == nil || update.Message.Chat.Type == "private" {
		return false
	}
	switch scheduleCommand(update.Message.Text) {
	case "/scheduleadd", "/schedulerules":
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
	if !Handles(update) || update.Message.From == nil || update.Message.From.IsBot {
		return identity.Result{}, nil
	}
	msg := *update.Message
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return identity.Result{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted, err := tx.RecordUpdate(ctx, s.botID, update.UpdateID)
	if err != nil || !inserted {
		return identity.Result{}, err
	}
	switch scheduleCommand(msg.Text) {
	case "/scheduleadd":
		err = s.handleScheduleAdd(ctx, tx, update.UpdateID, msg)
	case "/schedulerules":
		var actor Actor
		actor, err = tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
		if err == nil {
			var rules []domain.Rule
			rules, err = tx.Rules(ctx, actor.WorkspaceID)
			if err == nil {
				err = s.scheduleReply(ctx, tx, update.UpdateID, msg, renderScheduleRules(rules))
			}
		}
	}
	if errors.Is(err, ErrNotFound) {
		return identity.Result{}, nil
	}
	if err != nil {
		return identity.Result{}, err
	}
	return identity.Result{}, tx.Commit(ctx)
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
	return s.scheduleReply(ctx, tx, updateID, msg, "Регулярное чаепитие сохранено: #"+rule.ID[:8])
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
		lines = append(lines, fmt.Sprintf("%s · %02d:%02d · дни %s · #%s",
			title, rule.LocalTimeMinutes/60, rule.LocalTimeMinutes%60,
			weekdaysLabel(rule.WeekdaysMask), rule.ID[:8]))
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
	payload, err := json.Marshal(identity.SendMessageRequest{
		ChatID: msg.Chat.ID, MessageThreadID: msg.MessageThreadID, Text: text})
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, "schedule_reply", msg.Chat.ID, msg.MessageThreadID, payload)
}
