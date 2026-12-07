package app

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"strconv"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/google/uuid"
)

var ErrNotFound = errors.New("tea poll not found")
var ErrForbidden = errors.New("tea poll action forbidden")
var ErrConflict = errors.New("tea poll changed")

const noPollAccess = "Нет доступа"
const stalePollButton = "Кнопка устарела"

type Actor struct{ WorkspaceID, UserID, Role string }

type Store interface {
	Begin(context.Context) (Tx, error)
}

type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	Actor(context.Context, int64, int64, string, bool) (Actor, error)
	AvailableOptions(context.Context, string, string) ([]domain.Option, error)
	CatalogOption(context.Context, string, string) (domain.Option, error)
	Create(context.Context, domain.Poll) (domain.Poll, error)
	Find(context.Context, string, string, bool) (domain.Poll, error)
	List(context.Context, string) ([]domain.Poll, error)
	Vote(context.Context, domain.Poll, string, int) (bool, error)
	Save(context.Context, domain.Poll, int64) error
	ScheduleClose(context.Context, domain.Poll) error
	Event(context.Context, string, domain.Poll, string, time.Time) error
	Reply(context.Context, int64, int64, int64, int64, []byte) error
	CreateProposal(context.Context, domain.Proposal) (domain.Proposal, error)
	FindProposal(context.Context, string, string, bool) (domain.Proposal, error)
	ListProposals(context.Context, string, int64, int64) ([]domain.Proposal, error)
	ProposalVote(context.Context, domain.Proposal, string, bool) (bool, error)
	SaveProposal(context.Context, domain.Proposal, int64) error
	ProposalEvent(context.Context, string, domain.Proposal, string, time.Time) error
}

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
	choice := rand.Intn
	if len(chooser) > 0 && chooser[0] != nil {
		choice = chooser[0]
	}
	return &Service{store: store, botID: botID, now: now, choose: choice}
}

func Handles(update identity.Update) bool {
	if update.Callback != nil {
		return strings.HasPrefix(update.Callback.Data, "p:") || strings.HasPrefix(update.Callback.Data, "q:")
	}
	if update.Message == nil || update.Message.Chat.Type == "private" {
		return false
	}
	word, _, _ := strings.Cut(update.Message.Text, " ")
	switch strings.SplitN(word, "@", 2)[0] {
	case "/poll", "/propose", "/queue":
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
	if update.Message != nil {
		word, _, _ := strings.Cut(update.Message.Text, " ")
		if strings.SplitN(word, "@", 2)[0] == "/poll" {
			err = s.message(ctx, tx, update.UpdateID, *update.Message)
		} else {
			err = s.proposalMessage(ctx, tx, update.UpdateID, *update.Message)
		}
	}
	if update.Callback != nil {
		if strings.HasPrefix(update.Callback.Data, "q:") {
			result.CallbackText, err = s.proposalCallback(ctx, tx, update.UpdateID, *update.Callback)
		} else {
			result.CallbackText, err = s.callback(ctx, tx, update.UpdateID, *update.Callback)
		}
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
	actor, err := tx.Actor(ctx, msg.Chat.ID, msg.From.ID, msg.From.FirstName, true)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, args, _ := strings.Cut(strings.TrimSpace(msg.Text), " ")
	duration, choices, err := parseCommand(args)
	if err != nil {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Формат: /poll 30m | Вариант 1 | Вариант 2; или /poll 30m available [категория]. Срок 1m–24h.")
	}
	if len(choices) == 0 {
		available := strings.Fields(args)
		choices, err = tx.AvailableOptions(ctx, actor.WorkspaceID, strings.Join(available[2:], " "))
		if err != nil {
			return err
		}
	}
	now := s.now().UTC()
	poll, err := s.create(ctx, tx, actor, msg.Chat.ID, msg.MessageThreadID, choices, now.Add(duration), now, strconv.FormatInt(updateID, 10))
	if errors.Is(err, domain.ErrInvalidPoll) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Нужно 2–8 разных вариантов. Уточните категорию или добавьте варианты вручную.")
	}
	if err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Голосование создано: #"+poll.ID[:8]+". Карточка появится здесь.")
}

func parseCommand(args string) (time.Duration, []domain.Option, error) {
	parts := strings.Split(args, "|")
	if len(parts) == 0 {
		return 0, nil, domain.ErrInvalidPoll
	}
	first := strings.Fields(strings.TrimSpace(parts[0]))
	if len(first) == 0 {
		return 0, nil, domain.ErrInvalidPoll
	}
	duration, err := time.ParseDuration(first[0])
	if err != nil || duration < time.Minute || duration > 24*time.Hour {
		return 0, nil, domain.ErrInvalidPoll
	}
	if len(parts) == 1 {
		if len(first) < 2 || first[1] != "available" {
			return 0, nil, domain.ErrInvalidPoll
		}
		return duration, nil, nil
	}
	if len(first) != 1 {
		return 0, nil, domain.ErrInvalidPoll
	}
	options := make([]domain.Option, 0, len(parts)-1)
	for i, part := range parts[1:] {
		options = append(options, domain.Option{Position: i + 1, Title: strings.TrimSpace(part)})
	}
	return duration, options, domain.ValidateOptions(options)
}

func (s *Service) callback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.Message == nil || cb.From.IsBot {
		return noPollAccess, nil
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 4 || parts[0] != "p" {
		return stalePollButton, nil
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return stalePollButton, nil
	}
	position, err := strconv.Atoi(parts[3])
	if err != nil {
		return stalePollButton, nil
	}
	actor, err := tx.Actor(ctx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, true)
	if errors.Is(err, ErrNotFound) {
		return noPollAccess, nil
	}
	if err != nil {
		return "", err
	}
	poll, err := tx.Find(ctx, actor.WorkspaceID, parts[2], true)
	if errors.Is(err, ErrNotFound) {
		return stalePollButton, nil
	}
	if err != nil {
		return "", err
	}
	if poll.ChatID != cb.Message.Chat.ID || poll.ThreadID != cb.Message.MessageThreadID ||
		(poll.MessageID != 0 && poll.MessageID != cb.Message.MessageID) {
		return stalePollButton, nil
	}
	switch parts[1] {
	case "v":
		return s.voteCallback(ctx, tx, updateID, actor, poll, position)
	case "c", "r":
		return s.resolveCallback(ctx, tx, updateID, actor, poll, position, parts[1] == "r")
	default:
		return stalePollButton, nil
	}
}

func (s *Service) voteCallback(ctx context.Context, tx Tx, updateID int64, actor Actor, poll domain.Poll, position int) (string, error) {
	if err := poll.CanVote(s.now().UTC(), position); err != nil {
		return "Голосование закрыто или вариант недоступен", nil
	}
	changed, err := tx.Vote(ctx, poll, actor.UserID, position)
	if err != nil {
		return "", err
	}
	if !changed {
		return "Вы уже выбрали этот вариант", nil
	}
	poll.Version++
	if err := tx.Save(ctx, poll, poll.Version-1); err != nil {
		return "", err
	}
	if err := tx.Event(ctx, "TeaPollVoteChanged", poll, strconv.FormatInt(updateID, 10), s.now().UTC()); err != nil {
		return "", err
	}
	return "Голос учтён", nil
}

func (s *Service) resolveCallback(ctx context.Context, tx Tx, updateID int64, actor Actor,
	poll domain.Poll, position int, random bool) (string, error) {
	if actor.UserID != poll.CreatorID && actor.Role != "ADMIN" {
		return "Выбор делает создатель или администратор", nil
	}
	if random {
		ties := poll.Tied()
		if len(ties) < 2 {
			return "Ничья уже разрешена", nil
		}
		position = ties[s.choose(len(ties))]
	}
	if err := poll.Resolve(position); err != nil {
		return "Вариант недоступен", nil
	}
	if err := tx.Save(ctx, poll, poll.Version-1); err != nil {
		return "", err
	}
	if err := tx.Event(ctx, "TeaPollResolved", poll, strconv.FormatInt(updateID, 10), s.now().UTC()); err != nil {
		return "", err
	}
	return "Предложение выбрано", nil
}

func (s *Service) create(ctx context.Context, tx Tx, actor Actor, chatID, threadID int64, options []domain.Option, closesAt, now time.Time, correlation string) (domain.Poll, error) {
	for i := range options {
		options[i].Position = i + 1
		if options[i].TeaID != "" {
			option, err := tx.CatalogOption(ctx, actor.WorkspaceID, options[i].TeaID)
			if err != nil {
				return domain.Poll{}, err
			}
			options[i].Title = option.Title
		}
	}
	if err := domain.ValidateOptions(options); err != nil {
		return domain.Poll{}, err
	}
	if closesAt.Sub(now) < time.Minute || closesAt.Sub(now) > 24*time.Hour {
		return domain.Poll{}, domain.ErrInvalidPoll
	}
	poll := domain.Poll{WorkspaceID: actor.WorkspaceID, CreatorID: actor.UserID, ChatID: chatID, ThreadID: threadID,
		Status: domain.OpenStatus, ClosesAt: closesAt, Version: 1, Options: options}
	created, err := tx.Create(ctx, poll)
	if err != nil {
		return domain.Poll{}, err
	}
	if err := tx.ScheduleClose(ctx, created); err != nil {
		return domain.Poll{}, err
	}
	return created, tx.Event(ctx, "TeaPollCreated", created, correlation, now)
}

func (s *Service) reply(ctx context.Context, tx Tx, updateID, chatID, threadID int64, message string) error {
	payload, err := json.Marshal(identity.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID, Text: message})
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, chatID, threadID, payload)
}

func (s *Service) Create(ctx context.Context, chatID, tgUserID int64, options []domain.Option, closesAt time.Time) (domain.Poll, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Poll{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return domain.Poll{}, err
	}
	poll, err := s.create(ctx, tx, actor, chatID, 0, options, closesAt, s.now().UTC(), uuid.NewString())
	if err != nil {
		return domain.Poll{}, err
	}
	return poll, tx.Commit(ctx)
}

func (s *Service) List(ctx context.Context, chatID, tgUserID int64) ([]domain.Poll, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return nil, err
	}
	polls, err := tx.List(ctx, actor.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return polls, tx.Commit(ctx)
}

func (s *Service) Vote(ctx context.Context, chatID, tgUserID int64, pollID string, position int, expectedVersion int64) (domain.Poll, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Poll{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return domain.Poll{}, err
	}
	poll, err := tx.Find(ctx, actor.WorkspaceID, pollID, true)
	if err != nil {
		return domain.Poll{}, err
	}
	if poll.ChatID != chatID {
		return domain.Poll{}, ErrNotFound
	}
	if expectedVersion != poll.Version {
		return domain.Poll{}, ErrConflict
	}
	if err := poll.CanVote(s.now().UTC(), position); err != nil {
		return domain.Poll{}, err
	}
	changed, err := tx.Vote(ctx, poll, actor.UserID, position)
	if err != nil {
		return domain.Poll{}, err
	}
	if changed {
		poll.Version++
		if err := tx.Save(ctx, poll, poll.Version-1); err != nil {
			return domain.Poll{}, err
		}
		if err := tx.Event(ctx, "TeaPollVoteChanged", poll, uuid.NewString(), s.now().UTC()); err != nil {
			return domain.Poll{}, err
		}
	}
	return poll, tx.Commit(ctx)
}
