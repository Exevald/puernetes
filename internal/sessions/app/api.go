package app

import (
	"context"
	"strings"

	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/google/uuid"
)

type SessionView struct {
	Session       domain.Session
	Participation Participation
	CanManage     bool
}

// ListForMember returns current and planned sessions visible to a verified workspace member.
func (s *Service) ListForMember(ctx context.Context, chatID, telegramID int64) ([]SessionView, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return nil, err
	}
	current, err := tx.CurrentSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return nil, err
	}
	planned, err := tx.PlannedSessions(ctx, actor.WorkspaceID)
	if err != nil {
		return nil, err
	}
	list := make([]SessionView, 0, len(current)+len(planned))
	for _, session := range append(current, planned...) {
		participation, err := tx.Participation(ctx, session.ID, actor.UserID)
		if err != nil {
			return nil, err
		}
		list = append(list, SessionView{Session: session, Participation: participation,
			CanManage: session.Master == actor.UserID || actor.Role == adminRole})
	}
	return list, tx.Commit(ctx)
}

// CreateForMember starts a session through the same transaction and outbox path as Telegram.
func (s *Service) CreateForMember(ctx context.Context, chatID, telegramID int64, title string) (domain.Session, error) {
	title = strings.TrimSpace(title)
	if len([]rune(title)) > 80 {
		return domain.Session{}, ErrSyntax
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return domain.Session{}, err
	}
	session, err := s.createSession(ctx, tx, actor, chatID, 0,
		CreateSpec{Title: title, Status: domain.Preparing}, uuid.NewString())
	if err != nil {
		return domain.Session{}, err
	}
	return session, tx.Commit(ctx)
}

// SetRSVP applies the same reservation rules used by Telegram callbacks.
func (s *Service) SetRSVP(ctx context.Context, chatID, telegramID int64, sessionID string,
	expectedVersion int64, target domain.RSVP) (domain.Session, error) {
	if expectedVersion < 1 {
		return domain.Session{}, ErrConflict
	}
	if target != "" && target != domain.Going && target != domain.Later && target != domain.SaveCup && target != domain.Skip {
		return domain.Session{}, ErrSyntax
	}
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, telegramID, "", false)
	if err != nil {
		return domain.Session{}, err
	}
	session, err := tx.FindSession(ctx, actor.WorkspaceID, sessionID, true)
	if err != nil {
		return domain.Session{}, err
	}
	if session.Version != expectedVersion {
		return domain.Session{}, ErrConflict
	}
	current, err := tx.Participation(ctx, session.ID, actor.UserID)
	if err != nil {
		return domain.Session{}, err
	}
	if _, err := s.updateRSVP(ctx, tx, actor, &session, current, target, s.now().UTC(), uuid.NewString()); err != nil {
		return domain.Session{}, err
	}
	return session, tx.Commit(ctx)
}
