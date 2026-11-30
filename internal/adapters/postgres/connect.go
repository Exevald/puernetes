package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"
	// Register the pgx database/sql driver used by Goose migrations.
	_ "github.com/jackc/pgx/v5/stdlib"
)

func OpenPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, errors.New("cannot configure database pool")
	}
	return pool, nil
}

func OpenMigrationDB(databaseURL string) (*sql.DB, error) {
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, errors.New("cannot configure migration database")
	}
	return db, nil
}
