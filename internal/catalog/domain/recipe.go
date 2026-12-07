package domain

import (
	"errors"
	"strings"
)

var ErrInvalidRecipe = errors.New("invalid tea recipe")

type RecipeScope string

const (
	SharedRecipe   RecipeScope = "SHARED"
	PersonalRecipe RecipeScope = "PERSONAL"
)

type Recipe struct {
	ID, WorkspaceID, TeaItemID, OwnerID, CreatedBy string
	Scope                                          RecipeScope
	WaterTempC, MassMilligrams, VolumeML           int
	Format                                         string
	InfusionSeconds                                []int
	Author, Source, Notes                          string
}

func (r Recipe) Validate() error {
	if r.Scope != SharedRecipe && r.Scope != PersonalRecipe {
		return ErrInvalidRecipe
	}
	if r.WaterTempC < 1 || r.WaterTempC > 100 || r.MassMilligrams < 100 || r.MassMilligrams > 100000 ||
		r.VolumeML < 1 || r.VolumeML > 5000 || len(r.InfusionSeconds) < 1 || len(r.InfusionSeconds) > 20 {
		return ErrInvalidRecipe
	}
	if r.Format != "gongfu" && r.Format != "mugs" && r.Format != "unspecified" {
		return ErrInvalidRecipe
	}
	for _, duration := range r.InfusionSeconds {
		if duration < 1 || duration > 3600 {
			return ErrInvalidRecipe
		}
	}
	if len([]rune(r.Author)) > 120 || len([]rune(r.Source)) > 500 || len([]rune(r.Notes)) > 2000 ||
		strings.ContainsAny(r.Author, "\r\n") {
		return ErrInvalidRecipe
	}
	return nil
}
