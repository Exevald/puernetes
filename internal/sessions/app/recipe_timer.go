package app

import (
	"context"
	"time"

	"github.com/Exevald/puernetes/internal/sessions/domain"
	"github.com/google/uuid"
)

// StartRecipeTimer starts one chosen pour; a recipe never changes the session status.
func (s *Service) StartRecipeTimer(ctx context.Context, chatID, telegramID int64,
	sessionID, recipeID string, step int, expectedVersion int64) (domain.Session, error) {
	if _, err := uuid.Parse(sessionID); err != nil {
		return domain.Session{}, ErrNotFound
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
	if session.ChatID != chatID || session.Master != actor.UserID && actor.Role != adminRole {
		return domain.Session{}, ErrForbidden
	}
	if session.Version != expectedVersion {
		return domain.Session{}, ErrConflict
	}
	if err := s.startRecipeTimer(ctx, tx, actor, &session, recipeID, step, uuid.NewString()); err != nil {
		return domain.Session{}, err
	}
	return session, tx.Commit(ctx)
}

func (s *Service) startRecipeTimer(ctx context.Context, tx Tx, actor Actor, session *domain.Session,
	recipeID string, step int, correlation string) error {
	if session.Status != domain.Preparing && session.Status != domain.Brewing && session.Status != domain.Ready {
		return domain.ErrTransition
	}
	if _, err := uuid.Parse(recipeID); err != nil || session.TeaItemID == "" {
		return ErrNotFound
	}
	teaID, infusions, err := tx.RecipeInfusions(ctx, actor.WorkspaceID, recipeID, actor.UserID)
	if err != nil {
		return err
	}
	if teaID != session.TeaItemID || step < 1 || step > len(infusions) {
		return ErrNotFound
	}
	seconds := infusions[step-1]
	if seconds < 1 || seconds > 3600 {
		return domain.ErrTransition
	}
	now := s.now().UTC()
	session.Version++
	if err := tx.SaveSession(ctx, session); err != nil {
		return err
	}
	if err := tx.ScheduleTimer(ctx, *session, actor.UserID, "pour", time.Duration(seconds)*time.Second, now); err != nil {
		return err
	}
	return tx.Event(ctx, "TeaTimerScheduled", session.Workspace, session.ID, session.Version, correlation, now)
}
