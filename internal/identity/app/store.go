package app

import "context"

// Store provides the persistence operations required by identity use cases.
type Store interface {
	Begin(context.Context) (Tx, error)
	CallbackChat(context.Context, int64, int64, string) (int64, error)
}

// Tx keeps an update, identity changes and outbound requests atomic.
type Tx interface {
	Commit(context.Context) error
	Rollback(context.Context) error
	Workspace(context.Context, int64, bool) (string, bool, error)
	CreateWorkspace(context.Context, int64, string) (string, error)
	BootstrapUser(context.Context, int64) (string, error)
	GrantAdmin(context.Context, string, string) error
	RecordUpdate(context.Context, int64, int64) (bool, error)
	UpsertUser(context.Context, int64, string, *int64) (string, error)
	MigrateChat(context.Context, string, int64, int64) error
	SetWorkspaceTitle(context.Context, string, string) error
	ObserveMember(context.Context, string, string, string) error
	Settings(context.Context, string) ([]Setting, error)
	CallbackMember(context.Context, int64, int64, string) (bool, error)
	DeactivateMember(context.Context, string, int64) error
	SetDM(context.Context, string, int64, int64, bool) error
	Subscription(context.Context, string, string) (Subscription, error)
	ToggleSubscription(context.Context, string, string, string, string) error
	SetSubscriptionQuiet(context.Context, string, string, bool, int, int) error
	ExportPersonalData(context.Context, string) (string, error)
	CreateDeleteRequest(context.Context, string) (string, error)
	ConfirmDeleteRequest(context.Context, string, int64, int64) (bool, error)
	UserID(context.Context, int64) (string, error)
	SetWorkspaceEnabled(context.Context, string, bool) error
	Enqueue(context.Context, int64, int64, string, string, int64, int64, []byte) error
}

type Setting struct {
	WorkspaceID string
	Title       string
	ChatID      int64
	DMOptIn     bool
}

type Subscription struct {
	WorkspaceID, Title   string
	ChatID               int64
	DMOptIn, Paused      bool
	Events, Categories   []string
	QuietEnabled         bool
	QuietStart, QuietEnd int
}
