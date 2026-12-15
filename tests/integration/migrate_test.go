//go:build integration

package integration_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/Exevald/puernetes"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

func TestMigrateEmptyDatabaseAndRepeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, "postgres:18.7-alpine",
		postgres.WithDatabase("puerbot_test"),
		postgres.WithUsername("puerbot_test"),
		postgres.WithPassword("test-only-password"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	if err := probe.PingContext(ctx); err != nil {
		t.Fatalf("test database connection failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := puernetes.Migrate(ctx, dsn); err != nil {
			t.Fatalf("migration run %d: %v", i+1, err)
		}
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT to_regclass('public.goose_db_version') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("Goose version table was not created")
	}
	rows, err := db.QueryContext(ctx, `SELECT tablename FROM pg_tables WHERE schemaname='public' ORDER BY tablename`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"app_user", "fact", "fact_delivery", "fact_source_record", "goose_db_version", "intent_observation", "intent_usage", "membership", "notification_delivery", "outbox_event", "participation", "privacy_request", "schedule_occurrence", "schedule_rule", "session_stat_daily", "tea_availability_audit", "tea_favorite", "tea_import_draft", "tea_item", "tea_poll", "tea_poll_option", "tea_proposal", "tea_proposal_vote", "tea_recipe", "tea_request", "tea_review", "tea_session", "tea_vote", "telegram_chat_alias", "telegram_outbound", "telegram_update", "timer_job", "workspace", "workspace_audit"}
	if len(got) != len(want) {
		t.Fatalf("unexpected tables: %v", got)
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("missing table %s: %v", name, got)
		}
	}
}
