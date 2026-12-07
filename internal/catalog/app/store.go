package app

import (
	"context"
	"errors"
	"time"

	"github.com/Exevald/puernetes/internal/catalog/domain"
)

var ErrNotFound = errors.New("tea item not found")
var ErrConflict = errors.New("tea item changed")
var ErrForbidden = errors.New("catalog change forbidden")
var ErrNoEligible = errors.New("no available tea matches filters")

type Actor struct {
	WorkspaceID string
	UserID      string
	Role        string
}

type ImportDraft struct {
	ID, WorkspaceID, ActorID, Status string
	ChatID                           int64
	Items                            []ImportLine
	Issues                           []ImportIssue
	ResultItemIDs                    []string
	ExpiresAt                        time.Time
}

type Store interface {
	Begin(context.Context) (Tx, error)
}

type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	Actor(context.Context, int64, int64, string, bool) (Actor, error)
	List(context.Context, string, string, bool, int, int) ([]domain.Item, error)
	Eligible(context.Context, string, string) ([]domain.Item, error)
	Find(context.Context, string, string, bool) (domain.Item, error)
	Create(context.Context, Actor, domain.Details) (domain.Item, error)
	SaveDetails(context.Context, domain.Item, int64) error
	SaveStatus(context.Context, domain.Item, int64) error
	AuditAvailability(context.Context, Actor, domain.Item, domain.Status, string) error
	Event(context.Context, string, domain.Item, string, time.Time) error
	Reply(context.Context, int64, int64, int64, int64, []byte) error
	ExistingTeaNames(context.Context, string, []string) (map[string]bool, error)
	CreateImportDraft(context.Context, ImportDraft) (ImportDraft, error)
	FindImportDraft(context.Context, string, string) (ImportDraft, error)
	ConfirmImportDraft(context.Context, ImportDraft, []string, time.Time) error
	RecipeActor(context.Context, string, int64, int64) (Actor, error)
	CreateRecipe(context.Context, domain.Recipe) (domain.Recipe, error)
	ListRecipes(context.Context, string, string, string, bool) ([]domain.Recipe, error)
	RecipeEvent(context.Context, domain.Recipe, string, time.Time) error
}
