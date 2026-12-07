package postgres

import (
	"context"
	"errors"
	"time"

	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/catalog/domain"
	"github.com/jackc/pgx/v5"
)

const (
	recipePrivateActorQuery = `SELECT i.workspace_id,u.id,m.role FROM tea_item i
		JOIN workspace w ON w.id=i.workspace_id AND w.enabled=true
		JOIN membership m ON m.workspace_id=w.id AND m.status='ACTIVE' AND m.observed_at IS NOT NULL
		JOIN app_user u ON u.id=m.user_id WHERE i.id=$1 AND u.tg_user_id=$2 AND u.private_chat_id=$3`
	recipeCreateQuery = `INSERT INTO tea_recipe(workspace_id,tea_item_id,scope,owner_id,created_by,
		water_temp_c,mass_milligrams,volume_ml,format,infusion_seconds,author,source,notes)
		VALUES($1,$2,$3,NULLIF($4,'')::uuid,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`
	recipeListQuery = `SELECT id,workspace_id,tea_item_id,scope,COALESCE(owner_id::text,''),created_by,
		water_temp_c,mass_milligrams,volume_ml,format,infusion_seconds,author,source,notes
		FROM tea_recipe WHERE workspace_id=$1 AND tea_item_id=$2 AND
		(scope='SHARED' OR ($4 AND scope='PERSONAL' AND owner_id=$3::uuid))
		ORDER BY created_at DESC,id LIMIT 10`
)

func (t *catalogTx) RecipeActor(ctx context.Context, teaItemID string, telegramID, privateChatID int64) (catalogapp.Actor, error) {
	var actor catalogapp.Actor
	err := t.tx.QueryRow(ctx, recipePrivateActorQuery, teaItemID, telegramID, privateChatID).Scan(
		&actor.WorkspaceID, &actor.UserID, &actor.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return actor, catalogapp.ErrNotFound
	}
	return actor, err
}

func (t *catalogTx) CreateRecipe(ctx context.Context, recipe domain.Recipe) (domain.Recipe, error) {
	err := t.tx.QueryRow(ctx, recipeCreateQuery, recipe.WorkspaceID, recipe.TeaItemID, recipe.Scope,
		recipe.OwnerID, recipe.CreatedBy, recipe.WaterTempC, recipe.MassMilligrams, recipe.VolumeML,
		recipe.Format, recipe.InfusionSeconds, recipe.Author, recipe.Source, recipe.Notes).Scan(&recipe.ID)
	return recipe, err
}

func (t *catalogTx) ListRecipes(ctx context.Context, workspaceID, teaItemID, ownerID string, includePersonal bool) ([]domain.Recipe, error) {
	rows, err := t.tx.Query(ctx, recipeListQuery, workspaceID, teaItemID, ownerID, includePersonal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var recipes []domain.Recipe
	for rows.Next() {
		var recipe domain.Recipe
		if err := rows.Scan(&recipe.ID, &recipe.WorkspaceID, &recipe.TeaItemID, &recipe.Scope,
			&recipe.OwnerID, &recipe.CreatedBy, &recipe.WaterTempC, &recipe.MassMilligrams,
			&recipe.VolumeML, &recipe.Format, &recipe.InfusionSeconds, &recipe.Author,
			&recipe.Source, &recipe.Notes); err != nil {
			return nil, err
		}
		recipes = append(recipes, recipe)
	}
	return recipes, rows.Err()
}

func (t *catalogTx) RecipeEvent(ctx context.Context, recipe domain.Recipe, correlation string, now time.Time) error {
	_, err := t.tx.Exec(ctx, catalogEventQuery, "TeaRecipeCreated", recipe.WorkspaceID, recipe.ID, 1, now, correlation)
	return err
}
