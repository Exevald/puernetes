package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Exevald/puernetes/internal/schedule/domain"
	sessiondomain "github.com/Exevald/puernetes/internal/sessions/domain"
)

var ErrNotFound = errors.New("schedule scope not found")
var ErrForbidden = errors.New("not allowed to manage this schedule")
var ErrBooked = errors.New("schedule has reserved future sessions")

type Actor struct {
	WorkspaceID, UserID, Role, Timezone, DefaultPlace string
}

type OffCandidate struct {
	OccurrenceID string
	Session      sessiondomain.Session
}

type OffPreview struct {
	Rule       domain.Rule
	Future     int
	HasBooking bool
}

type CreateInput struct {
	ChatID, ThreadID, TelegramUserID int64
	Title, TeaType, Place, ActorName string
	LocalTimeMinutes                 int
	WeekdaysMask                     int
	DurationMinutes                  int
	Capacity                         *int
}

type RuleRef struct{ WorkspaceID, ID string }

type Store interface {
	Begin(context.Context) (Tx, error)
	ActiveRuleRefs(context.Context) ([]RuleRef, error)
}

type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	Actor(context.Context, int64, int64, string, bool) (Actor, error)
	CreateRule(context.Context, *domain.Rule) error
	Rules(context.Context, string) ([]domain.Rule, error)
	RuleForUpdate(context.Context, RuleRef) (domain.Rule, error)
	CreateOccurrence(context.Context, domain.Rule, domain.Occurrence, time.Time) (bool, error)
	Event(context.Context, string, string, string, int64, string, time.Time) error
	OffCandidates(context.Context, string, string, time.Time) ([]OffCandidate, error)
	HasBooking(context.Context, string, string) (bool, error)
	DisableRule(context.Context, domain.Rule, int64) error
	CancelOccurrence(context.Context, string, string) error
	SaveSession(context.Context, *sessiondomain.Session) error
	SyncSessionJobs(context.Context, sessiondomain.Session, string, time.Time) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	Reply(context.Context, int64, int64, string, int64, int64, []byte) error
}

type Service struct {
	store Store
	now   func() time.Time
	botID int64
}

func New(store Store, now func() time.Time, botID ...int64) *Service {
	service := &Service{store: store, now: now}
	if len(botID) > 0 {
		service.botID = botID[0]
	}
	return service
}

func (s *Service) Create(ctx context.Context, input CreateInput) (domain.Rule, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Rule{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rule, err := s.createInTx(ctx, tx, input, false)
	if err != nil {
		return domain.Rule{}, err
	}
	return rule, tx.Commit(ctx)
}

func (s *Service) createInTx(ctx context.Context, tx Tx, input CreateInput, observe bool) (domain.Rule, error) {
	actor, err := tx.Actor(ctx, input.ChatID, input.TelegramUserID, input.ActorName, observe)
	if err != nil {
		return domain.Rule{}, err
	}
	duration := input.DurationMinutes
	if duration == 0 {
		duration = 20
	}
	place := input.Place
	if place == "" {
		place = actor.DefaultPlace
	}
	rule := domain.Rule{WorkspaceID: actor.WorkspaceID, MasterID: actor.UserID,
		ChatID: input.ChatID, ThreadID: input.ThreadID, Title: input.Title, TeaType: input.TeaType,
		Place: place, Timezone: actor.Timezone, LocalTimeMinutes: input.LocalTimeMinutes,
		WeekdaysMask: input.WeekdaysMask, DurationMinutes: duration, Capacity: input.Capacity,
		Enabled: true, Version: 1}
	if err := rule.Validate(); err != nil {
		return domain.Rule{}, err
	}
	if err := tx.CreateRule(ctx, &rule); err != nil {
		return domain.Rule{}, err
	}
	if err := tx.Event(ctx, "ScheduleRuleCreated", rule.WorkspaceID, rule.ID, 1, rule.ID, s.now().UTC()); err != nil {
		return domain.Rule{}, err
	}
	return rule, nil
}

func (s *Service) List(ctx context.Context, chatID, telegramUserID int64) ([]domain.Rule, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramUserID, "", false)
	if err != nil {
		return nil, err
	}
	rules, err := tx.Rules(ctx, actor.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return rules, tx.Commit(ctx)
}

// Materialize is repeatable and serializes each rule with a row lock.
func (s *Service) Materialize(ctx context.Context) (int, error) {
	refs, err := s.store.ActiveRuleRefs(ctx)
	if err != nil {
		return 0, err
	}
	now := s.now().UTC()
	total := 0
	for _, ref := range refs {
		count, err := s.materializeRule(ctx, ref, now)
		if err != nil {
			return total, fmt.Errorf("materialize schedule %s: %w", ref.ID, err)
		}
		total += count
	}
	return total, nil
}

func (s *Service) materializeRule(ctx context.Context, ref RuleRef, now time.Time) (int, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rule, err := tx.RuleForUpdate(ctx, ref)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !rule.Enabled {
		return 0, nil
	}
	occurrences, err := rule.Occurrences(now, 14)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, occurrence := range occurrences {
		created, err := tx.CreateOccurrence(ctx, rule, occurrence, now)
		if err != nil {
			return 0, err
		}
		if created {
			count++
		}
	}
	return count, tx.Commit(ctx)
}
