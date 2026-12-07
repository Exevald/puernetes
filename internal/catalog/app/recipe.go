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

const recipeUsage = "Формат: /recipeadd UUID чая | °C | граммы | мл | gongfu|mugs|unspecified | секунды проливов через запятую | personal|shared [| автор | источник | заметки]"

func (s *Service) recipeMessage(ctx context.Context, tx Tx, updateID int64, msg identity.Message, actor Actor, private bool) error {
	if private && msg.Chat.ID != msg.From.ID {
		return nil
	}
	cmd := command(msg.Text)
	if cmd == recipeCommand {
		teaID := strings.TrimSpace(arguments(msg.Text))
		if _, err := uuid.Parse(teaID); err != nil {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Формат: /recipe UUID чая", nil)
		}
		return s.recipeListReply(ctx, tx, updateID, msg, actor, teaID, private)
	}
	recipe, err := parseRecipeCommand(arguments(msg.Text))
	if err != nil {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, recipeUsage, nil)
	}
	if private {
		actor, err = tx.RecipeActor(ctx, recipe.TeaItemID, msg.From.ID, msg.Chat.ID)
		if errors.Is(err, ErrNotFound) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, 0, "Нет доступа к этому чаю.", nil)
		}
		if err != nil {
			return err
		}
	}
	if !private && recipe.Scope == domain.PersonalRecipe {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
			"Личный рецепт добавляйте в личном чате с ботом.", nil)
	}
	created, err := s.createRecipe(ctx, tx, actor, recipe, private, strconv.FormatInt(updateID, 10))
	if errors.Is(err, ErrForbidden) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Общий рецепт добавляет администратор или редактор.", nil)
	}
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чай не найден.", nil)
	}
	if err != nil {
		return err
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID,
		fmt.Sprintf("Рецепт добавлен: #%s · %s. Таймер не запущен.", created.ID[:8], created.Scope), nil)
}

func (s *Service) recipeListReply(ctx context.Context, tx Tx, updateID int64, msg identity.Message,
	actor Actor, teaID string, private bool) error {
	if private {
		var err error
		actor, err = tx.RecipeActor(ctx, teaID, msg.From.ID, msg.Chat.ID)
		if errors.Is(err, ErrNotFound) {
			return s.reply(ctx, tx, updateID, msg.Chat.ID, 0, "Нет доступа к этому чаю.", nil)
		}
		if err != nil {
			return err
		}
	}
	item, err := tx.Find(ctx, actor.WorkspaceID, teaID, false)
	if errors.Is(err, ErrNotFound) {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Чай не найден.", nil)
	}
	if err != nil {
		return err
	}
	recipes, err := tx.ListRecipes(ctx, actor.WorkspaceID, teaID, actor.UserID, private)
	if err != nil {
		return err
	}
	if len(recipes) == 0 {
		return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, "Рецептов для «"+item.Name+"» пока нет.", nil)
	}
	lines := []string{"🍵 Рецепты: " + item.Name}
	for _, recipe := range recipes {
		line := fmt.Sprintf("#%s · %s · %d°C · %s г / %d мл · %s · проливы %s с",
			recipe.ID[:8], recipe.Scope, recipe.WaterTempC, formatMass(recipe.MassMilligrams),
			recipe.VolumeML, recipe.Format, formatInfusions(recipe.InfusionSeconds))
		if recipe.Author != "" {
			line += " · автор: " + recipe.Author
		}
		if recipe.Source != "" {
			line += " · источник: " + recipe.Source
		}
		if recipe.Notes != "" {
			line += " · " + shortRecipeText(recipe.Notes, 160)
		}
		if len(strings.Join(lines, "\n"))+len(line) > 3500 {
			lines = append(lines, "Остальные рецепты не поместились в сообщение.")
			break
		}
		lines = append(lines, line)
	}
	return s.reply(ctx, tx, updateID, msg.Chat.ID, msg.MessageThreadID, strings.Join(lines, "\n"), nil)
}

func shortRecipeText(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func (s *Service) createRecipe(ctx context.Context, tx Tx, actor Actor, recipe domain.Recipe,
	private bool, correlation string) (domain.Recipe, error) {
	if recipe.Scope == domain.SharedRecipe && !canEditCatalog(actor.Role) || recipe.Scope == domain.PersonalRecipe && !private {
		return domain.Recipe{}, ErrForbidden
	}
	recipe.WorkspaceID, recipe.CreatedBy = actor.WorkspaceID, actor.UserID
	if recipe.Scope == domain.PersonalRecipe {
		recipe.OwnerID = actor.UserID
	} else {
		recipe.OwnerID = ""
	}
	if err := recipe.Validate(); err != nil {
		return domain.Recipe{}, err
	}
	if _, err := tx.Find(ctx, actor.WorkspaceID, recipe.TeaItemID, false); err != nil {
		return domain.Recipe{}, err
	}
	created, err := tx.CreateRecipe(ctx, recipe)
	if err != nil {
		return domain.Recipe{}, err
	}
	return created, tx.RecipeEvent(ctx, created, correlation, s.now().UTC())
}

func parseRecipeCommand(text string) (domain.Recipe, error) {
	parts := strings.SplitN(text, "|", 10)
	if len(parts) < 7 {
		return domain.Recipe{}, domain.ErrInvalidRecipe
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	if _, err := uuid.Parse(parts[0]); err != nil {
		return domain.Recipe{}, domain.ErrInvalidRecipe
	}
	temp, err := strconv.Atoi(strings.TrimSuffix(parts[1], "°C"))
	if err != nil {
		return domain.Recipe{}, domain.ErrInvalidRecipe
	}
	mass, err := parseMassMilligrams(parts[2])
	if err != nil {
		return domain.Recipe{}, err
	}
	volume, err := strconv.Atoi(strings.TrimSuffix(parts[3], "мл"))
	if err != nil {
		return domain.Recipe{}, domain.ErrInvalidRecipe
	}
	var infusions []int
	for _, value := range strings.Split(parts[5], ",") {
		seconds, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "s")))
		if err != nil {
			return domain.Recipe{}, domain.ErrInvalidRecipe
		}
		infusions = append(infusions, seconds)
	}
	recipe := domain.Recipe{TeaItemID: parts[0], Scope: domain.RecipeScope(strings.ToUpper(parts[6])),
		WaterTempC: temp, MassMilligrams: mass, VolumeML: volume,
		Format: parts[4], InfusionSeconds: infusions}
	if len(parts) > 7 {
		recipe.Author = parts[7]
	}
	if len(parts) > 8 {
		recipe.Source = parts[8]
	}
	if len(parts) > 9 {
		recipe.Notes = parts[9]
	}
	return recipe, recipe.Validate()
}

func parseMassMilligrams(text string) (int, error) {
	text = strings.TrimSuffix(strings.ReplaceAll(text, ",", "."), "г")
	parts := strings.Split(text, ".")
	if len(parts) < 1 || len(parts) > 2 {
		return 0, domain.ErrInvalidRecipe
	}
	grams, err := strconv.Atoi(parts[0])
	if err != nil || grams < 0 || grams > 100 {
		return 0, domain.ErrInvalidRecipe
	}
	mass := grams * 1000
	if len(parts) == 2 {
		fraction := parts[1]
		if fraction == "" || len(fraction) > 3 {
			return 0, domain.ErrInvalidRecipe
		}
		for len(fraction) < 3 {
			fraction += "0"
		}
		mg, err := strconv.Atoi(fraction)
		if err != nil {
			return 0, domain.ErrInvalidRecipe
		}
		mass += mg
	}
	return mass, nil
}

func formatMass(mg int) string {
	frac := strings.TrimRight(fmt.Sprintf("%03d", mg%1000), "0")
	if frac == "" {
		return strconv.Itoa(mg / 1000)
	}
	return fmt.Sprintf("%d.%s", mg/1000, frac)
}

func formatInfusions(values []int) string {
	parts := make([]string, len(values))
	for i, seconds := range values {
		parts[i] = strconv.Itoa(seconds)
	}
	return strings.Join(parts, ", ")
}
