package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/Exevald/puernetes/internal/poll/domain"
	"github.com/google/uuid"
)

func (s *Service) proposalMessage(ctx context.Context, tx Tx, updateID int64, msg identity.Message) error {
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
	word, args, _ := strings.Cut(strings.TrimSpace(msg.Text), " ")
	if strings.SplitN(word, "@", 2)[0] == "/queue" {
		proposals, err := tx.ListProposals(ctx, actor.WorkspaceID, msg.Chat.ID, msg.MessageThreadID)
		if err != nil {
			return err
		}
		return s.proposalListReply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, proposals)
	}
	args = strings.TrimSpace(args)
	if args == "" {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /propose Название чая. Для каталога: /propose UUID чая.")
	}
	proposal := domain.Proposal{WorkspaceID: actor.WorkspaceID, ProposerID: actor.UserID, ChatID: msg.Chat.ID,
		ThreadID: msg.MessageThreadID, Title: args, Status: domain.OpenStatus, Version: 1}
	if _, err := uuid.Parse(args); err == nil {
		proposal.TeaID = args
	}
	created, err := s.createProposal(ctx, tx, proposal, fmt.Sprint(updateID))
	if errors.Is(err, domain.ErrInvalidProposal) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Название чая: 1–80 символов.")
	}
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Доступный чай с таким ID не найден.")
	}
	if err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Предложение #"+created.ID[:8]+" добавлено. Список: /queue")
}

func (s *Service) proposalListReply(ctx context.Context, tx Tx, updateID, chatID, threadID int64, proposals []domain.Proposal) error {
	if len(proposals) == 0 {
		return s.reply(ctx, tx, updateID, chatID, threadID, "Пока нет предложений. Добавьте чай через /propose.")
	}
	lines := []string{"🍵 Что предлагают заварить:"}
	rows := make([][]identity.Button, 0, len(proposals))
	for _, proposal := range proposals {
		lines = append(lines, fmt.Sprintf("%s · %d голосов · #%s", proposal.Title, proposal.Votes, proposal.ID[:8]))
		rows = append(rows, []identity.Button{
			{Text: "За", Data: "q:v:" + proposal.ID},
			{Text: "Снять голос", Data: "q:u:" + proposal.ID},
		})
	}
	payload, err := json.Marshal(identity.SendMessageRequest{ChatID: chatID, MessageThreadID: threadID,
		Text: strings.Join(lines, "\n"), ReplyMarkup: &identity.Markup{InlineKeyboard: rows}})
	if err != nil {
		return err
	}
	return tx.Reply(ctx, s.botID, updateID, chatID, threadID, payload)
}

func (s *Service) proposalCallback(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	if cb.Message == nil || cb.From.IsBot {
		return noPollAccess, nil
	}
	parts := strings.Split(cb.Data, ":")
	if len(parts) != 3 || parts[0] != "q" || (parts[1] != "v" && parts[1] != "u") {
		return stalePollButton, nil
	}
	if _, err := uuid.Parse(parts[2]); err != nil {
		return stalePollButton, nil
	}
	actor, err := tx.Actor(ctx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, true)
	if errors.Is(err, ErrNotFound) {
		return noPollAccess, nil
	}
	if err != nil {
		return "", err
	}
	proposal, err := tx.FindProposal(ctx, actor.WorkspaceID, parts[2], true)
	if errors.Is(err, ErrNotFound) {
		return stalePollButton, nil
	}
	if err != nil {
		return "", err
	}
	if proposal.ChatID != cb.Message.Chat.ID || proposal.ThreadID != cb.Message.MessageThreadID || proposal.Status != domain.OpenStatus {
		return "Предложение закрыто", nil
	}
	vote := parts[1] == "v"
	changed, err := tx.ProposalVote(ctx, proposal, actor.UserID, vote)
	if err != nil {
		return "", err
	}
	if !changed {
		return "Ответ уже учтён", nil
	}
	proposal.Version++
	if vote {
		proposal.Votes++
	} else {
		proposal.Votes--
	}
	if err := tx.SaveProposal(ctx, proposal, proposal.Version-1); err != nil {
		return "", err
	}
	if err := tx.ProposalEvent(ctx, "TeaProposalVoteChanged", proposal, fmt.Sprint(updateID), s.now().UTC()); err != nil {
		return "", err
	}
	if vote {
		return "Голос учтён", nil
	}
	return "Голос снят", nil
}

func (s *Service) createProposal(ctx context.Context, tx Tx, proposal domain.Proposal, correlation string) (domain.Proposal, error) {
	if proposal.TeaID != "" {
		option, err := tx.CatalogOption(ctx, proposal.WorkspaceID, proposal.TeaID)
		if err != nil {
			return domain.Proposal{}, err
		}
		proposal.Title = option.Title
	}
	if err := proposal.Validate(); err != nil {
		return domain.Proposal{}, err
	}
	created, err := tx.CreateProposal(ctx, proposal)
	if err != nil {
		return domain.Proposal{}, err
	}
	return created, tx.ProposalEvent(ctx, "TeaProposalCreated", created, correlation, s.now().UTC())
}

func (s *Service) Propose(ctx context.Context, chatID, tgUserID int64, title, teaID string) (domain.Proposal, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Proposal{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return domain.Proposal{}, err
	}
	proposal := domain.Proposal{WorkspaceID: actor.WorkspaceID, ProposerID: actor.UserID, ChatID: chatID,
		Title: strings.TrimSpace(title), TeaID: teaID, Status: domain.OpenStatus, Version: 1}
	created, err := s.createProposal(ctx, tx, proposal, uuid.NewString())
	if err != nil {
		return domain.Proposal{}, err
	}
	return created, tx.Commit(ctx)
}

func (s *Service) ListProposals(ctx context.Context, chatID, tgUserID int64) ([]domain.Proposal, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return nil, err
	}
	proposals, err := tx.ListProposals(ctx, actor.WorkspaceID, chatID, 0)
	if err != nil {
		return nil, err
	}
	return proposals, tx.Commit(ctx)
}

func (s *Service) VoteProposal(ctx context.Context, chatID, tgUserID int64, id string, vote bool, expectedVersion int64) (domain.Proposal, error) {
	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.Proposal{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actor, err := tx.Actor(ctx, chatID, tgUserID, "", false)
	if err != nil {
		return domain.Proposal{}, err
	}
	proposal, err := tx.FindProposal(ctx, actor.WorkspaceID, id, true)
	if err != nil {
		return domain.Proposal{}, err
	}
	if proposal.ChatID != chatID {
		return domain.Proposal{}, ErrNotFound
	}
	if proposal.Version != expectedVersion {
		return domain.Proposal{}, ErrConflict
	}
	if proposal.Status != domain.OpenStatus {
		return domain.Proposal{}, domain.ErrClosed
	}
	changed, err := tx.ProposalVote(ctx, proposal, actor.UserID, vote)
	if err != nil {
		return domain.Proposal{}, err
	}
	if changed {
		proposal.Version++
		if vote {
			proposal.Votes++
		} else {
			proposal.Votes--
		}
		if err := tx.SaveProposal(ctx, proposal, proposal.Version-1); err != nil {
			return domain.Proposal{}, err
		}
		if err := tx.ProposalEvent(ctx, "TeaProposalVoteChanged", proposal, uuid.NewString(), s.now().UTC()); err != nil {
			return domain.Proposal{}, err
		}
	}
	return proposal, tx.Commit(ctx)
}

var _ = time.Second
