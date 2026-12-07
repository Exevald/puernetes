package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Exevald/puernetes/internal/catalog/domain"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	"github.com/google/uuid"
)

const editUsage = "Формат: /teaedit UUID | версия | название | категория | теги через запятую | год или - | сезон | регион | производитель | описание | ссылка"

func (s *Service) editCommand(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor) error {
	id, version, details, err := parseEditCommand(arguments(msg.Text))
	if err != nil {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, editUsage, nil)
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, id, false)
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чай не найден.", nil)
	}
	if err != nil {
		return err
	}
	details.PhotoFileID = item.PhotoFileID
	updated, err := s.updateDetails(ctx, tx, actor, id, version, details, strconv.FormatInt(updateID, 10))
	return s.editorReply(ctx, tx, updateID, msg, updated, err)
}

func (s *Service) photoCommand(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor) error {
	parts := strings.Fields(arguments(messageText(msg)))
	clearPhoto := len(parts) == 3 && parts[2] == "off"
	if (len(parts) != 2 && !clearPhoto) || (len(msg.Photo) == 0 && !clearPhoto) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Прикрепите фото с подписью /teaphoto UUID версия или отправьте /teaphoto UUID версия off", nil)
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Неверный ID чая.", nil)
	}
	version, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || version < 1 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Неверная версия чая.", nil)
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, parts[0], false)
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чай не найден.", nil)
	}
	if err != nil {
		return err
	}
	details := item.Details
	if clearPhoto {
		details.PhotoFileID = ""
	} else {
		details.PhotoFileID = msg.Photo[len(msg.Photo)-1].FileID
	}
	updated, err := s.updateDetails(ctx, tx, actor, item.ID, version, details, strconv.FormatInt(updateID, 10))
	return s.editorReply(ctx, tx, updateID, msg, updated, err)
}

func (s *Service) editorReply(ctx context.Context, tx Tx, updateID int64, msg identity.Message,
	item domain.Item, err error) error {
	response := fmt.Sprintf("Чай обновлён: %s · версия %d.", item.Name, item.Version)
	switch {
	case errors.Is(err, ErrForbidden):
		response = "Каталог меняет администратор или редактор."
	case errors.Is(err, ErrConflict):
		response = "Чай изменился. Откройте каталог и повторите правку с новой версией."
	case errors.Is(err, domain.ErrInvalidItem):
		response = "Неверные поля чая или фото. Проверьте формат и длину."
	case err != nil:
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, response, nil)
}

func parseEditCommand(arg string) (itemID string, expectedVersion int64, recipe domain.Details, parseError error) {
	parts := strings.Split(arg, "|")
	if len(parts) != 11 {
		return "", 0, domain.Details{}, domain.ErrInvalidItem
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return "", 0, domain.Details{}, domain.ErrInvalidItem
	}
	version, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || version < 1 {
		return "", 0, domain.Details{}, domain.ErrInvalidItem
	}
	var year *int
	if parts[5] != "" && parts[5] != "-" {
		parsed, err := strconv.Atoi(parts[5])
		if err != nil {
			return "", 0, domain.Details{}, domain.ErrInvalidItem
		}
		year = &parsed
	}
	var tags []string
	if parts[4] != "" && parts[4] != "-" {
		tags = strings.Split(parts[4], ",")
	}
	details := domain.Details{Name: parts[2], Category: parts[3], Tags: tags,
		HarvestYear: year, Season: parts[6], Region: parts[7], Producer: parts[8],
		Description: parts[9], SourceURL: parts[10]}
	return parts[0], version, details, details.Validate()
}
