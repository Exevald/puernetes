package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
)

type workspaceChange struct{ key, value, result string }

const nlpAutoArg = "auto"

func parseWorkspaceChange(cmd, arg string) (workspaceChange, bool) {
	switch cmd {
	case commandTimezone:
		if arg == "" || (arg != "UTC" && !strings.Contains(arg, "/")) {
			return workspaceChange{}, false
		}
		if _, err := time.LoadLocation(arg); err != nil {
			return workspaceChange{}, false
		}
		return workspaceChange{"timezone", arg, "Часовой пояс: " + arg}, true
	case commandGroupPlace:
		if arg == "" || len([]rune(arg)) > 80 {
			return workspaceChange{}, false
		}
		value := arg
		if arg == offValue {
			value = ""
		}
		return workspaceChange{"default_place", value, "Место по умолчанию: " + arg}, true
	case commandDMFlag:
		if arg != "on" && arg != offValue {
			return workspaceChange{}, false
		}
		return workspaceChange{"dm_enabled", strconv.FormatBool(arg == "on"), "Личные уведомления группы: " + arg}, true
	case commandRetention:
		days, err := strconv.Atoi(arg)
		if err != nil || days < 30 || days > 365 {
			return workspaceChange{}, false
		}
		return workspaceChange{"retention_days", arg, fmt.Sprintf("Хранение подробной истории: %d дней", days)}, true
	case commandNLP:
		if arg != "off" && arg != "shadow" && arg != "ai-shadow" && arg != nlpAutoArg {
			return workspaceChange{}, false
		}
		mode := strings.ToUpper(strings.ReplaceAll(arg, "-", "_"))
		if arg == nlpAutoArg {
			mode = nlpAutoMode
		}
		result := "Режим анализа сообщений: " + arg
		if arg == "ai-shadow" {
			result = "Режим ai-shadow: бот только записывает оценки, не создаёт чаепития и не отвечает на обычные сообщения. Результаты доступны администратору через /shadow в личном чате. Сообщения анализирует внешний ИИ-провайдер; текст не хранится ботом."
		}
		if arg == nlpAutoArg {
			result = "Автоматический ИИ-анализ включён: однозначные приглашения создают чаепития. Сообщения анализирует внешний ИИ-провайдер; текст не хранится ботом."
		}
		return workspaceChange{nlpModeSetting, mode, result}, true
	default:
		return workspaceChange{}, false
	}
}

func (s *Service) workspaceAdminCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message) error {
	if actor.Role != adminRole {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройки группы меняет администратор.")
	}
	cmd, arg := Command(msg.Text), strings.TrimSpace(arguments(msg.Text))
	if cmd == commandRole {
		return s.roleCommand(ctx, tx, updateID, actor, msg, arg)
	}
	change, ok := parseWorkspaceChange(cmd, arg)
	if !ok {
		return s.adminUsage(ctx, tx, updateID, msg)
	}
	if change.key == nlpModeSetting && (change.value == nlpAIShadowMode || change.value == nlpAutoMode) && !s.aiEnabled {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "ИИ-анализ пока недоступен: серверный флаг или ключ не настроены.")
	}
	if change.key == nlpModeSetting && change.value == nlpAutoMode {
		truePositive, falsePositive, negatives, err := tx.IntentAutoGate(ctx, actor.WorkspaceID, s.now().UTC().Add(-shadowTTL))
		if err != nil {
			return err
		}
		if truePositive+falsePositive < 40 || negatives < 200 || truePositive*100 < 95*(truePositive+falsePositive) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
				fmt.Sprintf("Автоматический режим пока недоступен: проверьте AI shadow. Точных созданий %d/%d (нужно ≥95%% и ≥40 кандидатов), обычных сообщений %d/200.",
					truePositive, truePositive+falsePositive, negatives))
		}
	}
	old, version, err := tx.WorkspaceSetting(ctx, actor.WorkspaceID, change.key, change.value)
	if err != nil {
		return err
	}
	return s.finishAdminChange(ctx, tx, updateID, actor, msg, "", change, old, version)
}

func (s *Service) roleCommand(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message, arg string) error {
	parts := strings.Fields(arg)
	if len(parts) != 2 || (parts[1] != "ADMIN" && parts[1] != "MEMBER" && parts[1] != "CATALOG_EDITOR") {
		return s.adminUsage(ctx, tx, updateID, msg)
	}
	userID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || userID <= 0 {
		return s.adminUsage(ctx, tx, updateID, msg)
	}
	old, subjectID, version, err := tx.SetMemberRole(ctx, actor.WorkspaceID, userID, parts[1])
	if err != nil {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Не удалось изменить роль: участник не найден или это последний администратор.")
	}
	return s.finishAdminChange(ctx, tx, updateID, actor, msg, subjectID,
		workspaceChange{"role", parts[1], "Роль участника обновлена."}, old, version)
}

func (s *Service) finishAdminChange(ctx context.Context, tx Tx, updateID int64, actor Actor, msg identity.Message,
	subjectID string, change workspaceChange, old string, version int64) error {
	if version == 0 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Настройка уже действует.")
	}
	if err := tx.AuditSetting(ctx, actor.WorkspaceID, actor.UserID, subjectID, change.key, old, change.value); err != nil {
		return err
	}
	if err := tx.Event(ctx, "WorkspaceSettingsChanged", actor.WorkspaceID, actor.WorkspaceID, version, strconv.FormatInt(updateID, 10), s.now().UTC()); err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, change.result)
}

func (s *Service) adminUsage(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
		"Формат: /timezone Europe/Moscow; /groupplace Кухня (или off); /dmflag on|off; /retention 30..365; /role user_id ADMIN|MEMBER|CATALOG_EDITOR; /nlp off|shadow|ai-shadow|auto")
}
