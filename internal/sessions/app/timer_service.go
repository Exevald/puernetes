package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/sessions/domain"
)

func (s *Service) timerCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, arg string, chatID, threadID int64, now time.Time) error {
	if session.Status == domain.Completed || session.Status == domain.Canceled || session.Status == domain.Planned {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Таймер доступен после начала чаепития.")
	}
	action, err := ParseTimer(arg)
	if err != nil {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Формат: /timer 5m, /timer brew 2m, /timer pour 30s или /timer cancel water.")
	}
	if action.Cancel {
		changed, err := tx.CancelTimer(ctx, *session, action.Kind)
		if err != nil {
			return err
		}
		if !changed {
			return s.reply(ctx, tx, updateID, chatID, threadID, "Активного таймера нет.")
		}
		session.Version++
		if err := tx.SaveSession(ctx, session); err != nil {
			return err
		}
		if err := tx.Event(ctx, "TeaTimerCanceled", session.Workspace, session.ID, session.Version, strconv.FormatInt(updateID, 10), now); err != nil {
			return err
		}
		return s.reply(ctx, tx, updateID, chatID, threadID, "Таймер отменён.")
	}
	if err := s.startTimer(ctx, tx, updateID, actor, session, action.Kind, action.Duration, now); err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, chatID, threadID, "Таймер запущен: "+action.Kind+" · "+action.Duration.String())
}

func (s *Service) startTimer(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, kind string, duration time.Duration, now time.Time) error {
	if session.Status == domain.Completed || session.Status == domain.Canceled || session.Status == domain.Planned {
		return domain.ErrTransition
	}
	session.Version++
	if err := tx.SaveSession(ctx, session); err != nil {
		return err
	}
	if err := tx.ScheduleTimer(ctx, *session, actor.UserID, kind, duration, now); err != nil {
		return err
	}
	return tx.Event(ctx, "TeaTimerScheduled", session.Workspace, session.ID, session.Version, strconv.FormatInt(updateID, 10), now)
}

func (s *Service) waterCallback(ctx context.Context, tx Tx, updateID int64, actor Actor, session *domain.Session, version int64, now time.Time) (string, error) {
	if session.Master != actor.UserID && actor.Role != adminRole {
		return "Только мастер или администратор", nil
	}
	if session.Version != version {
		return staleCard, nil
	}
	if session.Status == domain.Completed || session.Status == domain.Canceled || session.Status == domain.Planned {
		return "Таймер недоступен", nil
	}
	settings, err := tx.GroupSettings(ctx, session.Workspace)
	if err != nil {
		return "", err
	}
	if err := s.startTimer(ctx, tx, updateID, actor, session, timerWater, time.Duration(settings.WaterPresetSeconds)*time.Second, now); err != nil {
		return "", err
	}
	return "Таймер воды запущен", nil
}

func (s *Service) adminSettingsCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message) error {
	if actor.Role != adminRole {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройки группы меняет администратор.")
	}
	settings, err := tx.GroupSettings(ctx, actor.WorkspaceID)
	if err != nil {
		return err
	}
	cmd, arg := Command(msg.Text), arguments(msg.Text)
	var version int64
	var result string
	var oldValue, newValue string
	switch cmd {
	case commandNotify:
		if arg != "ready on" && arg != "ready off" {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /notify ready on|off")
		}
		enabled := arg == "ready on"
		if settings.ReadyGroup == enabled {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройка уже действует.")
		}
		version, err = tx.SetReadyGroup(ctx, actor.WorkspaceID, enabled)
		result = "Групповое READY: " + strings.TrimPrefix(arg, "ready ")
		oldValue, newValue = fmt.Sprint(settings.ReadyGroup), fmt.Sprint(enabled)
	case commandQuiet:
		enabled, start, end, parseErr := ParseQuiet(arg)
		if parseErr != nil {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /quiet 22:00-08:00 или /quiet off")
		}
		if settings.QuietEnabled == enabled && (!enabled || (settings.QuietStartMinute == start && settings.QuietEndMinute == end)) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройка уже действует.")
		}
		version, err = tx.SetQuietHours(ctx, actor.WorkspaceID, enabled, start, end)
		result = "Тихие часы: " + arg
		oldValue = fmt.Sprintf("%t:%d:%d", settings.QuietEnabled, settings.QuietStartMinute, settings.QuietEndMinute)
		newValue = fmt.Sprintf("%t:%d:%d", enabled, start, end)
	case commandTimerPreset:
		parts := strings.Fields(arg)
		if len(parts) != 2 || parts[0] != timerWater {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /timerpreset water 5m")
		}
		d, parseErr := ParseDuration(parts[1])
		if parseErr != nil {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Длительность: от 1s до 24h.")
		}
		if settings.WaterPresetSeconds == int(d.Seconds()) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройка уже действует.")
		}
		version, err = tx.SetWaterPreset(ctx, actor.WorkspaceID, int(d.Seconds()))
		result = fmt.Sprintf("Таймер воды: %s", d)
		oldValue, newValue = fmt.Sprint(settings.WaterPresetSeconds), fmt.Sprint(int(d.Seconds()))
	default:
		return ErrSyntax
	}
	if err != nil {
		return err
	}
	if err := tx.AuditSetting(ctx, actor.WorkspaceID, actor.UserID, "", cmd, oldValue, newValue); err != nil {
		return err
	}
	if err := tx.Event(ctx, "WorkspaceNotificationChanged", actor.WorkspaceID, actor.WorkspaceID, version, strconv.FormatInt(updateID, 10), s.now().UTC()); err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, result)
}
