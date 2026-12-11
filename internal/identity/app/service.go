package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type Service struct {
	store       Store
	botID       int64
	allowed     map[int64]int64
	zone        string
	checker     MemberChecker
	botUsername string
}

type MemberChecker interface {
	GetChatMember(context.Context, int64, int64) (string, error)
}

type Result struct {
	CallbackID   string
	CallbackText string
}

const (
	privateChat        = "private"
	leftStatus         = "left"
	kickedStatus       = "kicked"
	staleSettingButton = "Кнопка устарела"
	noGroupAccess      = "Нет доступа к этой группе"
)

func New(store Store, botID int64, allowed map[int64]int64, zone string, checker ...MemberChecker) *Service {
	service := &Service{store: store, botID: botID, allowed: allowed, zone: zone}
	if len(checker) > 0 {
		service.checker = checker[0]
	}
	return service
}

func (s *Service) SetBotUsername(username string) { s.botUsername = username }

func (s *Service) Bootstrap(ctx context.Context) error {
	for chatID, adminID := range s.allowed {
		if err := s.bootstrapWorkspace(ctx, chatID, adminID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) bootstrapWorkspace(ctx context.Context, chatID, adminID int64) error {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("bootstrap transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, found, err := tx.Workspace(ctx, chatID, true)
	if err != nil {
		return fmt.Errorf("bootstrap workspace: %w", err)
	}
	if found {
		return tx.Commit(ctx)
	}
	workspaceID, err := tx.CreateWorkspace(ctx, chatID, s.zone)
	if err != nil {
		return fmt.Errorf("bootstrap workspace: %w", err)
	}
	userID, err := tx.BootstrapUser(ctx, adminID)
	if err != nil {
		return fmt.Errorf("bootstrap administrator: %w", err)
	}
	if err := tx.GrantAdmin(ctx, workspaceID, userID); err != nil {
		return fmt.Errorf("bootstrap membership: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit bootstrap: %w", err)
	}
	return nil
}

func (s *Service) Process(ctx context.Context, update Update) (Result, error) {
	result := Result{}
	if update.Callback != nil {
		result.CallbackID = update.Callback.ID
	}
	memberLeft := false
	if update.Callback != nil {
		memberLeft = s.confirmedLeft(ctx, *update.Callback)
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return result, fmt.Errorf("begin update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	inserted, err := tx.RecordUpdate(ctx, s.botID, update.UpdateID)
	if err != nil {
		return result, fmt.Errorf("deduplicate update: %w", err)
	}
	if !inserted {
		result.CallbackText = "Уже обработано"
		return result, nil
	}
	switch {
	case update.Message != nil:
		err = s.message(ctx, tx, update.UpdateID, *update.Message)
	case update.Callback != nil:
		result.CallbackText, err = s.callback(ctx, tx, update.UpdateID, *update.Callback, memberLeft)
	case update.MyChatMember != nil:
		err = s.botMembership(ctx, tx, *update.MyChatMember)
	case update.ChatMember != nil:
		err = s.memberChange(ctx, tx, *update.ChatMember)
	}
	if err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return result, fmt.Errorf("commit update: %w", err)
	}
	return result, nil
}

func (s *Service) message(ctx context.Context, tx Tx, updateID int64, msg Message) error {
	if msg.Chat.Type != privateChat && msg.MigrateToChatID != 0 {
		workspaceID, ok, err := tx.Workspace(ctx, msg.Chat.ID, false)
		if err != nil || !ok {
			return err
		}
		return tx.MigrateChat(ctx, workspaceID, msg.Chat.ID, msg.MigrateToChatID)
	}
	if msg.From == nil || msg.From.IsBot || msg.From.ID == s.botID {
		return nil
	}
	if msg.Chat.Type == privateChat {
		return s.privateMessage(ctx, tx, updateID, msg)
	}
	return s.groupMessage(ctx, tx, updateID, msg)
}

func (s *Service) privateMessage(ctx context.Context, tx Tx, updateID int64, msg Message) error {
	if msg.Chat.ID != msg.From.ID {
		return nil
	}
	userID, err := tx.UpsertUser(ctx, msg.From.ID, msg.From.FirstName, &msg.Chat.ID)
	if err != nil {
		return fmt.Errorf("save DM user: %w", err)
	}
	return s.privateCommand(ctx, tx, updateID, userID, msg)
}

func (s *Service) groupMessage(ctx context.Context, tx Tx, updateID int64, msg Message) error {
	workspaceID, ok, err := tx.Workspace(ctx, msg.Chat.ID, false)
	if err != nil || !ok {
		return err
	}
	userID, err := tx.UpsertUser(ctx, msg.From.ID, msg.From.FirstName, nil)
	if err != nil {
		return fmt.Errorf("save group user: %w", err)
	}
	if msg.Chat.Title != "" {
		err = tx.SetWorkspaceTitle(ctx, workspaceID, msg.Chat.Title)
		if err != nil {
			return fmt.Errorf("save group title: %w", err)
		}
	}
	err = tx.ObserveMember(ctx, workspaceID, userID, "ACTIVE")
	if err != nil {
		return fmt.Errorf("save membership: %w", err)
	}
	switch command(msg.Text) {
	case "/help":
		return s.enqueue(ctx, tx, updateID, "help", SendMessageRequest{
			ChatID: msg.Chat.ID, MessageThreadID: msg.MessageThreadID,
			Text: "🍵 /shu — начать шу; /tea [чай] — начать чаепитие; /tea в HH:MM — запланировать; /now — текущие; /schedule — запланированные; /schedulerules — регулярные; /scheduleadd HH:MM daily|weekdays — создать правило; /stock — доступные чаи; /catalog — каталог; /random [категория] — случайный доступный чай; /recipe UUID — рецепты чая; /stats [today|week|month], /status — статистика; /top — рейтинг чаёв; /request [чай] — найти мастера; /repeat — повторить прошлое. Мастер: /ready, /finish, /cancel, /settea, /time, /place, /capacity, /format, /timer 5m, /timer brew 2m, /timer pour 30s. Администратор: /timerpreset, /notify, /quiet, /timezone, /groupplace, /dmflag, /retention, /role, /teaadd, /teastatus, /teaimport, /recipeadd, /nlp off|shadow, /facts status|publish|on|off|time HH:MM. Серии: /scheduleoff UUID. Разметка: /shadow в личном чате. Личные настройки: /settings, /subscribe, /rate, /profile, /privacy.",
		})
	case "/settings", "/start":
		hint := "Личные настройки доступны в личном чате бота: /settings."
		if s.botUsername != "" {
			hint += " https://t.me/" + s.botUsername + "?start=settings"
		}
		return s.enqueue(ctx, tx, updateID, "settings_hint", SendMessageRequest{
			ChatID: msg.Chat.ID, MessageThreadID: msg.MessageThreadID,
			Text: hint,
		})
	}
	return nil
}

func (s *Service) privateCommand(ctx context.Context, tx Tx, updateID int64, userID string, msg Message) error {
	switch command(msg.Text) {
	case "/help":
		return s.enqueue(ctx, tx, updateID, "help", SendMessageRequest{ChatID: msg.Chat.ID,
			Text: "🍵 Команды: /start — начать, /settings — настройки, /subscribe — подписки, /privacy — данные, /export — экспорт, /delete — удаление, /recipe UUID — рецепты чая, /recipeadd — личный рецепт, /rate — оценить посещённое, /profile — чайный паспорт, /shadow — разметка NLP для администраторов, /help — справка."})
	case "/start", "/settings":
		req, err := s.settingsRequest(ctx, tx, userID, msg.Chat.ID)
		if err != nil {
			return err
		}
		return s.enqueue(ctx, tx, updateID, "settings", req)
	case "/subscribe":
		if args := strings.Fields(msg.Text); len(args) > 1 {
			return s.subscriptionQuietCommand(ctx, tx, updateID, userID, msg.Chat.ID, args[1:])
		}
		req, err := s.subscriptionMenu(ctx, tx, userID, msg.Chat.ID)
		if err != nil {
			return err
		}
		return s.enqueue(ctx, tx, updateID, "subscribe", req)
	case "/privacy":
		return s.enqueue(ctx, tx, updateID, "privacy", SendMessageRequest{ChatID: msg.Chat.ID,
			Text: "Бот хранит профиль, настройки, отклики и историю чаепитий. В режиме shadow до 7 дней хранятся ID сообщения группы и результат анализа без текста. /export выгружает ваши личные данные в этот чат. /delete удаляет связь с Telegram и личные настройки после подтверждения; общая история остаётся обезличенной. Сообщения Telegram и внешние копии не удаляются этой командой."})
	case "/export":
		return s.exportData(ctx, tx, updateID, userID, msg.Chat.ID)
	case "/delete":
		id, err := tx.CreateDeleteRequest(ctx, userID)
		if err != nil {
			return err
		}
		return s.enqueue(ctx, tx, updateID, "delete_confirm", SendMessageRequest{ChatID: msg.Chat.ID,
			Text:        "Удалить связь с Telegram и личные настройки? Общая история останется обезличенной. Подтвердите в течение 15 минут.",
			ReplyMarkup: &Markup{InlineKeyboard: [][]Button{{{Text: "Подтвердить удаление", Data: "privacy:delete:" + id}}}}})
	default:
		return nil
	}
}

func (s *Service) settingsRequest(ctx context.Context, tx Tx, userID string, chatID int64) (SendMessageRequest, error) {
	settings, err := tx.Settings(ctx, userID)
	if err != nil {
		return SendMessageRequest{}, err
	}
	var keyboard [][]Button
	for _, setting := range settings {
		id, title, chatID, optIn := setting.WorkspaceID, setting.Title, setting.ChatID, setting.DMOptIn
		if title == "" {
			title = fmt.Sprintf("Группа %d", chatID)
		}
		status := "выключены"
		if optIn {
			status = "включены"
		}
		keyboard = append(keyboard, []Button{{Text: title + " · DM " + status, Data: "dm:on:" + id},
			{Text: "Выключить DM", Data: "dm:off:" + id}})
	}
	text := "🍵 Личные настройки. Уведомления в DM включаются только по вашему выбору."
	if len(keyboard) == 0 {
		text = "Сначала напишите /help в разрешённой группе, чтобы связать профиль."
	}
	req := SendMessageRequest{ChatID: chatID, Text: text}
	if len(keyboard) > 0 {
		req.ReplyMarkup = &Markup{InlineKeyboard: keyboard}
	}
	return req, nil
}

func (s *Service) callback(ctx context.Context, tx Tx, updateID int64, cb CallbackQuery, memberLeft bool) (string, error) {
	if cb.From.IsBot || cb.From.ID == s.botID || cb.Message == nil || cb.Message.Chat.Type != privateChat ||
		cb.Message.Chat.ID != cb.From.ID || len(cb.Data) < 1 || len(cb.Data) > 64 || !utf8.ValidString(cb.Data) {
		return "Кнопка недоступна", nil
	}
	if strings.HasPrefix(cb.Data, "privacy:delete:") {
		id := strings.TrimPrefix(cb.Data, "privacy:delete:")
		if _, err := uuid.Parse(id); err != nil {
			return staleSettingButton, nil
		}
		deleted, err := tx.ConfirmDeleteRequest(ctx, id, cb.From.ID, cb.Message.Chat.ID)
		if err != nil {
			return "", err
		}
		if !deleted {
			return "Запрос истёк или уже обработан", nil
		}
		return "Личные данные удалены", s.enqueue(ctx, tx, updateID, "delete_done", SendMessageRequest{ChatID: cb.Message.Chat.ID,
			Text: "Личные данные удалены. Общая история обезличена; сообщения Telegram остаются в чатах."})
	}
	if strings.HasPrefix(cb.Data, "sub:") {
		return s.subscriptionCallback(ctx, tx, updateID, cb, memberLeft)
	}
	workspaceID, enabled, valid := parseDMAction(cb.Data)
	if !valid {
		return staleSettingButton, nil
	}
	allowed, err := tx.CallbackMember(ctx, cb.From.ID, cb.Message.Chat.ID, workspaceID)
	if err != nil {
		return "", fmt.Errorf("check callback membership: %w", err)
	}
	if !allowed {
		return noGroupAccess, nil
	}
	if memberLeft {
		return noGroupAccess, tx.DeactivateMember(ctx, workspaceID, cb.From.ID)
	}
	err = tx.SetDM(ctx, workspaceID, cb.From.ID, cb.Message.Chat.ID, enabled)
	if err != nil {
		return "", fmt.Errorf("save DM setting: %w", err)
	}
	if cb.Message.MessageID > 0 {
		if err := s.refreshSettings(ctx, tx, updateID, cb); err != nil {
			return "", err
		}
	}
	if enabled {
		return "DM включены", nil
	}
	return "DM выключены", nil
}

func parseDMAction(data string) (workspaceID string, enabled, valid bool) {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || parts[0] != "dm" || (parts[1] != "on" && parts[1] != "off") {
		return "", false, false
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return "", false, false
	}
	return parts[2], parts[1] == "on", true
}

func (s *Service) refreshSettings(ctx context.Context, tx Tx, updateID int64, cb CallbackQuery) error {
	userID, err := tx.UserID(ctx, cb.From.ID)
	if err != nil {
		return err
	}
	req, err := s.settingsRequest(ctx, tx, userID, cb.Message.Chat.ID)
	if err != nil {
		return err
	}
	edit := EditMessageRequest{ChatID: req.ChatID, MessageID: cb.Message.MessageID, Text: req.Text, ReplyMarkup: req.ReplyMarkup}
	return s.enqueueEdit(ctx, tx, updateID, edit)
}

func (s *Service) enqueueEdit(ctx context.Context, tx Tx, updateID int64, req EditMessageRequest) error {
	if len(req.Text) > MaxMessageBytes {
		req.Text = "Настройки слишком длинные. Отправьте /settings ещё раз."
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, s.botID, updateID, "settings_edit", "edit", req.ChatID, 0, data)
}

func (s *Service) confirmedLeft(ctx context.Context, cb CallbackQuery) bool {
	if s.checker == nil || cb.Message == nil || cb.Message.Chat.Type != privateChat || cb.Message.Chat.ID != cb.From.ID {
		return false
	}
	workspaceID, _, valid := parseDMAction(cb.Data)
	if strings.HasPrefix(cb.Data, "sub:") {
		workspaceID, valid = subscriptionWorkspace(cb.Data)
	}
	if !valid {
		return false
	}
	chatID, err := s.store.CallbackChat(ctx, cb.From.ID, cb.Message.Chat.ID, workspaceID)
	if err != nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	status, err := s.checker.GetChatMember(checkCtx, chatID, cb.From.ID)
	return err == nil && (status == leftStatus || status == kickedStatus)
}

func (s *Service) botMembership(ctx context.Context, tx Tx, change ChatMemberUpdated) error {
	if change.NewChatMember.User.ID != s.botID {
		return nil
	}
	workspaceID, found, err := tx.Workspace(ctx, change.Chat.ID, true)
	if err != nil || !found {
		return err
	}
	enabled := change.NewChatMember.Status != leftStatus && change.NewChatMember.Status != kickedStatus
	return tx.SetWorkspaceEnabled(ctx, workspaceID, enabled)
}

func (s *Service) memberChange(ctx context.Context, tx Tx, change ChatMemberUpdated) error {
	if change.NewChatMember.User.IsBot {
		return nil
	}
	workspaceID, ok, err := tx.Workspace(ctx, change.Chat.ID, false)
	if err != nil || !ok {
		return err
	}
	userID, err := tx.UpsertUser(ctx, change.NewChatMember.User.ID, change.NewChatMember.User.FirstName, nil)
	if err != nil {
		return err
	}
	active := change.NewChatMember.Status != leftStatus && change.NewChatMember.Status != kickedStatus
	status := "INACTIVE"
	if active {
		status = "ACTIVE"
	}
	return tx.ObserveMember(ctx, workspaceID, userID, status)
}

func (s *Service) enqueue(ctx context.Context, tx Tx, updateID int64, purpose string, req SendMessageRequest) error {
	if len(req.Text) > MaxMessageBytes {
		req.Text = "Сообщение слишком длинное. Откройте /settings или обратитесь к администратору."
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, s.botID, updateID, purpose, "send", req.ChatID, req.MessageThreadID, data)
}

func command(text string) string {
	if !strings.HasPrefix(text, "/") {
		return ""
	}
	word := strings.Fields(text)
	if len(word) == 0 {
		return ""
	}
	return strings.SplitN(word[0], "@", 2)[0]
}
