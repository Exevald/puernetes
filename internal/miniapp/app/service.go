package app

import (
	"context"
	"errors"
)

var ErrNoAccess = errors.New("workspace not accessible")

type Workspace struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Role   string `json:"role"`
	ChatID int64  `json:"-"`
}

type Store interface {
	Workspaces(context.Context, int64) ([]Workspace, error)
	Workspace(context.Context, int64, string) (Workspace, error)
}

type Service struct{ store Store }

func New(store Store) *Service { return &Service{store: store} }

func (s *Service) Workspaces(ctx context.Context, telegramID int64) ([]Workspace, error) {
	return s.store.Workspaces(ctx, telegramID)
}

func (s *Service) Workspace(ctx context.Context, telegramID int64, id string) (Workspace, error) {
	return s.store.Workspace(ctx, telegramID, id)
}
