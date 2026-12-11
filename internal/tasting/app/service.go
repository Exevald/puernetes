package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/tasting/domain"
	"github.com/google/uuid"
)

var ErrAccess = errors.New("tasting access denied")
var ErrSession = errors.New("session cannot be rated")
var ErrReview = errors.New("review not found")

const (
	privateChatType = "private"
	commandRateNote = "/ratenote"
	staleButton     = "Кнопка устарела"
	ProfilePageSize = 5
)

type Workspace struct{ ID, Title string }
type Session struct {
	ID, WorkspaceID, Group, Title, Status, TeaItemID string
	ReadyAt, CompletedAt                             *time.Time
	Score                                            int
	Notes                                            string
	Tags                                             []string
}
type Review struct {
	SessionID, Title string
	Score            int
	AttendedAt       time.Time
}
type Visit struct {
	Title      string
	AttendedAt time.Time
}
type Tea struct {
	ID, Name string
	Favorite bool
}
type Profile struct {
	Group               string
	Visited             int
	Categories, Regions []string
	Reviews             []Review
	Visits              []Visit
	Teas                []Tea
	HasMore             bool
}
type TopItem struct {
	Name    string
	Average float64
	Count   int
}

type Store interface {
	Begin(context.Context) (Tx, error)
}
type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	User(context.Context, int64, int64) (string, error)
	Group(context.Context, int64, int64) (string, error)
	Workspaces(context.Context, string) ([]Workspace, error)
	Eligible(context.Context, string, time.Time) ([]Session, error)
	Session(context.Context, string, string, time.Time) (Session, error)
	SaveReview(context.Context, string, string, Session, int) error
	DeleteReview(context.Context, string, string) error
	SetNotes(context.Context, string, string, string, []string) error
	Profile(context.Context, string, string, int) (Profile, error)
	ToggleFavorite(context.Context, string, string) (string, error)
	Top(context.Context, string) ([]TopItem, error)
	Reply(context.Context, int64, int64, string, string, int64, []byte) error
}

type Service struct {
	store Store
	botID int64
	now   func() time.Time
}

func New(store Store, botID int64, now func() time.Time) *Service {
	return &Service{store: store, botID: botID, now: now}
}

func Handles(update identity.Update) bool {
	if update.Callback != nil {
		return strings.HasPrefix(update.Callback.Data, "t:")
	}
	if update.Message == nil {
		return false
	}
	command := strings.SplitN(strings.TrimSpace(update.Message.Text), " ", 2)[0]
	command = strings.SplitN(command, "@", 2)[0]
	if update.Message.Chat.Type == privateChatType {
		if command == "/start" {
			return strings.HasPrefix(update.Message.Text, "/start rate_")
		}
		switch command {
		case "/rate", commandRateNote, "/ratetag", "/profile":
			return true
		}
	}
	return command == "/top" && update.Message.Chat.Type != privateChatType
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
	if update.Callback != nil {
		result.CallbackText, err = s.callback(ctx, tx, update.UpdateID, *update.Callback)
	} else if update.Message != nil {
		err = s.message(ctx, tx, update.UpdateID, *update.Message)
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
	if msg.Chat.Type != privateChatType {
		return s.groupTop(ctx, tx, updateID, msg)
	}
	return s.privateMessage(ctx, tx, updateID, msg)
}

func (s *Service) groupTop(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	workspaceID, err := tx.Group(ctx, msg.Chat.ID, msg.From.ID)
	if errors.Is(err, ErrAccess) {
		return nil
	}
	if err != nil {
		return err
	}
	items, err := tx.Top(ctx, workspaceID)
	if err != nil {
		return err
	}
	lines := []string{"🏆 <b>Чайный рейтинг</b>"}
	if len(items) == 0 {
		lines = append(lines, "Пока нет чаёв с тремя оценками.")
	}
	for i, item := range items {
		lines = append(lines, fmt.Sprintf("%d. %s — %.1f/5 · %d оценок", i+1, html.EscapeString(item.Name), item.Average, item.Count))
	}
	return s.reply(ctx, tx, updateID, "top", msg.Chat.ID, 0, strings.Join(lines, "\n"), nil)
}

func (s *Service) privateMessage(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
	userID, err := tx.User(ctx, msg.From.ID, msg.Chat.ID)
	if errors.Is(err, ErrAccess) {
		return s.reply(ctx, tx, updateID, "no_access", msg.Chat.ID, 0, "Сначала напишите боту в разрешённой группе.", nil)
	}
	if err != nil {
		return err
	}
	parts := strings.Fields(msg.Text)
	if len(parts) == 0 {
		return nil
	}
	cmd := strings.SplitN(parts[0], "@", 2)[0]
	switch cmd {
	case "/rate":
		return s.rateMenu(ctx, tx, updateID, userID, msg.Chat.ID)
	case "/profile":
		return s.profileMenu(ctx, tx, updateID, userID, msg.Chat.ID)
	case "/start":
		id := strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(msg.Text, "/start")), "rate_")
		if _, err := uuid.Parse(id); err != nil {
			return s.rateMenu(ctx, tx, updateID, userID, msg.Chat.ID)
		}
		return s.rateCard(ctx, tx, updateID, userID, msg.Chat.ID, 0, id)
	case commandRateNote, "/ratetag":
		return s.notesCommand(ctx, tx, updateID, userID, msg, parts)
	}
	return nil
}

func (s *Service) notesCommand(ctx context.Context, tx Tx, updateID int64, userID string, msg identity.Message, parts []string) error {
	if len(parts) < 3 {
		return s.reply(ctx, tx, updateID, "usage", msg.Chat.ID, 0, "Формат: "+parts[0]+" UUID текст", nil)
	}
	if _, err := uuid.Parse(parts[1]); err != nil {
		return s.reply(ctx, tx, updateID, "bad_id", msg.Chat.ID, 0, "Неверный ID чаепития.", nil)
	}
	session, err := tx.Session(ctx, userID, parts[1], s.now())
	if errors.Is(err, ErrSession) {
		return s.reply(ctx, tx, updateID, "unavailable", msg.Chat.ID, 0, "Оценка сейчас недоступна.", nil)
	}
	if err != nil {
		return err
	}
	if session.Score == 0 {
		return s.reply(ctx, tx, updateID, "no_review", msg.Chat.ID, 0, "Сначала поставьте оценку через /rate.", nil)
	}
	value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(msg.Text, parts[0])), parts[1]))
	var notes string
	var tags []string
	if strings.SplitN(parts[0], "@", 2)[0] == commandRateNote {
		if value == "-" {
			value = ""
		}
		notes = value
	} else {
		if value == "-" {
			tags = []string{}
		} else {
			tags = strings.Split(value, ",")
		}
	}
	notes, tags, err = domain.Notes(notes, tags)
	if err != nil {
		return s.reply(ctx, tx, updateID, "bad_notes", msg.Chat.ID, 0, "Заметка до 500 символов; до пяти нот или тегов по 30 символов.", nil)
	}
	if err := tx.SetNotes(ctx, userID, session.ID, notes, tags); err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, "notes", msg.Chat.ID, 0, "Заметка сохранена. Она видна только вам.", nil)
}

func (s *Service) callback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.Message == nil || cb.Message.Chat.Type != privateChatType || cb.Message.Chat.ID != cb.From.ID {
		return "Откройте личный чат бота", nil
	}
	userID, err := tx.User(ctx, cb.From.ID, cb.Message.Chat.ID)
	if errors.Is(err, ErrAccess) {
		return "Нет доступа", nil
	}
	if err != nil {
		return "", err
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) < 3 {
		return staleButton, nil
	}
	id := parts[2]
	if _, err := uuid.Parse(id); err != nil {
		return staleButton, nil
	}
	switch parts[1] {
	case "s":
		return "", s.rateCard(ctx, tx, updateID, userID, cb.Message.Chat.ID, cb.Message.MessageID, id)
	case "r":
		return s.reviewCallback(ctx, tx, updateID, userID, cb, parts)
	case "d":
		if err := tx.DeleteReview(ctx, userID, id); err != nil {
			return "", err
		}
		return "Оценка удалена", s.reply(ctx, tx, updateID, "review_deleted", cb.Message.Chat.ID, cb.Message.MessageID, "⭐ Оценка удалена. История посещения осталась в паспорте.", nil)
	case "p":
		page := 0
		if len(parts) == 4 {
			page, err = strconv.Atoi(parts[3])
			if err != nil || page < 0 || page > 10000 {
				return staleButton, nil
			}
		}
		return "", s.profileCard(ctx, tx, updateID, userID, cb.Message.Chat.ID, cb.Message.MessageID, id, page)
	case "f":
		workspaceID, err := tx.ToggleFavorite(ctx, userID, id)
		if errors.Is(err, ErrAccess) {
			return "Нет доступа к этому чаю", nil
		}
		if err != nil {
			return "", err
		}
		return "Избранное обновлено", s.profileCard(ctx, tx, updateID, userID, cb.Message.Chat.ID, cb.Message.MessageID, workspaceID, 0)
	}
	return staleButton, nil
}

func (s *Service) reviewCallback(ctx context.Context, tx Tx, updateID int64, userID string, cb identity.CallbackQuery, parts []string) (string, error) {
	id := parts[2]
	session, err := tx.Session(ctx, userID, id, s.now())
	if errors.Is(err, ErrSession) {
		return "Оценка сейчас недоступна", nil
	}
	if err != nil {
		return "", err
	}
	if !domain.CanRate(session.Status, session.ReadyAt, session.CompletedAt, s.now()) {
		return "Оценка сейчас недоступна", nil
	}
	if len(parts) != 4 {
		return staleButton, nil
	}
	var score int
	score, err = strconv.Atoi(parts[3])
	if err != nil || !domain.ValidScore(score) {
		return staleButton, nil
	}
	err = tx.SaveReview(ctx, userID, id, session, score)
	if err != nil {
		return "", err
	}
	return "Сохранено", s.rateCard(ctx, tx, updateID, userID, cb.Message.Chat.ID, cb.Message.MessageID, id)
}

func (s *Service) rateMenu(ctx context.Context, tx Tx, updateID int64, userID string, chatID int64) error {
	items, err := tx.Eligible(ctx, userID, s.now())
	if err != nil {
		return err
	}
	buttons := &identity.Markup{}
	for _, item := range items {
		label := item.Title
		if label == "" {
			label = "Чай пока не выбран"
		}
		buttons.InlineKeyboard = append(buttons.InlineKeyboard, []identity.Button{{Text: buttonLabel(item.Group + " · " + label), Data: "t:s:" + item.ID}})
	}
	text := "⭐ <b>Оценить чаепитие</b>\nВыберите посещённый сеанс. Оценка видна только вам."
	if len(items) == 0 {
		text = "⭐ <b>Оценить чаепитие</b>\nНет посещённых сеансов в окне оценки."
		buttons = nil
	}
	return s.reply(ctx, tx, updateID, "rate_menu", chatID, 0, text, buttons)
}

func (s *Service) rateCard(ctx context.Context, tx Tx, updateID int64, userID string, chatID, messageID int64, sessionID string) error {
	item, err := tx.Session(ctx, userID, sessionID, s.now())
	if errors.Is(err, ErrSession) {
		return s.reply(ctx, tx, updateID, "unavailable", chatID, messageID, "Оценка этого чаепития недоступна.", nil)
	}
	if err != nil {
		return err
	}
	name := item.Title
	if name == "" {
		name = "Чай пока не выбран"
	}
	text := "⭐ <b>" + html.EscapeString(name) + "</b>\n" + html.EscapeString(item.Group) + "\n"
	if item.Score > 0 {
		text += fmt.Sprintf("Ваша оценка: <b>%d/5</b>\n", item.Score)
	} else {
		text += "Оценки пока нет.\n"
	}
	if item.Notes != "" {
		text += "Заметка: " + html.EscapeString(item.Notes) + "\n"
	}
	if len(item.Tags) > 0 {
		text += "Ноты: " + html.EscapeString(strings.Join(item.Tags, ", ")) + "\n"
	}
	text += "Выберите оценку. Для заметки: <code>/ratenote " + item.ID + " текст</code>\nДля нот: <code>/ratetag " + item.ID + " ореховый,сладкий</code>"
	row := make([]identity.Button, 0, 5)
	for i := 1; i <= 5; i++ {
		row = append(row, identity.Button{Text: strconv.Itoa(i) + " ⭐", Data: fmt.Sprintf("t:r:%s:%d", item.ID, i)})
	}
	markup := &identity.Markup{InlineKeyboard: [][]identity.Button{row}}
	if item.Score > 0 {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: "Удалить оценку", Data: "t:d:" + item.ID}})
	}
	return s.reply(ctx, tx, updateID, "rate_card", chatID, messageID, text, markup)
}

func (s *Service) profileMenu(ctx context.Context, tx Tx, updateID int64, userID string, chatID int64) error {
	workspaces, err := tx.Workspaces(ctx, userID)
	if err != nil {
		return err
	}
	if len(workspaces) == 1 {
		return s.profileCard(ctx, tx, updateID, userID, chatID, 0, workspaces[0].ID, 0)
	}
	markup := &identity.Markup{}
	for _, workspace := range workspaces {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: buttonLabel(workspace.Title), Data: "t:p:" + workspace.ID}})
	}
	if len(workspaces) == 0 {
		return s.reply(ctx, tx, updateID, "profile", chatID, 0, "Групп пока нет.", nil)
	}
	return s.reply(ctx, tx, updateID, "profile", chatID, 0, "🍃 <b>Чайный паспорт</b>\nВыберите группу:", markup)
}

func (s *Service) profileCard(ctx context.Context, tx Tx, updateID int64, userID string, chatID, messageID int64, workspaceID string, page int) error {
	profile, err := tx.Profile(ctx, userID, workspaceID, page)
	if errors.Is(err, ErrAccess) {
		return s.reply(ctx, tx, updateID, "no_access", chatID, messageID, "Нет доступа к этой группе.", nil)
	}
	if err != nil {
		return err
	}
	lines := []string{"🍃 <b>Чайный паспорт</b> · стр. " + strconv.Itoa(page+1), html.EscapeString(profile.Group), fmt.Sprintf("Попробовано чаёв из каталога: <b>%d</b>", profile.Visited)}
	if len(profile.Categories) > 0 {
		lines = append(lines, "Категории: "+html.EscapeString(strings.Join(profile.Categories, ", ")))
	}
	if len(profile.Regions) > 0 {
		lines = append(lines, "Регионы: "+html.EscapeString(strings.Join(profile.Regions, ", ")))
	}
	if len(profile.Reviews) > 0 {
		lines = append(lines, "\n<b>Последние впечатления</b>")
	}
	markup := &identity.Markup{}
	for _, review := range profile.Reviews {
		lines = append(lines, fmt.Sprintf("• %s · %d/5", html.EscapeString(review.Title), review.Score))
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: buttonLabel("Удалить оценку · " + review.Title), Data: "t:d:" + review.SessionID}})
	}
	if len(profile.Visits) > 0 {
		lines = append(lines, "\n<b>Недавние чаепития</b>")
	}
	for _, visit := range profile.Visits {
		title := visit.Title
		if title == "" {
			title = "Чай не указан"
		}
		lines = append(lines, "• "+html.EscapeString(title)+" · "+visit.AttendedAt.Format("02.01"))
	}
	lines = append(lines, "\n<b>Избранное</b>")
	for _, tea := range profile.Teas {
		if tea.Favorite {
			lines = append(lines, "★ "+html.EscapeString(tea.Name))
		}
		label := "☆ " + tea.Name
		if tea.Favorite {
			label = "★ " + tea.Name
		}
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: buttonLabel(label), Data: "t:f:" + tea.ID}})
	}
	if len(profile.Teas) == 0 {
		lines = append(lines, "Доступных чаёв пока нет.")
	}
	if page > 0 {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: "← Назад", Data: fmt.Sprintf("t:p:%s:%d", workspaceID, page-1)}})
	}
	if profile.HasMore {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []identity.Button{{Text: "Далее →", Data: fmt.Sprintf("t:p:%s:%d", workspaceID, page+1)}})
	}
	return s.reply(ctx, tx, updateID, "profile_card", chatID, messageID, strings.Join(lines, "\n"), markup)
}

func (s *Service) reply(ctx context.Context, tx Tx, updateID int64, purpose string, chatID, messageID int64, text string, markup *identity.Markup) error {
	var payload []byte
	var err error
	method := "send"
	if messageID == 0 {
		payload, err = json.Marshal(identity.SendMessageRequest{ChatID: chatID, Text: text, ParseMode: "HTML", ReplyMarkup: markup})
	} else {
		method = "edit"
		payload, err = json.Marshal(identity.EditMessageRequest{ChatID: chatID, MessageID: messageID, Text: text, ParseMode: "HTML", ReplyMarkup: markup})
	}
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, purpose, method, chatID, payload)
}

func buttonLabel(value string) string {
	const limit = 55
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}
