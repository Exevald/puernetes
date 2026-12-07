package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/google/uuid"
)

const importTTL = 24 * time.Hour

func importText(text string) string {
	_, tail, ok := strings.Cut(strings.TrimSpace(text), "\n")
	if ok {
		return strings.TrimSpace(tail)
	}
	return arguments(text)
}

func (s *Service) importPreview(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor) error {
	if !canEditCatalog(actor.Role) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Импортирует администратор или редактор.", nil)
	}
	items, issues := ParseImport(importText(msg.Text))
	names := make([]string, 0, len(items))
	for _, item := range items {
		names = append(names, strings.ToLower(item.Name))
	}
	existing, err := tx.ExistingTeaNames(ctx, actor.WorkspaceID, names)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].PossibleDuplicate = items[i].PossibleDuplicate || existing[strings.ToLower(items[i].Name)]
	}
	preview := renderImportPreview(items, issues)
	if len(preview) > identity.MaxMessageBytes {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Заказ слишком длинный для предпросмотра. Разделите его на части.", nil)
	}
	draft, err := tx.CreateImportDraft(ctx, ImportDraft{WorkspaceID: actor.WorkspaceID,
		ActorID: actor.UserID, ChatID: msg.Chat.ID, Items: items, Issues: issues,
		ExpiresAt: s.now().UTC().Add(importTTL)})
	if err != nil {
		return err
	}
	var rows [][]identity.Button
	if len(items) > 0 && len(issues) == 0 {
		rows = [][]identity.Button{{{Text: "Подтвердить импорт", Data: "cat:import:" + draft.ID}}}
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, preview, rows)
}

func renderImportPreview(items []ImportLine, issues []ImportIssue) string {
	lines := []string{"🍵 Предпросмотр заказа. Цены показаны для сверки и не являются массой или остатком."}
	for _, item := range items {
		warning := ""
		if item.PossibleDuplicate {
			warning = " · возможный дубль, будет пропущен"
		}
		lines = append(lines, fmt.Sprintf("%d. %s · %d шт · %d,%02d ₽%s", item.Number, item.Name,
			item.Quantity, item.PriceKopeks/100, item.PriceKopeks%100, warning))
	}
	for _, issue := range issues {
		lines = append(lines, fmt.Sprintf("Строка %d: %s", issue.Number, importIssueText(issue.Code)))
	}
	if len(issues) > 0 {
		lines = append(lines, "Исправьте строки и отправьте /teaimport заново.")
	} else {
		lines = append(lines, "Подтверждение добавит только новые названия со статусом UNAVAILABLE.")
	}
	return strings.Join(lines, "\n")
}

func importIssueText(code string) string {
	switch code {
	case "too_long":
		return "текст заказа слишком длинный"
	case "too_many_lines":
		return "слишком много строк"
	case "empty":
		return "заказ пуст"
	default:
		return "ожидается «Название | количество | цена ₽»"
	}
}

func (s *Service) confirmImport(ctx context.Context, tx Tx, updateID int64, cb identity.CallbackQuery) (string, error) {
	id := strings.TrimPrefix(cb.Data, "cat:import:")
	if _, err := uuid.Parse(id); err != nil {
		return staleButtonReply, nil
	}
	actor, err := tx.Actor(ctx, cb.Message.Chat.ID, cb.From.ID, cb.From.FirstName, false)
	if errors.Is(err, ErrNotFound) {
		return noCatalogAccess, nil
	}
	if err != nil {
		return "", err
	}
	if !canEditCatalog(actor.Role) {
		return "Импортирует администратор или редактор", nil
	}
	draft, err := tx.FindImportDraft(ctx, actor.WorkspaceID, id)
	if errors.Is(err, ErrNotFound) {
		return "Предпросмотр недоступен", nil
	}
	if err != nil {
		return "", err
	}
	if draft.ChatID != cb.Message.Chat.ID {
		return noCatalogAccess, nil
	}
	if draft.Status == "CONFIRMED" {
		return "Уже импортировано: " + strconv.Itoa(len(draft.ResultItemIDs)), nil
	}
	if len(draft.Issues) > 0 || !s.now().UTC().Before(draft.ExpiresAt) {
		return "Исправьте заказ или создайте новый предпросмотр", nil
	}
	names := make([]string, 0, len(draft.Items))
	for _, line := range draft.Items {
		names = append(names, strings.ToLower(line.Name))
	}
	existing, err := tx.ExistingTeaNames(ctx, actor.WorkspaceID, names)
	if err != nil {
		return "", err
	}
	resultIDs := make([]string, 0, len(draft.Items))
	for i, line := range draft.Items {
		if line.PossibleDuplicate || existing[strings.ToLower(line.Name)] {
			continue
		}
		item, err := s.create(ctx, tx, actor, domain.Details{Name: line.Name},
			fmt.Sprintf("%d:%d", updateID, i))
		if err != nil {
			return "", err
		}
		resultIDs = append(resultIDs, item.ID)
	}
	if err := tx.ConfirmImportDraft(ctx, draft, resultIDs, s.now().UTC()); err != nil {
		return "", err
	}
	return "Импортировано: " + strconv.Itoa(len(resultIDs)), s.reply(ctx, tx, updateID,
		cb.Message.Chat.ID, cb.Message.MessageThreadID,
		fmt.Sprintf("🍵 Импортировано %d чаёв. Они пока не в наличии.", len(resultIDs)), nil)
}
