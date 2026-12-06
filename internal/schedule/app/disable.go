package app

import (
	"context"
	"errors"
	"time"

	"github.com/Exevald/puernetes/internal/schedule/domain"
	sessiondomain "github.com/Exevald/puernetes/internal/sessions/domain"
)

func (s *Service) PreviewOff(ctx context.Context, chatID, telegramUserID int64, ruleID string) (OffPreview, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return OffPreview{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	preview, err := s.previewOffInTx(ctx, tx, chatID, telegramUserID, "", false, ruleID)
	if err != nil {
		return OffPreview{}, err
	}
	return preview, tx.Commit(ctx)
}

func (s *Service) previewOffInTx(ctx context.Context, tx Tx, chatID, telegramUserID int64,
	name string, observe bool, ruleID string) (OffPreview, error) {
	_, rule, err := authorizedRule(ctx, tx, chatID, telegramUserID, name, observe, ruleID)
	if err != nil {
		return OffPreview{}, err
	}
	if !rule.Enabled {
		return OffPreview{}, domain.ErrRuleConflict
	}
	candidates, err := tx.OffCandidates(ctx, rule.WorkspaceID, rule.ID, s.now().UTC())
	if err != nil {
		return OffPreview{}, err
	}
	preview := OffPreview{Rule: rule, Future: len(candidates)}
	for _, candidate := range candidates {
		booked, err := tx.HasBooking(ctx, rule.WorkspaceID, candidate.Session.ID)
		if err != nil {
			return OffPreview{}, err
		}
		if booked {
			preview.HasBooking = true
			break
		}
	}
	return preview, nil
}

func (s *Service) Disable(ctx context.Context, chatID, telegramUserID int64, ruleID string, expectedVersion int64) (int, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	count, err := s.disableInTx(ctx, tx, chatID, telegramUserID, "", false, ruleID, expectedVersion)
	if err != nil {
		return 0, err
	}
	return count, tx.Commit(ctx)
}

func (s *Service) disableInTx(ctx context.Context, tx Tx, chatID, telegramUserID int64,
	name string, observe bool, ruleID string, expectedVersion int64) (int, error) {
	_, rule, err := authorizedRule(ctx, tx, chatID, telegramUserID, name, observe, ruleID)
	if err != nil {
		return 0, err
	}
	oldVersion := rule.Version
	if err := rule.Disable(expectedVersion); err != nil {
		return 0, err
	}
	now := s.now().UTC()
	candidates, err := tx.OffCandidates(ctx, rule.WorkspaceID, rule.ID, now)
	if err != nil {
		return 0, err
	}
	for _, candidate := range candidates {
		booked, err := tx.HasBooking(ctx, rule.WorkspaceID, candidate.Session.ID)
		if err != nil {
			return 0, err
		}
		if booked {
			return 0, ErrBooked
		}
	}
	if err := tx.DisableRule(ctx, rule, oldVersion); err != nil {
		return 0, err
	}
	if err := tx.Event(ctx, "ScheduleRuleDisabled", rule.WorkspaceID, rule.ID,
		rule.Version, rule.ID, now); err != nil {
		return 0, err
	}
	for _, candidate := range candidates {
		if err := cancelFutureOccurrence(ctx, tx, rule, candidate, now); err != nil {
			return 0, err
		}
	}
	return len(candidates), nil
}

func authorizedRule(ctx context.Context, tx Tx, chatID, telegramUserID int64, name string,
	observe bool, ruleID string) (Actor, domain.Rule, error) {
	actor, err := tx.Actor(ctx, chatID, telegramUserID, name, observe)
	if err != nil {
		return Actor{}, domain.Rule{}, err
	}
	rule, err := tx.RuleForUpdate(ctx, RuleRef{WorkspaceID: actor.WorkspaceID, ID: ruleID})
	if err != nil {
		return Actor{}, domain.Rule{}, err
	}
	if actor.UserID != rule.MasterID && actor.Role != "ADMIN" {
		return Actor{}, domain.Rule{}, ErrForbidden
	}
	return actor, rule, nil
}

func cancelFutureOccurrence(ctx context.Context, tx Tx, rule domain.Rule, candidate OffCandidate, now time.Time) error {
	session := candidate.Session
	changed, err := session.Transition(sessiondomain.Canceled, now)
	if err != nil {
		return err
	}
	if !changed {
		return errors.New("planned occurrence was not canceled")
	}
	if err := tx.SaveSession(ctx, &session); err != nil {
		return err
	}
	if err := tx.SyncSessionJobs(ctx, session, "ScheduleOccurrenceCanceled", now); err != nil {
		return err
	}
	if err := tx.CancelOccurrence(ctx, rule.WorkspaceID, candidate.OccurrenceID); err != nil {
		return err
	}
	return tx.Event(ctx, "ScheduleOccurrenceCanceled", rule.WorkspaceID, session.ID,
		session.Version, candidate.OccurrenceID, now)
}
