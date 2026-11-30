package puernetes

import (
	"context"
	"embed"
	"errors"
	"fmt"

	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*
var migrationFS embed.FS

func Migrate(ctx context.Context, databaseURL string) error {
	db, err := postgres.OpenMigrationDB(databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		return errors.New("migration database unavailable")
	}
	goose.SetBaseFS(migrationFS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set migration dialect: %w", err)
	}
	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}
