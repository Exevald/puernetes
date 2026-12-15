package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Exevald/puernetes"
	"github.com/Exevald/puernetes/internal/adapters/geminiintent"
	"github.com/Exevald/puernetes/internal/adapters/httpapi"
	"github.com/Exevald/puernetes/internal/adapters/postgres"
	"github.com/Exevald/puernetes/internal/adapters/telegram"
	"github.com/Exevald/puernetes/internal/bootstrap"
	catalogapp "github.com/Exevald/puernetes/internal/catalog/app"
	"github.com/Exevald/puernetes/internal/config"
	factsapp "github.com/Exevald/puernetes/internal/facts/app"
	"github.com/Exevald/puernetes/internal/facts/gemini"
	factsource "github.com/Exevald/puernetes/internal/facts/source"
	identity "github.com/Exevald/puernetes/internal/identity/app"
	miniapp "github.com/Exevald/puernetes/internal/miniapp/app"
	pollapp "github.com/Exevald/puernetes/internal/poll/app"
	scheduleapp "github.com/Exevald/puernetes/internal/schedule/app"
	sessionapp "github.com/Exevald/puernetes/internal/sessions/app"
	tastingapp "github.com/Exevald/puernetes/internal/tasting/app"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 2 && args[0] == "requeue-job" {
		return requeueJob(args[1])
	}
	if len(args) == 2 && args[0] == "menu" {
		return configureMenu(args[1])
	}
	if len(args) != 1 || (args[0] != "serve" && args[0] != "migrate") {
		return fmt.Errorf("usage: puerbot serve|migrate|requeue-job <uuid>|menu enable|disable")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var workers sync.WaitGroup
	if args[0] == "migrate" {
		return puernetes.Migrate(ctx, cfg.DatabaseURL)
	}
	pool, err := postgres.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	defer func() { stop(); workers.Wait() }()
	workers.Add(1)
	go func() {
		defer workers.Done()
		bootstrap.Retention(ctx, postgres.NewRetentionStore(pool), log, time.Now)
	}()
	var webhook http.Handler
	var miniHandler http.Handler
	metrics := &bootstrap.Metrics{}
	if cfg.MiniAppEnabled {
		server := httpapi.New(cfg.TelegramToken, cfg.MiniAppSecret, cfg.MiniAppURL,
			miniapp.New(postgres.NewMiniAppStore(pool)),
			catalogapp.New(postgres.NewCatalogStore(pool), 0, time.Now),
			sessionapp.New(postgres.NewSessionStore(pool), 0, time.Now),
			pollapp.New(postgres.NewPollStore(pool), 0, time.Now), time.Now)
		server.SetStaticDir(cfg.MiniAppStaticDir)
		miniHandler = server.Handler()
	}
	if cfg.TelegramMode != "off" {
		webhook, err = startTelegram(ctx, cfg, pool, log, metrics, &workers)
		if err != nil {
			return err
		}
	}
	log.Info("starting HTTP server", "addr", cfg.HTTPAddr)
	return bootstrap.Serve(ctx, cfg.HTTPAddr, bootstrap.Handler(pool, webhook, metrics.Handler(pool), miniHandler), log)
}

func configureMenu(mode string) error {
	if mode != "enable" && mode != "disable" {
		return fmt.Errorf("menu mode must be enable or disable")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if cfg.TelegramToken == "" {
		return fmt.Errorf("telegram bot token is required")
	}
	url := ""
	if mode == "enable" {
		if !cfg.MiniAppEnabled {
			return fmt.Errorf("mini app is disabled")
		}
		url = cfg.MiniAppURL
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return telegram.NewClient(cfg.TelegramToken, nil, "").SetMiniAppMenu(ctx, url)
}

func requeueJob(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return fmt.Errorf("job ID must be UUID")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := postgres.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	return postgres.NewCardStore(pool).RequeueFailed(ctx, id)
}

func startTelegram(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, log *slog.Logger, metrics *bootstrap.Metrics, workers *sync.WaitGroup) (http.Handler, error) {
	client := telegram.NewClient(cfg.TelegramToken, nil, "")
	client.SetCallObserver(metrics.RecordTelegramCall)
	setupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	me, err := client.GetMe(setupCtx)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("identify Telegram bot: %w", err)
	}
	if cfg.TelegramMode == "polling" {
		checkCtx, checkCancel := context.WithTimeout(ctx, 10*time.Second)
		url, err := client.GetWebhookInfo(checkCtx)
		checkCancel()
		if err != nil {
			return nil, fmt.Errorf("check Telegram webhook: %w", err)
		}
		if url != "" {
			return nil, fmt.Errorf("polling cannot start while a Telegram webhook is active")
		}
	}
	service := identity.New(postgres.NewIdentityStore(pool), me.ID, cfg.AllowedChats, cfg.DefaultTimezone, client)
	sessions := sessionapp.New(postgres.NewSessionStore(pool), me.ID, time.Now, cfg.RequestTTL)
	if cfg.NLPAIEnabled {
		sessions.ConfigureIntentAI(geminiintent.New(cfg.GeminiAPIKey, cfg.GeminiModel, nil), cfg.NLPAIDailyLimit)
	}
	catalog := catalogapp.New(postgres.NewCatalogStore(pool), me.ID, time.Now)
	schedule := scheduleapp.New(postgres.NewScheduleStore(pool), time.Now, me.ID)
	polls := pollapp.New(postgres.NewPollStore(pool), me.ID, time.Now)
	factStore := postgres.NewFactStore(pool)
	facts := factsapp.New(factStore, me.ID, time.Now, cfg.FactsEnabled)
	tasting := tastingapp.New(postgres.NewTastingStore(pool), me.ID, time.Now)
	handlers := []bootstrap.UpdateHandler{
		{Handles: tastingapp.Handles, Process: tasting.Process},
		{Handles: sessionapp.Handles, Process: sessions.Process},
		{Handles: catalogapp.Handles, Process: catalog.Process},
		{Handles: scheduleapp.Handles, Process: schedule.Process},
		{Handles: pollapp.Handles, Process: polls.Process},
		{Handles: factsapp.Handles, Process: facts.Process},
	}
	service.SetBotUsername(me.Username)
	if err := service.Bootstrap(ctx); err != nil {
		return nil, err
	}
	commandCtx, commandCancel := context.WithTimeout(ctx, 10*time.Second)
	if err := client.SetCommands(commandCtx); err != nil {
		log.Warn("Telegram command registration failed", "operation", "set_commands", "error", err)
	}
	commandCancel()
	var webhook http.Handler
	if cfg.TelegramMode == "webhook" {
		webhook = bootstrap.WebhookWithHandlers(cfg.WebhookSecret, service, client, log, metrics, handlers...)
	} else {
		workers.Add(1)
		go func() {
			defer workers.Done()
			bootstrap.PollWithHandlers(ctx, service, client, log, metrics, handlers...)
		}()
	}
	workers.Add(1)
	go func() { defer workers.Done(); bootstrap.Deliver(ctx, postgres.NewOutboundStore(pool), client, log) }()
	workers.Add(1)
	go func() { defer workers.Done(); bootstrap.MaterializeSchedules(ctx, schedule, log) }()
	if cfg.FactsEnabled {
		var enricher *factsapp.Enricher
		if cfg.GeminiAPIKey != "" {
			enricher = bootstrap.NewFactEnricher(factsource.New(nil), gemini.New(cfg.GeminiAPIKey, cfg.GeminiModel, nil), factStore, time.Now)
		} else {
			log.Info("fact enrichment disabled: GEMINI_API_KEY is unset")
		}
		workers.Add(1)
		go func() { defer workers.Done(); bootstrap.EnrichedFacts(ctx, facts, enricher, log, time.Now) }()
	}
	workers.Add(1)
	go func() {
		defer workers.Done()
		bootstrap.AcknowledgeAuditEvents(ctx, postgres.NewAuditOnlyEventStore(pool), log)
	}()
	cardStore := postgres.NewCardStore(pool)
	workers.Add(3)
	go func() { defer workers.Done(); bootstrap.Cards(ctx, cardStore, client, log, me.Username) }()
	go func() {
		defer workers.Done()
		bootstrap.TimersWithFacts(ctx, cardStore, factStore, log, time.Now, client, cfg.FactsEnabled)
	}()
	go func() {
		defer workers.Done()
		bootstrap.Notifications(ctx, postgres.NewNotificationStore(pool), client, log)
	}()
	return webhook, nil
}
