package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/google/uuid"
)

const (
	adminRole        = "ADMIN"
	pageSize         = 10
	privateChatType  = "private"
	stockCommand     = "/stock"
	recipeCommand    = "/recipe"
	recipeAddCommand = "/recipeadd"
	staleButtonReply = "Кнопка устарела"
	noCatalogAccess  = "Нет доступа"
)

type Service struct {
	store  Store
	botID  int64
	now    func() time.Time
	choose func(int) int
}

func New(store Store, botID int64, now func() time.Time, chooser ...func(int) int) *Service {
	if now == nil {
		now = time.Now
	}
	choose := rand.Intn
	if len(chooser) > 0 && chooser[0] != nil {
		choose = chooser[0]
	}
	return &Service{store: store, botID: botID, now: now, choose: choose}
}

func command(text string) string {
	parts := strings.Fields(text)
	if len(parts) == 0 {
		return ""
	}
	return strings.SplitN(parts[0], "@", 2)[0]
}

func arguments(text string) string {
	_, tail, ok := strings.Cut(strings.TrimSpace(text), " ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(tail)
}

func Handles(update identity.Update) bool {
	if update.Callback != nil {
		return strings.HasPrefix(update.Callback.Data, "cat:")
	}
	if update.Message == nil {
		return false
	}
	if update.Message.Chat.Type == privateChatType {
		return command(update.Message.Text) == recipeCommand || command(update.Message.Text) == recipeAddCommand
	}
	switch command(update.Message.Text) {
	case stockCommand, "/catalog", "/teaadd", "/teastatus", "/random", "/teaimport", recipeCommand, recipeAddCommand:
		return true
	default:
		return false
	}
}

func (s *Service) Process(ctx context.Context, update identity.Update) (identity.Result, error) {
	result := identity.Result{}
	if update.Callback != nil {
		result.CallbackID = update.Callback.ID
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
	switch {
	case update.Message != nil:
		err = s.message(ctx, tx, update.UpdateID, *update.Message)
	case update.Callback != nil:
		result.CallbackText, err = s.callback(ctx, tx, update.UpdateID, *update.Callback)
	}
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func (s *Service) message(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	if msg.From == nil || msg.From.IsBot {
		return nil
	}
	if msg.Chat.Type == privateChatType {
		return s.recipeMessage(ctx, tx, updateID, msg, Actor{}, true)
	}
	actor, err := tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	switch command(msg.Text) {
	case stockCommand, "/catalog":
		return s.listReply(ctx, tx, updateID, msg, actor, command(msg.Text) == stockCommand)
	case "/random":
		return s.randomReply(ctx, tx, updateID, msg, actor)
	case "/teaimport":
		return s.importPreview(ctx, tx, updateID, msg, actor)
	case recipeCommand, recipeAddCommand:
		return s.recipeMessage(ctx, tx, updateID, msg, actor, false)
	case "/teaadd":
		if actor.Role != adminRole {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Каталог меняет администратор.", nil)
		}
		parts := strings.SplitN(arguments(msg.Text), "|", 2)
		name := strings.TrimSpace(parts[0])
		category := ""
		if len(parts) == 2 {
			category = strings.TrimSpace(parts[1])
		}
		item, err := s.create(ctx, tx, actor, domain.Details{Name: name, Category: category}, strconv.FormatInt(updateID, 10))
		if errors.Is(err, domain.ErrInvalidItem) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /teaadd Название | категория", nil)
		}
		if err != nil {
			return err
		}
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			fmt.Sprintf("Чай добавлен: %s (#%s). Пока не в наличии.", item.Name, item.ID[:8]), nil)
	case "/teastatus":
		return s.statusCommand(ctx, tx, updateID, msg, actor)
	default:
		return nil
	}
}

type RandomResult struct {
	Item          domain.Item
	EligibleCount int
	Category      string
}

func (s *Service) selectRandom(ctx context.Context, tx Tx, actor Actor, category string) (RandomResult, error) {
	category = strings.TrimSpace(category)
	if len([]rune(category)) > 80 {
		return RandomResult{}, domain.ErrInvalidItem
	}
	items, err := tx.Eligible(ctx, actor.WorkspaceID, category)
	if err != nil {
		return RandomResult{}, err
	}
	if len(items) == 0 {
		return RandomResult{}, ErrNoEligible
	}
	index := s.choose(len(items))
	if index < 0 || index >= len(items) {
		return RandomResult{}, fmt.Errorf("random source returned invalid index")
	}
	return RandomResult{Item: items[index], EligibleCount: len(items), Category: category}, nil
}

func (s *Service) randomReply(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor) error {
	result, err := s.selectRandom(ctx, tx, actor, arguments(msg.Text))
	if errors.Is(err, ErrNoEligible) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Доступных чаёв по этому фильтру нет. Попробуйте /random без категории.", nil)
	}
	if errors.Is(err, domain.ErrInvalidItem) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Категория слишком длинная.", nil)
	}
	if err != nil {
		return err
	}
	filter := "все категории"
	if result.Category != "" {
		filter = "категория «" + result.Category + "»"
	}
	message := fmt.Sprintf("🎲 %s · %s. Выбрано из %d доступных (%s). Чаепитие не создано.",
		result.Item.Name, result.Item.Category, result.EligibleCount, filter)
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, message, nil)
}

func (s *Service) listReply(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor, availableOnly bool) error {
	query := arguments(msg.Text)
	items, err := tx.List(ctx, actor.WorkspaceID, query, availableOnly, pageSize, 0)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чаи не найдены.", nil)
	}
	lines := []string{"🍵 Каталог:"}
	var rows [][]identity.Button
	for _, item := range items {
		lines = append(lines, fmt.Sprintf("%s · %s · #%s", item.Name, item.Status, item.ID[:8]))
		if actor.Role == adminRole && item.Status != domain.Archived {
			rows = append(rows, []identity.Button{
				{Text: "В наличии #" + item.ID[:8], Data: fmt.Sprintf("cat:a:%s:%d", item.ID, item.Version)},
				{Text: "Закончился #" + item.ID[:8], Data: fmt.Sprintf("cat:u:%s:%d", item.ID, item.Version)},
			})
		}
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, strings.Join(lines, "\n"), rows)
}

func (s *Service) statusCommand(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor) error {
	parts := strings.Fields(arguments(msg.Text))
	if len(parts) < 2 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Формат: /teastatus UUID available|unavailable|archived [причина]", nil)
	}
	status := domain.Status(strings.ToUpper(parts[1]))
	if _, err := uuid.Parse(parts[0]); err != nil || !status.Valid() {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Неверный ID или статус чая.", nil)
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, parts[0], true)
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чай не найден.", nil)
	}
	if err != nil {
		return err
	}
	reason := ""
	if len(parts) > 2 {
		reason = strings.Join(parts[2:], " ")
	}
	_, err = s.changeStatus(ctx, tx, actor, &item, item.Version, status, reason, strconv.FormatInt(updateID, 10))
	if errors.Is(err, ErrForbidden) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Каталог меняет администратор.", nil)
	}
	if errors.Is(err, domain.ErrInvalidItem) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Причина слишком длинная.", nil)
	}
	if err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Статус чая: "+string(item.Status), nil)
}

func (s *Service) callback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.From.IsBot || cb.Message == nil || cb.Message.Chat.Type == privateChatType || len(cb.Data) > 64 {
		return "Кнопка недоступна", nil
	}
	if strings.HasPrefix(cb.Data, "cat:import:") {
		return s.confirmImport(ctx, tx, updateID, cb)
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 4 || parts[0] != "cat" {
		return staleButtonReply, nil
	}
	status := domain.Available
	if parts[1] == "u" {
		status = domain.Unavailable
	} else if parts[1] != "a" {
		return staleButtonReply, nil
	}
	version, err := strconv.ParseInt(parts[3], 10, 64)
	if _, parseErr := uuid.Parse(parts[2]); parseErr != nil || err != nil || version <= 0 {
		return staleButtonReply, nil
	}
	actor, err := tx.Actor(ctx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, false)
	if errors.Is(err, ErrNotFound) {
		return noCatalogAccess, nil
	}
	if err != nil {
		return "", err
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, parts[2], true)
	if errors.Is(err, ErrNotFound) {
		return "Чай не найден", nil
	}
	if err != nil {
		return "", err
	}
	changed, err := s.changeStatus(ctx, tx, actor, &item, version, status, "", strconv.FormatInt(updateID, 10))
	if errors.Is(err, ErrForbidden) {
		return "Каталог меняет администратор", nil
	}
	if errors.Is(err, ErrConflict) {
		return staleButtonReply, nil
	}
	if err != nil {
		return "", err
	}
	if !changed {
		return "Уже установлено", nil
	}
	return "Статус обновлён", nil
}

func (s *Service) create(ctx context.Context, tx Tx, actor Actor, details domain.Details, correlation string) (domain.Item, error) {
	details = details.Normalize()
	if actor.Role != adminRole {
		return domain.Item{}, ErrForbidden
	}
	if err := details.Validate(); err != nil {
		return domain.Item{}, err
	}
	item, err := tx.Create(ctx, actor, details)
	if err != nil {
		return item, err
	}
	if err := tx.AuditAvailability(ctx, actor, item, "", "created"); err != nil {
		return item, err
	}
	return item, tx.Event(ctx, "TeaItemCreated", item, correlation, s.now().UTC())
}

func (s *Service) changeStatus(ctx context.Context, tx Tx, actor Actor, item *domain.Item, version int64,
	status domain.Status, reason, correlation string) (bool, error) {
	if actor.Role != adminRole {
		return false, ErrForbidden
	}
	if len([]rune(reason)) > 500 {
		return false, domain.ErrInvalidItem
	}
	if version != item.Version {
		return false, ErrConflict
	}
	previous := item.Status
	changed, err := item.ChangeStatus(status)
	if err != nil || !changed {
		return changed, err
	}
	if err := tx.SaveStatus(ctx, *item, version); err != nil {
		return false, err
	}
	if err := tx.AuditAvailability(ctx, actor, *item, previous, reason); err != nil {
		return false, err
	}
	return true, tx.Event(ctx, "TeaAvailabilityChanged", *item, correlation, s.now().UTC())
}

func (s *Service) reply(ctx context.Context, tx Tx, updateID, chatID, threadID int64, message string, rows [][]identity.Button) error {
	req := identity.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID, Text: message}
	if len(rows) > 0 {
		req.ReplyMarkup = &identity.Markup{InlineKeyboard: rows}
	}
	data, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, chatID, threadID, data)
}

// CreateItem derives workspace and role from the Telegram actor before writing.
func (s *Service) CreateItem(ctx context.Context, chatID, telegramID int64, displayName string, details domain.Details) (domain.Item, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Item{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, displayName, false)
	if err != nil {
		return domain.Item{}, err
	}
	item, err := s.create(ctx, tx, actor, details, uuid.NewString())
	if err != nil {
		return domain.Item{}, err
	}
	return item, tx.Commit(ctx)
}

// UpdateItem replaces catalog metadata if its observed version is still current.
func (s *Service) UpdateItem(ctx context.Context, chatID, telegramID int64, displayName, id string,
	version int64, details domain.Details) (domain.Item, error) {
	details = details.Normalize()
	if err := details.Validate(); err != nil {
		return domain.Item{}, err
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Item{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, displayName, false)
	if err != nil {
		return domain.Item{}, err
	}
	if actor.Role != adminRole {
		return domain.Item{}, ErrForbidden
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, id, true)
	if err != nil {
		return domain.Item{}, err
	}
	if item.Version != version {
		return domain.Item{}, ErrConflict
	}
	item.Details = details
	item.Version++
	if err := tx.SaveDetails(ctx, item, version); err != nil {
		return domain.Item{}, err
	}
	if err := tx.Event(ctx, "TeaItemUpdated", item, uuid.NewString(), s.now().UTC()); err != nil {
		return domain.Item{}, err
	}
	return item, tx.Commit(ctx)
}

// ChangeAvailability applies an explicit, versioned availability change.
func (s *Service) ChangeAvailability(ctx context.Context, chatID, telegramID int64, displayName, id string,
	version int64, status domain.Status, reason string) (domain.Item, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Item{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, displayName, false)
	if err != nil {
		return domain.Item{}, err
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, id, true)
	if err != nil {
		return domain.Item{}, err
	}
	if _, err := s.changeStatus(ctx, tx, actor, &item, version, status, reason, uuid.NewString()); err != nil {
		return domain.Item{}, err
	}
	return item, tx.Commit(ctx)
}

// ListItems returns one bounded page from the caller's workspace.
func (s *Service) ListItems(ctx context.Context, chatID, telegramID int64, query string,
	availableOnly bool, offset int) ([]domain.Item, error) {
	if offset < 0 {
		return nil, domain.ErrInvalidItem
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return nil, err
	}
	items, err := tx.List(ctx, actor.WorkspaceID, strings.TrimSpace(query), availableOnly, pageSize, offset)
	if err != nil {
		return nil, err
	}
	return items, tx.Commit(ctx)
}

// RandomItem selects from current AVAILABLE items; it does not change catalog or sessions.
func (s *Service) RandomItem(ctx context.Context, chatID, telegramID int64, category string) (RandomResult, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return RandomResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return RandomResult{}, err
	}
	result, err := s.selectRandom(ctx, tx, actor, category)
	if err != nil {
		return RandomResult{}, err
	}
	return result, tx.Commit(ctx)
}
