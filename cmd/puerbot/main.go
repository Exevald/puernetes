package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Exevald/puernetes"
	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/bootstrap"
	"github.com/Exevald/puernetes/internal/config"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 || (args[0] != "serve" && args[0] != "migrate") {
		return fmt.Errorf("usage: puerbot serve|migrate")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if args[0] == "migrate" {
		return puernetes.Migrate(ctx, cfg.DatabaseURL)
	}
	pool, err := postgres.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	log.Info("starting HTTP server", "addr", cfg.HTTPAddr)
	return bootstrap.Serve(ctx, cfg.HTTPAddr, bootstrap.Handler(pool), log)
}
